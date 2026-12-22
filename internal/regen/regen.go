// Package regen orchestrates the standalone Go decoder/emitter over a repo.
package regen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DerrickGold/snesrecomp-go/internal/analysis"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
	"github.com/DerrickGold/snesrecomp-go/internal/promote"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
	"github.com/DerrickGold/snesrecomp-go/internal/script"
	"github.com/DerrickGold/snesrecomp-go/internal/tooling"
)

type Options struct {
	SuperFX     bool
	Relocations []rom.Relocation
	// Other driver-owned inputs and sidecars that a report must not overwrite.
	ReservedPaths                 []string
	Optimization                  optimization.Request
	ROMPath, ConfigDir, OutputDir string
	Jobs                          int
	ChunkThresholdBytes           int
	ChunkPCSpan                   int
	// MaxUnitBytes is the soft limit on one generated translation unit's
	// function source. Chunks over it are divided between whole functions;
	// an indivisible function or region stays whole and is listed in
	// Report.OversizedUnits. Zero selects the default; a negative value
	// disables the limit.
	MaxUnitBytes               int
	OnlyBanks                  map[byte]struct{}
	AllowStubs                 bool
	NoHLEHooks                 bool
	ProvenDispatchFacts        []analysis.DispatchFact
	ProvenEntryFacts           []analysis.EntryFact
	ProvenEntryTemplates       []analysis.EntryTemplatePlacement
	AllowMatchingAuthoredFacts bool
	// Explicit global inference experiment, not implied by proven entry or
	// dispatch facts. False retains live-M/X direct-call selection.
	ExperimentalExactDirectCallMX bool
	OutlineTailTransfers          bool
	ExperimentalNativeHotPaths    bool
	ExperimentalNativeRegions     int
	ExperimentalTunedIR           bool
	ExperimentalComposedIR        bool
	ExperimentalDSP1ProjectionIR  bool
	ExperimentalNativeShortRuns   bool
	ExperimentalNativeSpans       int
	ExperimentalWholeRuns         int
	ExperimentalPackedPlacement   string
	ExperimentalPackedLineBytes   int
	ExperimentalSemanticIR        string
	ExperimentalPackedTickets     bool
	ExperimentalPackedNarrow      bool
	ExperimentalPackedFamilies    bool
	ExperimentalPackedLiterals    bool
	ExperimentalPackedFlow        bool
	ExperimentalWholeRunLocals    bool
	ExperimentalPackedPairs       bool
	ExperimentalPackedLayout      string
	ExperimentalPackedFastCount   int
	ExperimentalDirectRoutes      bool
	ExperimentalWRAMRegions       string
	ExperimentalDecisionGraphs    int
	ExperimentalNativeSelect      bool
	ExperimentalSecondaryCalls    bool
	ExperimentalSecondarySplit    int
	ExperimentalCompactNZ         bool
	ExperimentalCompactALU        string
	ExperimentalPackedDispatch    bool
	RdnmiReadSites                bool
	ShipHooks                     bool
	CompactCode                   bool
	ShareReturnBlocks             bool
	ShareIRRoutines               bool
	ShareResolvedDispatch         bool
	ShareIntersections            bool
	OutlineFunctionEntry          bool
	PruneProvenCallMX             bool
	ExperimentalSparseDispatch    bool
	ExperimentalDirectWidthDemand bool
	ExperimentalPushedTables      bool
	ExperimentalCallbackRecords   bool
	ExperimentalCommandStreams    bool
	IndirectTargetReport          string
	IndirectSourceRanges          [][2]uint32
	ExperimentalStoredTargets     bool
	// ExperimentalThreadedTargets roots routines passed in a register to a
	// call-through helper and handler addresses in threaded-interpreter scripts.
	ExperimentalThreadedTargets bool
	ExperimentalThreadedLinks   bool
	ExperimentalScriptCalls     string
	scriptCalls                 *scriptCallSpec
	ExperimentalParkedWaits     bool
	ExperimentalInternalTails   bool
	compactShipping             bool
	ObservedDispatchCensus      []string
	ROMReadHints                string
	ROMReadHintsOnly            bool
	OptimizationReport          string
	RegionReport                string
	RegionProfile               string
	LoopRegionReport            string
	EffectReport                string
	ClockCounters               bool
	ClockGuards                 bool
	ClockShared                 bool
	ClockWide                   bool
	clockWide                   map[uint32]uint32
	ClockReport                 string
	ClockHeader                 string
	ClockHints                  bool
	ClockWindows                bool
	ClockCoarse                 bool
	clockTags                   map[uint32]uint8
	clockCoarse                 []clockBlock // --clock-coarse rows, priced once the checkpoint sites are known
	PromotedReport              string
	IRReport                    string
	ProgramReport               string // see ProgramReport
	// PromoteBudget is the most guest instructions that fast bodies may hold, or
	// nil. PromoteList is a file that names routines, see readPromoteList.
	PromoteBudget   *int
	PromoteList     string
	HostSources     []string
	RegionRoots     []RegionRoot
	RegionSelectors []uint32
	RegionDispatch  []RegionDispatch
	Progress        func(string, ...any)
	// ExperimentalSharedContinuations is independent of the private graph budget.
	ExperimentalSharedContinuations int
}

type Report struct {
	IROps                                               *optimization.IROperationTotals
	CompactCode                                         bool
	DirectWRAMTransfers                                 int
	RemovedNZ                                           int
	ProvenCallSites, OutlinedEntries, SharedReturnSites int
	GeneratedSHA256                                     string
	Banks, InitialEntries, FinalEntries                 int
	Functions, Files, ChangedFiles                      int
	Passes, ExitMXRoutes                                int
	UnresolvedIndirects, StubHits                       int
	DecodeBudgetStubs                                   int
	ObservedEntryRoots                                  int
	WrapperRoutes                                       []WrapperRoute
	PHARTSRoutes                                        []PHARTSRoute
	InternalTailEntries                                 int
	AnalysisFactsApplied                                int
	AnalysisEntryFactsApplied                           int
	AnalysisContinuationFactsApplied                    int
	AnalysisEntryTemplatesSeeded                        int
	AnalysisEntryFactsRediscovered                      int
	AnalysisEntryTemplatesSynthesized                   int
	SharedRegionBodies                                  int
	SharedIRRoutineBodies                               int
	SharedIRRoutineEntries                              int
	SharedRegionContinuationWrappers                    int
	SharedRegionContinuationFallbacks                   int
	SharedContinuationBodies                            int
	SharedContinuationEdges                             int
	TailTransferSites                                   int
	SharedDispatchSites                                 int
	SharedIntersections                                 emitter.IntersectionStats
	SharedContinuationCalls                             int
	StaticEntryDiscoveries                              []analysis.EntryFact
	StaticCanonicalPromotions                           int
	NativeReturnTables                                  []NativeReturnTableSite
	SemanticSourceSHA256                                string
	OversizedUnits                                      []string
	Elapsed                                             time.Duration
}

type bankState struct {
	ID     byte
	Path   string
	Config *config.Config
}

type repository struct {
	code                               *rom.CodeMap
	scriptRoutes                       *script.RouteTable
	sharedUnits                        map[string][]string
	reportOptimizations                bool
	interruptPrograms                  map[uint32]bool
	interruptChildren                  map[uint32]bool
	semanticLibrary                    map[string]bool
	chainOwners                        map[codegen.Variant]codegen.Variant
	image                              rom.Image
	readHints                          *ROMReadHints
	directWidthDemand                  bool
	indirect                           *indirectDiscovery
	experimentalStoredTargets          bool
	experimentalThreadedTargets        bool
	collectThreaded                    bool
	indexedReturns                     map[uint32][]*ir.ThreadedReturn
	scriptCallSites                    map[uint32]bool
	scriptPublicEntries                map[uint32]bool
	autoScriptCalls                    bool
	threadedPrefixes                   map[ir.HandlerKey]bool
	threadedPlans                      map[ir.HandlerKey]*ir.ThreadedPlan
	parkClosedWaits                    bool
	allowDecodeBudgetStubs             bool
	banks                              []*bankState
	byBank                             map[byte]*bankState
	names                              map[uint32]string
	canonical                          map[uint32]map[[2]uint8]struct{}
	dispatchHelpers                    map[uint32]string
	nativeReturnBarriers               [][2]uint32
	provenDispatchMX                   map[uint32]struct{}
	provenResumePCs                    map[uint32]struct{}
	provenResumeEdges                  map[decoder.Variant]map[decoder.ResumeEdge]struct{}
	provenContinuationCalls            map[decoder.Variant]map[decoder.ResumeEdge]decoder.Variant
	flattenedResumeEdges               map[decoder.Variant]map[decoder.ResumeEdge]struct{}
	dormantEntryRoots                  map[decoder.Variant]struct{}
	templateFreeEntryRoots             map[decoder.Variant]struct{}
	templateFreeEntryFacts             int
	templateFreeSynthesized            int
	staticEntryDiscoveries             map[decoder.Variant]analysis.EntryFact
	sharedRegionBodies                 int
	sharedRegionWrappers               int
	sharedRegionFallbacks              int
	sharedContinuationBodies           int
	sharedContinuationEdges            int
	sharedContinuationCalls            int
	exactDirectCallMX                  bool
	outlineTailTransfers               bool
	nativeHotPaths                     bool
	nativeRegions                      int
	tuneCompactIR                      bool
	composeCompactIR                   bool
	dsp1ProjectionIR                   bool
	nativeShortRuns                    bool
	nativeSpans                        int
	wholeRuns                          int
	packedPlacement                    *codegen.PackedPlacement
	packedLineBytes                    int
	leafEffects                        map[codegen.Variant]*ir.LeafSummary
	semantic                           codegen.SemanticOptions
	packedTickets                      bool
	packedNarrow                       bool
	packedFamilies                     bool
	packedLiterals                     bool
	packedFlow                         bool
	wholeRunLocals                     bool
	packedPairs                        bool
	packedLayout                       string
	packedFastCount                    int
	directRoutes                       bool
	wramRegions                        string
	decisionGraphs                     int
	sharedContinuations                int
	nativeSelect                       bool
	packedSecondaryCalls               bool
	packedSecondarySplit               int
	inlinePackedDispatch               bool
	compactNZ                          bool
	compactALU                         string
	rdnmiReadSites                     bool
	shipHooks                          bool
	compactShipping                    bool
	compactCode                        bool
	clockHints                         bool
	clockCounters                      bool
	clockWindows                       bool
	inventoryRegions                   bool
	inventoryLoops                     bool
	lookupPlans                        map[ir.HandlerKey]*regions.LookupPlan
	iplStreams                         map[ir.HandlerKey]map[decoder.DecodeKey]regions.IPLStream
	wordStreams                        map[ir.HandlerKey]map[decoder.DecodeKey]regions.WordStream
	regionState                        map[ir.HandlerKey][]*regions.StatePlan
	collectIR                          bool
	collectPromoted                    bool
	promotedRecords                    *codegen.CompactCatalog // the compact catalog, if there is one
	promoteCheck                       bool
	promoteChoice                      promote.Choice
	program                            *promote.Program          // for the program report
	calledBy                           map[string]map[string]int // helpers by function, for the same
	software                           emitter.Software
	promoted                           *promote.Program
	shareIRRoutines                    bool
	shareResolvedDispatch              bool
	sharedIRRoutineStats               emitter.CompactIRFunctionStats
	sharedIntersectionStats            emitter.IntersectionStats
	compactCatalog                     *codegen.CompactCatalog
	compactMacroSelection              map[string]bool
	relocatedLoops                     map[uint32]struct{}
	compactHotBlocks                   map[uint32]struct{}
	shareReturnBlocks                  bool
	outlineFunctionEntry               bool
	pruneProvenCallMX                  bool
	directWRAM                         bool
	eliminateDeadNZ                    bool
	generatedSHA256                    string
	outlinedEntries, sharedReturnSites int
	exitMX                             map[decoder.Variant]decoder.MX
	allDataRegions                     []decoder.DataRegion
	discoveryCache                     *decoder.DiscoveryCache
	coldValues                         tooling.ColdValueCache
	forceVariants                      map[uint32][2]uint8
	validVariants                      map[uint32]map[[2]uint8]struct{}
	provenEquivalent                   map[uint32]map[[2]uint8]map[[2]uint8]struct{}
	wantEquivalences                   bool
	exactStaticVariants                map[codegen.Variant]struct{}
	observedVariants                   map[codegen.Variant]struct{}
	unresolved                         map[codegen.Variant]struct{}
	cumulativeDirty                    map[codegen.Variant]struct{}
	cumulativeEmit                     map[codegen.Variant]struct{}
	cumulativePrune                    map[codegen.Variant]struct{}
	dropped                            map[codegen.Variant]string // C names of what drop-unreached left out
	hostNames                          map[string]bool            // variants the port's own C names
}

var bankConfigRE = regexp.MustCompile(`(?i)^bank([0-9a-f]+)\.cfg$`)

const (
	defaultChunkThresholdBytes    = 4 * 1024 * 1024
	defaultChunkPCSpan            = 0x800
	defaultMaxUnitBytes           = 4 * 1024 * 1024
	variantFixpointPassLimit      = 24
	variantPrunePassLimit         = 8
	variantDiscoveryRoundLimit    = 32
	exitMXInferenceIterationLimit = 12
	pruneProofIterationLimit      = 16
)

func Run(options Options) (Report, error) {
	if options.NoHLEHooks {
		if options.OnlyBanks != nil || options.ROMReadHintsOnly {
			return Report{}, fmt.Errorf("--no-hle-hooks requires full regeneration")
		}
		if options.ExperimentalScriptCalls != "" && options.ExperimentalScriptCalls != "auto" {
			return Report{}, fmt.Errorf("--no-hle-hooks cannot use an explicit script contract; use --experimental-script-calls auto or omit it")
		}
		if len(options.ProvenDispatchFacts)+len(options.ProvenEntryFacts)+len(options.ProvenEntryTemplates) != 0 {
			return Report{}, fmt.Errorf("--no-hle-hooks cannot reuse analysis facts from a different hook configuration")
		}
	}
	options.CompactCode = options.CompactCode || options.Optimization.Compact()
	if len(options.RegionRoots) > 0 && options.RegionReport == "" {
		return Report{}, fmt.Errorf("--region-root requires --region-report")
	}
	if len(options.RegionSelectors) > 0 && options.RegionReport == "" {
		return Report{}, fmt.Errorf("--region-selector requires --region-report")
	}
	for _, condition := range options.RegionDispatch {
		hasRoot := false
		for _, root := range options.RegionRoots {
			if root.Group == condition.Group {
				hasRoot = true
				break
			}
		}
		if !hasRoot {
			return Report{}, fmt.Errorf("--region-dispatch group %q requires a matching --region-root", condition.Group)
		}
	}
	if options.ROMReadHintsOnly && (options.ROMReadHints == "" || options.RegionReport != "") {
		return Report{}, fmt.Errorf("--rom-read-hints-only requires --rom-read-hints and cannot emit --region-report")
	}
	if options.ROMReadHints != "" && options.OnlyBanks != nil {
		return Report{}, fmt.Errorf("--rom-read-hints requires whole-ROM discovery")
	}
	if options.ClockCounters && (!options.ClockHints || !options.CompactCode) {
		return Report{}, fmt.Errorf("--clock-counters requires --clock-hints and compact code")
	}
	if options.ClockGuards && !options.ClockCoarse {
		return Report{}, fmt.Errorf("--clock-guards requires --clock-coarse")
	}
	if options.ClockWide && !options.ClockCoarse {
		return Report{}, fmt.Errorf("--clock-wide requires --clock-coarse")
	}
	if options.ClockShared && (!options.ClockCoarse || !options.CompactCode) {
		return Report{}, fmt.Errorf("--clock-shared requires --clock-coarse and compact code")
	}
	if options.EffectReport != "" && (options.OnlyBanks != nil || options.ROMReadHintsOnly) {
		return Report{}, fmt.Errorf("--effect-report requires full regeneration")
	}
	if options.ClockWindows && (!options.ClockHints || !options.CompactCode) {
		return Report{}, fmt.Errorf("--clock-windows requires --clock-hints and compact code")
	}
	if options.ClockHints && options.ClockHeader == "" {
		return Report{}, fmt.Errorf("--clock-hints requires --clock-header")
	}
	if options.ClockCoarse && (!options.ClockHints || options.ClockWindows) {
		return Report{}, fmt.Errorf("--clock-coarse requires --clock-hints and excludes --clock-windows")
	}
	if options.ClockHeader != "" && (options.OnlyBanks != nil || options.ROMReadHintsOnly) {
		return Report{}, fmt.Errorf("--clock-header requires full regeneration")
	}
	if options.ClockReport != "" && (options.OnlyBanks != nil || options.ROMReadHintsOnly) {
		return Report{}, fmt.Errorf("--clock-report requires full regeneration")
	}
	if options.LoopRegionReport != "" {
		for _, path := range []string{options.RegionReport, options.OptimizationReport, options.ROMReadHints} {
			if path != "" && filepath.Clean(path) == filepath.Clean(options.LoopRegionReport) {
				return Report{}, fmt.Errorf("--loop-region-report needs its own output path")
			}
		}
	}
	if options.LoopRegionReport != "" && (options.OnlyBanks != nil || options.ROMReadHintsOnly) {
		return Report{}, fmt.Errorf("--loop-region-report requires full regeneration")
	}
	if options.PromotedReport != "" && options.OnlyBanks != nil {
		return Report{}, fmt.Errorf("--promoted-report requires full regeneration")
	}
	if options.RegionReport != "" && options.OnlyBanks != nil {
		return Report{}, fmt.Errorf("--region-report requires whole-ROM regeneration")
	}
	if options.ShareIntersections && !options.CompactCode {
		return Report{}, fmt.Errorf("--share-intersections requires --compact-code")
	}
	if options.ShareResolvedDispatch && !options.CompactCode {
		return Report{}, fmt.Errorf("--share-resolved-dispatch requires --compact-code")
	}
	if options.ShareIRRoutines && !options.CompactCode {
		return Report{}, fmt.Errorf("--share-ir-routines requires --compact-code")
	}
	if n := options.ExperimentalPackedFastCount; n != 0 {
		if !options.CompactCode {
			return Report{}, fmt.Errorf("--experimental-packed-fast-count requires --compact-code")
		}
		if n < 1 || n > 253 {
			return Report{}, fmt.Errorf("--experimental-packed-fast-count must be 0 or between 1 and 253")
		}
	}
	if options.ExperimentalSecondaryCalls && options.ExperimentalPackedFastCount == 0 {
		return Report{}, fmt.Errorf("--experimental-packed-secondary-calls requires --experimental-packed-fast-count")
	}
	if n := options.ExperimentalSecondarySplit; n != 0 {
		if !options.ExperimentalSecondaryCalls {
			return Report{}, fmt.Errorf("--experimental-packed-secondary-split requires --experimental-packed-secondary-calls")
		}
		if n < 1 || n > 65534 {
			return Report{}, fmt.Errorf("--experimental-packed-secondary-split must be 0 or between 1 and 65534")
		}
	}
	switch options.ExperimentalPackedLayout {
	case "":
	case "handlers", "records", "both":
		if !options.CompactCode {
			return Report{}, fmt.Errorf("--experimental-packed-layout requires --compact-code")
		}
	default:
		return Report{}, fmt.Errorf("--experimental-packed-layout must be handlers, records or both")
	}
	if options.ExperimentalPackedPairs && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-packed-pairs requires --compact-code")
	}
	if mode := options.ExperimentalCompactALU; mode != "" && mode != "packed" && mode != "both" {
		return Report{}, fmt.Errorf("--experimental-compact-alu must be packed or both")
	}
	if options.ExperimentalCompactALU != "" && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-compact-alu requires --compact-code")
	}
	if options.ExperimentalCompactNZ && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-compact-nz requires --compact-code")
	}
	if options.ExperimentalPackedDispatch && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-inline-packed-dispatch requires --compact-code")
	}
	if options.ExperimentalNativeShortRuns && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-native-short-runs requires --compact-code")
	}
	if options.ExperimentalNativeRegions < 0 || (options.ExperimentalNativeRegions > 0 && !options.CompactCode) {
		return Report{}, fmt.Errorf("--experimental-native-regions requires a non-negative limit and --compact-code")
	}
	if options.ExperimentalNativeHotPaths && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-native-hotpaths requires --compact-code")
	}
	if options.ExperimentalDSP1ProjectionIR && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-dsp1-projection-ir requires --compact-code")
	}
	if options.ExperimentalComposedIR && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-composed-ir requires --compact-code")
	}
	if options.ExperimentalTunedIR && !options.CompactCode {
		return Report{}, fmt.Errorf("--experimental-tuned-ir requires --compact-code")
	}
	if options.OutlineTailTransfers && !options.CompactCode {
		return Report{}, fmt.Errorf("--outline-tail-transfers requires --compact-code")
	}
	if options.ShipHooks && !options.CompactCode {
		return Report{}, fmt.Errorf("--ship-hooks requires --compact-code")
	}
	started := time.Now()
	if options.OnlyBanks != nil {
		_, headerErr := os.Stat(filepath.Join(options.OutputDir, codegen.CompactHeader))
		if options.CompactCode || headerErr == nil {
			return Report{}, fmt.Errorf("compact-code output requires full regeneration because compact helpers are shared across banks")
		}
	}
	plan, hot, err := resolveOptimizations(&options)
	if err != nil {
		return Report{}, err
	}
	if mode := options.ExperimentalWRAMRegions; mode != "" && ((mode != "stores" && mode != "loops" && mode != "continuations") || options.ExperimentalDecisionGraphs <= 0) {
		return Report{}, fmt.Errorf("--experimental-wram-regions requires stores, loops or continuations and a positive --experimental-decision-graphs budget")
	}
	if line := options.ExperimentalPackedLineBytes; line != 0 {
		if line < 2 || line > 4096 || line&(line-1) != 0 {
			return Report{}, fmt.Errorf("--experimental-packed-line-bytes requires a power of two from 2 to 4096")
		}
		if !options.CompactCode || !options.compactShipping || options.OnlyBanks != nil || (options.ExperimentalPackedLayout != "records" && options.ExperimentalPackedLayout != "both") {
			return Report{}, fmt.Errorf("--experimental-packed-line-bytes requires compact shipping, full regeneration and --experimental-packed-layout=records or both")
		}
	}
	var placement *codegen.PackedPlacement
	if path := options.ExperimentalPackedPlacement; path != "" {
		if !options.CompactCode || !options.compactShipping || options.OnlyBanks != nil {
			return Report{}, fmt.Errorf("--experimental-packed-placement requires compact shipping and full regeneration")
		}
		p, err := readPlacement(path, options.ExperimentalPackedFastCount)
		if err != nil {
			return Report{}, fmt.Errorf("--experimental-packed-placement: %w", err)
		}
		placement = p
		if p.NativeUnits > 0 && options.ExperimentalWholeRuns == 0 {
			options.ExperimentalWholeRuns = p.NativeUnits
		}
	}
	if options.OptimizationReport != "" && (!options.CompactCode || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--optimization-report requires compact code and full regeneration")
	}
	semantic, semanticErr := codegen.ParseSemanticOptions(options.ExperimentalSemanticIR)
	if semanticErr != nil {
		return Report{}, semanticErr
	}
	if options.ClockCounters && semantic.Entries {
		return Report{}, fmt.Errorf("--clock-counters requires full block history, use -fno-entries")
	}
	if options.ClockCounters && !semantic.Loops {
		return Report{}, fmt.Errorf("--clock-counters requires -floops")
	}
	if options.ClockWindows && !semantic.Loops {
		return Report{}, fmt.Errorf("--clock-windows requires -floops")
	}
	if options.ExperimentalSemanticIR != "" && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-semantic-ir requires compact shipping and full regeneration")
	}
	if options.ExperimentalPackedTickets && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-packed-tickets requires compact shipping and full regeneration")
	}
	if options.ExperimentalPackedNarrow && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-packed-narrow requires compact shipping and full regeneration")
	}
	if options.ExperimentalPackedFamilies && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-packed-families requires compact shipping and full regeneration")
	}
	if options.ExperimentalPackedLiterals && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-packed-literals requires compact shipping and full regeneration")
	}
	if options.ExperimentalPackedFlow && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-packed-flow requires compact shipping and full regeneration")
	}
	if options.ExperimentalWholeRunLocals && options.ExperimentalWholeRuns <= 0 {
		return Report{}, fmt.Errorf("--experimental-whole-run-locals requires a positive --experimental-whole-runs budget")
	}
	if n := options.ExperimentalWholeRuns; n < 0 || n > 0 && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-whole-runs requires a nonnegative budget, compact shipping and full regeneration")
	}
	if n := options.ExperimentalNativeSpans; n < 0 || n > 0 && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-native-spans requires a nonnegative budget, compact shipping and full regeneration")
	}
	if n := options.ExperimentalSharedContinuations; n < 0 || n > 0 && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-shared-continuations requires a nonnegative budget, compact shipping and full regeneration")
	}
	if options.ExperimentalDecisionGraphs < 0 || options.ExperimentalDecisionGraphs > 0 && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-decision-graphs requires a nonnegative budget, compact shipping and full regeneration")
	}
	if options.ExperimentalNativeSelect && (!options.CompactCode || !options.compactShipping || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-native-select requires compact shipping and full regeneration")
	}
	if semantic.Calls && !options.ExperimentalDirectRoutes {
		return Report{}, fmt.Errorf("--experimental-semantic-ir=calls requires --experimental-direct-routes")
	}
	if options.ExperimentalScriptCalls != "" {
		if !options.CompactCode || !options.compactShipping || options.OnlyBanks != nil || options.ROMReadHintsOnly {
			return Report{}, fmt.Errorf("--experimental-script-calls requires compact shipping and full regeneration")
		}
		options.scriptCalls, err = loadScriptCalls(options.ExperimentalScriptCalls)
		if err != nil {
			return Report{}, fmt.Errorf("--experimental-script-calls: %w", err)
		}
	}
	if options.ExperimentalThreadedLinks && (!options.ExperimentalThreadedTargets || !options.compactShipping || !options.CompactCode || options.OnlyBanks != nil) {
		return Report{}, fmt.Errorf("--experimental-threaded-continuations requires --experimental-threaded-targets, full regeneration and compact shipping")
	}
	if options.ExperimentalDirectRoutes && (!options.CompactCode || !options.compactShipping) {
		return Report{}, fmt.Errorf("--experimental-direct-routes requires --compact-code and compact shipping")
	}
	if options.ExperimentalInternalTails && options.OnlyBanks != nil {
		return Report{}, fmt.Errorf("experimental internal tails requires full regeneration so the sparse registry and region wrappers stay synchronized")
	}
	if options.Jobs <= 0 {
		options.Jobs = runtime.NumCPU()
	}
	if options.ChunkThresholdBytes == 0 {
		options.ChunkThresholdBytes = defaultChunkThresholdBytes
	}
	if options.ChunkPCSpan == 0 {
		options.ChunkPCSpan = defaultChunkPCSpan
	}
	if options.MaxUnitBytes == 0 {
		options.MaxUnitBytes = defaultMaxUnitBytes
	}
	logf := options.Progress
	if logf == nil {
		logf = func(string, ...any) {}
	}

	if options.CompactCode {
		logf("compact code enabled (opcode helpers, shared dispatch and operand records)")
	}
	if options.ExperimentalSparseDispatch && options.OnlyBanks != nil {
		return Report{}, fmt.Errorf("--experimental-sparse-dispatch requires full regeneration")
	}
	if options.ExperimentalDirectWidthDemand && options.ExperimentalExactDirectCallMX {
		return Report{}, fmt.Errorf("--experimental-direct-width-demand and --experimental-exact-direct-call-mx are mutually exclusive")
	}
	indirect, err := newIndirectDiscovery(options)
	if err != nil {
		return Report{}, err
	}
	if options.ExperimentalDirectWidthDemand {
		logf("direct-call M/X: experimental width demand with live-state dispatch")
	} else if options.ExperimentalExactDirectCallMX {
		logf("direct-call M/X: experimental global inference (not per-site proof)")
	} else if options.PruneProvenCallMX {
		logf("direct-call M/X: block-local status proofs with live-state fallback")
	} else {
		logf("direct-call M/X: live-state dispatch (authored force_variant_at overrides retained)")
	}
	for _, pass := range plan.Passes {
		if pass.Skipped != "" {
			logf("optimization %s skipped: %s", pass.Name, pass.Skipped)
		}
	}
	repo, err := loadMappedRepository(options.ROMPath, options.ConfigDir, options.SuperFX, options.Relocations)
	if err != nil {
		return Report{}, err
	}
	var hooks hookInventory
	if options.OptimizationReport != "" {
		hooks = collectGameHooks(repo.banks, options.NoHLEHooks)
	}
	// Keep every authored function and width. Remove only optional guards
	// from the validated, per-run config before snapshotting barriers or
	// decoding, so every analysis and backend sees the same guest graph.
	suppressed := 0
	for _, bank := range repo.banks {
		cfg := bank.Config
		if options.NoHLEHooks {
			var mandatory string
			switch {
			case len(cfg.HLEFunctions) != 0:
				mandatory = "hle_func"
			case len(cfg.HLESPCUpload) != 0:
				mandatory = "hle_spc_upload"
			case len(cfg.HLEDispatch) != 0:
				mandatory = "hle_dispatch"
			case cfg.CopDispatch != "":
				mandatory = "cop_dispatch"
			}
			if mandatory != "" {
				return Report{}, fmt.Errorf("--no-hle-hooks: %s contains %s without a decoded fallback", bank.Path, mandatory)
			}
			suppressed += len(cfg.HLEFunctionsIf)
			clear(cfg.HLEFunctionsIf)
		}
		repo.nativeReturnBarriers = append(repo.nativeReturnBarriers, nativeReturnConfigBarriers(bank.ID, cfg)...)
	}
	if options.NoHLEHooks {
		logf("--no-hle-hooks: suppressed %d conditional game hook(s) before discovery", suppressed)
	}
	if len(options.ProvenDispatchFacts) > 0 {
		reportCount, applyErr := repo.applyProvenDispatchFacts(options.ProvenDispatchFacts, options.AllowMatchingAuthoredFacts)
		if applyErr != nil {
			return Report{}, applyErr
		}
		logf("experimental analysis overlay: applied %d statically proven dispatch facts", reportCount)
	}
	entryFactCounts, err := repo.applyProvenEntryFacts(options.ProvenEntryFacts, options.ProvenEntryTemplates)
	if err != nil {
		return Report{}, err
	}
	if entryFactCounts.routineRoots > 0 {
		logf("experimental analysis overlay: withheld %d statically derivable routine root(s)", entryFactCounts.routineRoots)
		if repo.templateFreeEntryFacts > 0 {
			logf("experimental analysis overlay: stripped authored metadata from %d canonical routine template(s)", repo.templateFreeEntryFacts)
		}
	}
	if entryFactCounts.continuations > 0 {
		logf("experimental analysis overlay: made %d exact continuation variant(s) resumable without duplicate activations", entryFactCounts.continuations)
	}
	if entryFactCounts.seeded > 0 {
		logf("experimental analysis overlay: seeded %d canonical entry template(s) absent from authored cfg", entryFactCounts.seeded)
	}
	repo.exactDirectCallMX = options.ExperimentalExactDirectCallMX
	repo.directWidthDemand = options.ExperimentalDirectWidthDemand
	repo.indirect = indirect
	repo.compactCode = options.CompactCode
	repo.clockHints = options.ClockHints
	repo.clockWindows = options.ClockWindows
	repo.clockCounters = options.ClockCounters
	repo.inventoryRegions = options.RegionReport != ""
	repo.inventoryLoops = options.LoopRegionReport != "" || semantic.RegionState || semantic.AlgorithmIR
	repo.shareIRRoutines = options.ShareIRRoutines
	repo.shareResolvedDispatch = options.ShareResolvedDispatch
	repo.compactShipping = options.compactShipping
	if spec := options.scriptCalls; spec != nil {
		repo.autoScriptCalls = spec.auto
		repo.scriptCallSites = make(map[uint32]bool, len(spec.cfg.Sites))
		for _, site := range spec.cfg.Sites {
			repo.scriptCallSites[decoder.Address24(spec.bank, site)] = true
		}
	}
	repo.outlineTailTransfers = options.OutlineTailTransfers
	repo.nativeHotPaths = options.ExperimentalNativeHotPaths
	repo.nativeRegions = options.ExperimentalNativeRegions
	repo.tuneCompactIR = options.ExperimentalTunedIR || options.ExperimentalComposedIR
	repo.composeCompactIR = options.ExperimentalComposedIR
	repo.dsp1ProjectionIR = options.ExperimentalDSP1ProjectionIR
	repo.nativeShortRuns = options.ExperimentalNativeShortRuns
	repo.wholeRuns = options.ExperimentalWholeRuns
	repo.packedPlacement = placement
	repo.packedLineBytes = options.ExperimentalPackedLineBytes
	var regionProfile *regions.Profile
	if options.RegionProfile != "" {
		if !semantic.RegionCountdown && !semantic.RegionStack && !semantic.RegionMultiExit {
			return Report{}, fmt.Errorf("--region-profile requires region-countdown, region-stack or region-multi-exit")
		}
		regionProfile, err = loadRegionProfile(options.RegionProfile, options.ROMPath)
		if err != nil {
			return Report{}, fmt.Errorf("--region-profile: %w", err)
		}
	}
	repo.semantic = semantic
	repo.reportOptimizations = options.OptimizationReport != ""
	repo.packedTickets = options.ExperimentalPackedTickets
	repo.packedNarrow = options.ExperimentalPackedNarrow
	repo.packedFamilies = options.ExperimentalPackedFamilies
	repo.packedLiterals = options.ExperimentalPackedLiterals
	repo.packedFlow = options.ExperimentalPackedFlow || (semantic.Chains && hot != nil)
	repo.wholeRunLocals = options.ExperimentalWholeRunLocals
	repo.nativeSpans = options.ExperimentalNativeSpans
	repo.packedPairs = options.ExperimentalPackedPairs
	repo.packedLayout = options.ExperimentalPackedLayout
	repo.packedFastCount = options.ExperimentalPackedFastCount
	repo.directRoutes = options.ExperimentalDirectRoutes
	repo.wramRegions = options.ExperimentalWRAMRegions
	repo.decisionGraphs = options.ExperimentalDecisionGraphs
	repo.sharedContinuations = options.ExperimentalSharedContinuations
	repo.nativeSelect = options.ExperimentalNativeSelect
	repo.packedSecondaryCalls = options.ExperimentalSecondaryCalls
	repo.packedSecondarySplit = options.ExperimentalSecondarySplit
	repo.compactNZ = options.ExperimentalCompactNZ
	repo.compactALU = options.ExperimentalCompactALU
	repo.inlinePackedDispatch = options.ExperimentalPackedDispatch
	repo.rdnmiReadSites = options.RdnmiReadSites
	repo.shipHooks = options.ShipHooks
	if options.CompactCode {
		repo.compactHotBlocks = hot
		if plan.Enabled["native-relocated-loops"] {
			if len(options.Relocations) == 0 {
				return Report{}, fmt.Errorf("-fnative-relocated-loops requires --relocate")
			}
			repo.relocatedLoops = make(map[uint32]struct{})
		}
		if len(repo.compactHotBlocks) > 0 {
			logf("compact code: preserving %d profiled block PCs as native", len(repo.compactHotBlocks))
		} else if repo.compactHotBlocks != nil {
			logf("warning: packed-runs without compact-hot-pcs.txt can pack frequently executed blocks; see v2regen hot-blocks")
		}
	}
	repo.shareReturnBlocks = options.ShareReturnBlocks
	repo.outlineFunctionEntry = options.OutlineFunctionEntry
	repo.pruneProvenCallMX = options.PruneProvenCallMX
	repo.eliminateDeadNZ = plan.Enabled["dead-nz"]
	repo.directWRAM = plan.Enabled["direct-wram"]
	repo.collectIR = options.IRReport != ""
	repo.collectPromoted = plan.Enabled["promote-state"] || options.ProgramReport != ""
	repo.promoteCheck = plan.Enabled["promote-check"]
	if options.PromoteBudget != nil || options.PromoteList != "" {
		if !plan.Enabled["promote-state"] {
			return Report{}, fmt.Errorf("--promote-budget and --promote-list require -fpromote-state")
		}
		choice, err := readPromoteList(options.PromoteList)
		if err != nil {
			return Report{}, err
		}
		if options.PromoteBudget != nil {
			if *options.PromoteBudget < 0 {
				return Report{}, fmt.Errorf("--promote-budget cannot be negative")
			}
			choice.Limited, choice.Budget = true, *options.PromoteBudget
		}
		repo.promoteChoice = choice
	}
	repo.promoteChoice.PredicateIR = plan.Enabled["predicate-ir"]
	repo.promoteChoice.Beam = plan.Enabled["beam-polls"]
	repo.promoteChoice.Dispatch = plan.Enabled["promote-dispatch"]
	repo.promoteChoice.Leaves = plan.Enabled["promote-leaves"]
	repo.promoteChoice.Returns = plan.Enabled["promote-returns"]
	repo.promoteChoice.Records = plan.Enabled["promote-records"]
	repo.promoteChoice.LoopRecords = plan.Enabled["promote-loop-records"]
	if options.PromotedReport != "" && !plan.Enabled["promote-state"] {
		return Report{}, fmt.Errorf("--promoted-report requires -fpromote-state")
	}
	if repo.collectPromoted && options.OnlyBanks != nil {
		return Report{}, fmt.Errorf("-fpromote-state and --program-report trace the whole program and cannot regenerate single banks")
	}
	if repo.hostNames, err = namedVariants(options.HostSources); err != nil {
		return Report{}, fmt.Errorf("--host-source: %w", err)
	}
	repo.software = emitter.SoftwareInterrupts(repo.image)
	if options.ROMReadHints != "" {
		repo.readHints = &ROMReadHints{}
	}
	repo.experimentalStoredTargets = options.ExperimentalStoredTargets
	repo.experimentalThreadedTargets = options.ExperimentalThreadedTargets
	repo.collectThreaded = options.ExperimentalThreadedLinks
	repo.parkClosedWaits = options.ExperimentalParkedWaits
	repo.allowDecodeBudgetStubs = options.ExperimentalStoredTargets && options.AllowStubs
	report := Report{Banks: len(repo.banks)}
	report.AnalysisFactsApplied = len(options.ProvenDispatchFacts)
	report.AnalysisEntryFactsApplied = entryFactCounts.routineRoots
	report.AnalysisContinuationFactsApplied = entryFactCounts.continuations
	report.AnalysisEntryTemplatesSeeded = entryFactCounts.seeded
	for _, bank := range repo.banks {
		report.InitialEntries += len(bank.Config.Entries)
	}
	logf("loaded %d banks and %d cfg entries", report.Banks, report.InitialEntries)

	repo.expandAutoVectors(logf)
	report.WrapperRoutes = repo.routeDBWrappers()
	for _, route := range report.WrapperRoutes {
		logf("wrapper autoroute: $%06X alias %s bypassed its DB wrapper (body $%06X); now %s", route.Wrapper, route.Name, route.Body, route.Routed)
	}
	repo.promoteCrossBankNames()
	report.PHARTSRoutes = repo.routePHARTSDispatch()
	for _, route := range report.PHARTSRoutes {
		logf("PHA/RTS autoroute: $%06X in %s dispatches through $%06X idx:%s count %d", route.Site, route.Owner, route.Table, route.IndexReg, route.Count)
	}
	repo.rebuildNames()
	if report.ObservedEntryRoots, err = repo.applyObservedDispatchCensus(options.ROMPath, options.ObservedDispatchCensus); err != nil {
		return report, err
	}
	if len(options.ObservedDispatchCensus) > 0 {
		logf("observed census: retained %d exact native M/X root(s); not static proofs; authored cfg unchanged", report.ObservedEntryRoots)
	}
	repo.discoverDispatchHelpers(options.Jobs, logf)

	for pass := 0; pass < variantFixpointPassLimit; pass++ {
		report.Passes = pass + 1
		added, decodeErr := repo.discoverVariants(options.Jobs)
		if decodeErr != nil {
			return report, decodeErr
		}
		exitChanged, routeCount := repo.inferExitMX(options.Jobs)
		report.ExitMXRoutes = routeCount
		logf("fixpoint %d: added %d variants; %d exit-M/X routes%s", pass+1, added, routeCount, map[bool]string{true: " changed", false: ""}[exitChanged])
		if added == 0 && !exitChanged {
			break
		}
		if pass == variantFixpointPassLimit-1 {
			return report, fmt.Errorf(
				"variant/exit-MX fixpoint did not converge in %d passes",
				variantFixpointPassLimit)
		}
	}
	report.AnalysisEntryFactsRediscovered = entryFactCounts.routineRoots - len(repo.dormantEntryRoots)
	report.AnalysisEntryTemplatesSynthesized = repo.templateFreeSynthesized
	if len(repo.dormantEntryRoots) > 0 {
		return report, repo.unrecoveredProvenEntryFactsError()
	}
	if repo.templateFreeSynthesized != repo.templateFreeEntryFacts {
		return report, fmt.Errorf("experimental static entry analysis synthesized %d/%d stripped routine template(s)", repo.templateFreeSynthesized, repo.templateFreeEntryFacts)
	}
	if entryFactCounts.routineRoots > 0 {
		logf("experimental analysis overlay: rediscovered %d/%d withheld routine root(s)", report.AnalysisEntryFactsRediscovered, entryFactCounts.routineRoots)
		if repo.templateFreeEntryFacts > 0 {
			logf("experimental analysis overlay: synthesized %d/%d canonical routine template(s)", repo.templateFreeSynthesized, repo.templateFreeEntryFacts)
		}
	}
	if repo.relocatedLoops != nil {
		for pc := range repo.relocatedLoops {
			repo.compactHotBlocks[pc] = struct{}{}
		}
		logf("compact code: %d unique instruction addresses in relocated cycles", len(repo.relocatedLoops))
	}
	repo.finalizeStaticEntryDiscoveries()
	report.StaticEntryDiscoveries = repo.sortedStaticEntryDiscoveries()
	for _, discovery := range report.StaticEntryDiscoveries {
		if discovery.CanonicalPromoted {
			report.StaticCanonicalPromotions++
		}
	}
	if len(report.StaticEntryDiscoveries) > 0 {
		logf("static variant discovery: synthesized %d exact entry variant(s) without authored declarations; %d singleton canonical promotion(s)", len(report.StaticEntryDiscoveries), report.StaticCanonicalPromotions)
	}

	for _, bank := range repo.banks {
		report.FinalEntries += len(bank.Config.Entries)
	}
	if repo.indirect != nil {
		logf("indirect targets: %d candidate records, %d unsized or unresolved patterns", len(indirect.candidates), len(indirect.unknown))
		if options.IndirectTargetReport != "" {
			if err := indirect.write(options.IndirectTargetReport, repo.image); err != nil {
				return report, err
			}
		}
	}
	if repo.readHints != nil {
		if err := repo.readHints.write(options.ROMReadHints); err != nil {
			return report, err
		}
		logf("ROM read hints: %d fixed indexed sites, %d physical bases, %d dynamic DB sites, %d decode issues", repo.readHints.FixedROMSites, len(repo.readHints.Bases), repo.readHints.DynamicBankSites, repo.readHints.DecodeIssues)
		if options.ROMReadHintsOnly {
			report.Elapsed = time.Since(started)
			return report, nil
		}
	}
	logf("emitting %d function variants with %d workers", report.FinalEntries, options.Jobs)
	var results map[byte][]*emitter.FunctionResult
	var contexts []*codegen.Context
	// Only the pruning below asks which widths decode alike.
	repo.wantEquivalences = true
	for prunePass := 0; prunePass < variantPrunePassLimit; prunePass++ {
		results, contexts, err = repo.emitFunctions(options.Jobs, options.OnlyBanks)
		if err != nil {
			return report, err
		}
		equivalencesAdded := repo.mergeEquivalences(results)
		pruned := repo.pruneDirtyVariants(results)
		if pruned == 0 && equivalencesAdded == 0 {
			break
		}
		logf("emit-truth prune %d: removed %d wrong-width variants; learned %d equivalences; re-emitting", prunePass+1, pruned, equivalencesAdded)
		if prunePass == variantPrunePassLimit-1 {
			return report, fmt.Errorf(
				"variant prune did not converge in %d passes",
				variantPrunePassLimit)
		}
	}
	repo.wantEquivalences = false

	loops, err := repo.loopRegions(results)
	if err != nil {
		return report, err
	}
	if loops != nil {
		loops.Policy = regions.Selection{Profile: regionProfile, Rounds: semantic.Rounds, Countdown: semantic.RegionCountdown, Stack: semantic.RegionStack, MultiExit: semantic.RegionMultiExit}
	}
	if semantic.AlgorithmIR {
		loops.Algorithms = loops.Lift()
		if semantic.IPLStreams {
			repo.iplStreams = selectIPLStreams(loops)
		}
		if semantic.WordStreams {
			repo.wordStreams = selectWordStreams(loops)
		}
	}
	if semantic.RegionLookups {
		repo.lookupPlans = loops.LookupPlans()
	}
	if semantic.AlgorithmLoops {
		repo.regionState = loops.AlgorithmPlans()
		if semantic.AlgorithmFill {
			loops.FillPlans()
		}
		if semantic.AlgorithmDispatch {
			loops.DispatchPlans(repo.regionState)
			for _, plan := range loops.State {
				if dp := plan.Dispatch; dp != nil {
					bank := byte(plan.Root.Address >> 16)
					dp.MirrorPB = canonicalBank(repo.byBank, bank^0x80) == bank
				}
			}
		}
	} else if semantic.RegionMemory {
		repo.regionState = loops.MemoryPlans(semantic.GraphState)
	} else if semantic.RegionTraversal {
		repo.regionState = loops.TraversalPlans(semantic.GraphState)
	} else if semantic.RegionExits {
		repo.regionState = loops.ResumePlans(semantic.GraphState)
	} else if semantic.GraphState && semantic.RegionState {
		repo.regionState = loops.GraphPlans()
	} else if semantic.RegionState {
		repo.regionState = loops.StatePlans()
	}
	if semantic.RegionAddresses {
		for _, p := range loops.State {
			p.PlanAddresses()
		}
	}
	if repo.collectPromoted {
		program := repo.planPromoted(results)
		repo.collectPromoted = false
		if options.ProgramReport != "" {
			repo.program = program
		}
		if plan.Enabled["promote-state"] {
			repo.promoted = program
		}
	}
	if repo.promoted != nil {
		logf("promoted state: %s", repo.promoted.Summary())
		logf("promoted stops: %v", repo.promoted.Stops())
		if plan.Enabled["drop-unreached"] {
			dropped, kept := repo.dropUnreached(results)
			logf("unreached widths: left out %d variants, kept %d", dropped, kept)
		}
		if options.PromotedReport != "" {
			if err := repo.reportPromoted(options.PromotedReport); err != nil {
				return report, err
			}
		}
		if repo.compactCatalog == nil {
			// The compact passes below emit everything once more. Ordinary
			// output has to do that here to get the promoted bodies.
			repo.promotedRecords = codegen.NewCompactCatalog()
			if results, contexts, err = repo.emitFunctions(options.Jobs, options.OnlyBanks); err != nil {
				return report, err
			}
		}
	}
	if repo.compactCatalog != nil {
		if repo.collectThreaded {
			links := repo.planThreaded(results, options.Jobs)
			repo.collectThreaded = false
			logf("threaded continuations: %d ROM links, %d selected handlers, %d indexed return sites", links, len(repo.threadedPlans), len(repo.indexedReturns))
		}
		repo.compactMacroSelection = repo.compactCatalog.RepeatedMacros()
		if repo.semantic.Summaries {
			// Build the immutable callee index only after width pruning converges.
			repo.leafEffects = map[codegen.Variant]*ir.LeafSummary{}
			candidates := map[codegen.Variant]*ir.RoutineFlow{}
			obstacles := map[codegen.Variant]string{}
			for _, bank := range repo.banks {
				r := results[bank.ID]
				for i, entry := range bank.Config.Entries {
					if i >= len(r) || r[i] == nil {
						continue
					}
					key := codegen.Variant{Address: decoder.Address24(bank.ID, entry.Start), M: entry.EntryMX.M & 1, X: entry.EntryMX.X & 1}
					if r[i].LeafEffects != nil {
						repo.leafEffects[key] = r[i].LeafEffects
					}
					if repo.semantic.Nested && r[i].LeafEffects == nil {
						obstacles[key] = r[i].SummaryObstacle
						if obstacles[key] == "" {
							obstacles[key] = "special-entry"
						}
					}
					if r[i].NestedFlow != nil {
						candidates[key] = r[i].NestedFlow
					}
				}
			}
			if repo.semantic.Nested {
				total := len(candidates)
				failures := codegen.ComposeNested(repo.leafEffects, candidates)
				logf("compact code: proved %d of %d nested caller variants after width pruning", total-len(candidates), total)
				direct, terminal, unique := codegen.NestedCensus(failures, obstacles)
				logf("compact code: nested first failure %v", direct)
				logf("compact code: nested terminal obstacles %v", terminal)
				logf("compact code: nested distinct endpoints %v", unique)
			}
		}
		if repo.semantic.Library || repo.semantic.Boundaries {
			var rounds int
			repo.semanticLibrary, rounds = repo.compactCatalog.ResolvePatterns(func(trial *codegen.CompactCatalog) {
				repo.parallelEntries(options.Jobs, options.OnlyBanks, func(task entryTask) {
					if r := results[task.bank.ID][task.index]; r != nil {
						r.RecountPatterns(trial)
					}
				})
			})
			if rounds > 0 {
				logf("compact code: selected %d templates after %d IR profitability round(s)", len(repo.semanticLibrary), rounds)
			}
		}
		if repo.semantic.Chains {
			repo.chainOwners = repo.compactCatalog.PrivateOwners()
		}
		if repo.semantic.NeedsInterruptFlow() {
			if repo.semantic.ProgramsRegisters() {
				// This graph only selects local guarded register operations. Do
				// not broaden the separate one-level interrupt-call frontier.
				edges := make(map[uint32][]uint32)
				for _, bank := range repo.banks {
					r := results[bank.ID]
					for i, entry := range bank.Config.Entries {
						if i >= len(r) || r[i] == nil {
							continue
						}
						pc := decoder.Address24(bank.ID, entry.Start)
						for _, callee := range r[i].InterruptCallees {
							owner := decoder.Address24(canonicalBank(repo.byBank, byte(callee>>16)), uint16(callee))
							edges[pc] = append(edges[pc], owner)
						}
					}
				}
				repo.interruptPrograms = ir.InterruptClosure(repo.compactCatalog.InterruptRoots, edges)
			}
			// Snapshot only after pruning. No worker can see a half-grown call
			// graph or promote its own descendants in traversal order.
			repo.interruptChildren = make(map[uint32]bool)
			for pc := range repo.compactCatalog.InterruptTargets() {
				owner := decoder.Address24(canonicalBank(repo.byBank, byte(pc>>16)), uint16(pc))
				repo.interruptChildren[owner] = true
			}
		}
		// Width pruning has converged. Select the exact sites once on the
		// surviving graphs, then share the normal final compact pass.
		// This selection cannot change decoding or add public roots.
		if repo.autoScriptCalls {
			plan, err := repo.discoverScripts(results)
			if err != nil {
				return report, err
			}
			options.scriptCalls.plan = plan
			repo.scriptCallSites = plan.sites
			repo.scriptPublicEntries = plan.public
			logf("automatic scripts: selected %d indexed call sites", len(plan.sites))
		}
		if repo.promoted != nil || (repo.autoScriptCalls && len(repo.scriptCallSites) != 0) ||
			len(repo.indexedReturns) > 0 || len(repo.threadedPrefixes) > 0 || len(repo.lookupPlans) > 0 || len(repo.iplStreams) > 0 || len(repo.wordStreams) > 0 ||
			len(repo.regionState) > 0 || repo.semantic.NeedsInterruptFlow() || len(repo.threadedPlans) > 0 ||
			len(repo.compactMacroSelection) > 0 || repo.semantic.Summaries || repo.semantic.Library ||
			repo.semantic.Boundaries || repo.semantic.Chains {
			logf("compact code: selected %d macros with recurring guest sites", len(repo.compactMacroSelection))
			// This uses the final variant registry. A macro replaces only
			// straight-line effects, so it cannot change dispatch demands.
			results, contexts, err = repo.emitFunctions(options.Jobs, options.OnlyBanks)
			if err != nil {
				return report, err
			}
		}
	}

	if options.ExperimentalInternalTails {
		report.InternalTailEntries, err = repo.exposeInternalTails(results)
		if err != nil {
			return report, err
		}
		logf("experimental internal tails: exposed %d exact decoded jump-entry variant(s); no new decoded roots or closed edge claims", report.InternalTailEntries)
	}
	if len(repo.threadedPlans) > 0 {
		for _, bank := range repo.banks {
			groups, guards, err := emitter.JoinThreadedBodies(results[bank.ID])
			if err != nil {
				return report, err
			}
			if groups > 0 {
				logf("threaded continuations: bank $%02X, %d groups, %d guarded edges", bank.ID, groups, guards)
			}
		}
	}
	report.CompactCode = options.CompactCode
	report.FinalEntries, report.Functions = 0, 0
	for _, bank := range repo.banks {
		report.FinalEntries += len(bank.Config.Entries)
	}
	for _, bankResults := range results {
		report.Functions += len(bankResults)
		for _, result := range bankResults {
			if result == nil {
				continue
			}
			// Use the final results, never discovery or speculative emissions.
			if ops := result.IROps; ops.Before != 0 || ops.After != 0 {
				if report.IROps == nil {
					report.IROps = &optimization.IROperationTotals{}
				}
				report.IROps.Variants++
				report.IROps.Before += ops.Before
				report.IROps.After += ops.After
				report.IROps.NetRemoved += ops.Before - ops.After
			}
			report.RemovedNZ += result.RemovedNZ
			report.DirectWRAMTransfers += result.DirectWRAMTransfers
			if result.DecodeBudgetStub {
				report.DecodeBudgetStubs++
			}
		}
	}
	for _, context := range contexts {
		report.TailTransferSites += context.TailTransferSites
		report.SharedDispatchSites += context.SharedDispatchSites
		report.ProvenCallSites += context.ProvenCallSites
	}
	if options.CompactCode {
		form := "inline"
		if options.OutlineTailTransfers {
			form = "outlined"
		}
		logf("paired-tail transfers: %d candidate site(s) in final emission (%s)", report.TailTransferSites, form)
	}
	if report.DecodeBudgetStubs != 0 {
		logf("%d exact variants exceeded the decode budget and remain hard AOT stubs (experimental --allow-stubs)", report.DecodeBudgetStubs)
	}
	report.NativeReturnTables = nativeReturnTableSites(results)
	for _, site := range report.NativeReturnTables {
		logf("native return-table $%06X via $%06X: %d open-prefix ROM references, %d M/X contexts; live-target fallback retained", site.SitePC, site.HelperPC, len(site.Targets), len(site.Modes))
	}
	report.SharedRegionBodies = repo.sharedRegionBodies
	report.SharedRegionContinuationWrappers = repo.sharedRegionWrappers
	report.SharedRegionContinuationFallbacks = repo.sharedRegionFallbacks
	report.SharedContinuationBodies = repo.sharedContinuationBodies
	report.SharedContinuationEdges = repo.sharedContinuationEdges
	report.SharedContinuationCalls = repo.sharedContinuationCalls
	if report.SharedRegionBodies > 0 || report.SharedRegionContinuationFallbacks > 0 {
		logf("resumable regions: emitted %d shared body/bodies with %d external continuation wrapper(s); %d exact continuation(s) retained standalone fallback bodies", report.SharedRegionBodies, report.SharedRegionContinuationWrappers, report.SharedRegionContinuationFallbacks)
	}
	if report.SharedContinuationBodies > 0 {
		logf("multi-owner continuations: emitted %d shared body/bodies; %d proven edge(s) produced %d exact no-activation call site(s)", report.SharedContinuationBodies, report.SharedContinuationEdges, report.SharedContinuationCalls)
	}
	repo.recordUnresolvedEmittedDemands(contexts)
	report.SemanticSourceSHA256, err = repo.semanticSourceSHA256(results)
	if err != nil {
		return report, err
	}
	logf("generated semantic source sha256 %s", report.SemanticSourceSHA256)

	// Resolve only the final graph, after pruning, promotion and placement.
	// Checkpoint hints participate in the emitted hash, never guest identity.
	var clockSource string
	if options.ClockHeader != "" {
		clockRows, err := clockBlocksWithProofs(results, options.ClockGuards)
		if err != nil {
			return report, err
		}
		if options.ClockHints {
			options.clockTags = make(map[uint32]uint8)
		}
		rowTags := options.clockTags
		if options.ClockCoarse {
			rowTags = nil // the tokens carry costs, not timing rows
		}
		clockSource, err = buildClockHeader(report.SemanticSourceSHA256, clockRows, rowTags)
		if err != nil {
			return report, err
		}
		if options.ClockCoarse {
			clockSource = coarseClockHeader(clockSource)
			options.clockCoarse = clockRows
			if options.ClockWide {
				options.clockWide = make(map[uint32]uint32)
			}
		}
	}
	files, changed, unresolved, oversized, err := repo.writeOutputs(options, results)
	if err != nil {
		return report, err
	}
	if options.IRReport != "" {
		if err := repo.writeIRReport(options.IRReport, results); err != nil {
			return report, fmt.Errorf("--ir-report: %w", err)
		}
	}
	if options.ProgramReport != "" {
		if err := repo.writeProgramReport(options.ProgramReport, results); err != nil {
			return report, err
		}
	}

	report.Files, report.ChangedFiles = files, changed
	report.GeneratedSHA256 = repo.generatedSHA256
	report.OutlinedEntries = repo.outlinedEntries
	report.SharedReturnSites = repo.sharedReturnSites
	if options.ClockHeader != "" {
		if options.ClockWide {
			clockSource = wideClockHeader(clockSource, options.clockWide, options.clockCoarse)
		}
		if _, err := writeIfChanged(options.ClockHeader, clockSource); err != nil {
			return report, err
		}
	}
	if options.ClockReport != "" {
		if err := writeClockReport(options.ClockReport, report.SemanticSourceSHA256, results); err != nil {
			return report, err
		}
	}
	if options.EffectReport != "" {
		if err := repo.writeEffectReport(options.EffectReport, report.SemanticSourceSHA256, results); err != nil {
			return report, err
		}
	}
	if options.LoopRegionReport != "" {
		if err := writeLoopRegions(options.LoopRegionReport, report.SemanticSourceSHA256, loops); err != nil {
			return report, err
		}
	}
	if options.OptimizationReport != "" {
		// Expand the same dependency closure as ParseSemanticOptions. Legacy
		// requests still carry the user's short list here, unlike -f overrides.
		enabled, err := optimization.SemanticPasses(options.ExperimentalSemanticIR)
		if err != nil {
			return report, err
		}
		coverage := repo.compactCatalog.OptimizationReport(report.SemanticSourceSHA256, enabled)
		coverage.Generated = report.GeneratedSHA256
		coverage.IROps = report.IROps
		hooks.addContexts(repo.banks, results)
		data, e := json.Marshal(regenerationCoverage{OptimizationReport: coverage, GameHooks: hooks, ScriptRoutes: repo.scriptRoutes, SharedUnits: repo.sharedUnits})
		if e != nil {
			return report, e
		}
		if _, e = writeIfChanged(options.OptimizationReport, string(data)+"\n"); e != nil {
			return report, e
		}
	}
	report.SharedIRRoutineBodies = repo.sharedIRRoutineStats.Bodies
	report.SharedIRRoutineEntries = repo.sharedIRRoutineStats.Entries
	report.SharedIntersections = repo.sharedIntersectionStats
	if path := options.Optimization.Manifest; path != "" {
		if err := writeOptimizationManifest(path, plan, report, repo.compactCatalog, options); err != nil {
			return report, err
		}
	}
	if options.RegionReport != "" {
		if err := repo.writeRegionReport(options.RegionReport, options.RegionRoots, options.RegionDispatch, options.RegionSelectors, results); err != nil {
			return report, fmt.Errorf("write region report: %w", err)
		}
		logf("wrote lowered IR region report to %s", options.RegionReport)
	}
	report.OversizedUnits = oversized
	for _, unit := range oversized {
		logf("unit over the size limit: %s", unit)
	}
	report.UnresolvedIndirects = unresolved
	report.StubHits, err = lintStubs(options.OutputDir)
	report.Elapsed = time.Since(started)
	if err != nil {
		return report, err
	}
	if report.StubHits == 0 {
		stamp := filepath.Join(options.OutputDir, ".v2_regen_stamp")
		if touchErr := os.WriteFile(stamp, nil, 0o644); touchErr != nil {
			return report, touchErr
		}
	} else if !options.AllowStubs {
		return report, fmt.Errorf("stub lint found %d emitted stub marker(s)", report.StubHits)
	}
	return report, nil
}

func loadRepository(romPath, configDir string) (*repository, error) {
	return loadMappedRepository(romPath, configDir, false, nil)
}

func loadMappedRepository(romPath, configDir string, superFX bool, relocations []rom.Relocation) (*repository, error) {
	image, err := rom.Load(romPath)
	if err != nil {
		return nil, err
	}
	code, err := rom.NewCodeMap(image, superFX, relocations)
	if err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(configDir, "bank*.cfg"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, fmt.Errorf("no bank*.cfg under %s", configDir)
	}
	repo := &repository{
		code: code, image: image, byBank: make(map[byte]*bankState), names: make(map[uint32]string),
		canonical: make(map[uint32]map[[2]uint8]struct{}), dispatchHelpers: make(map[uint32]string),
		provenDispatchMX:        make(map[uint32]struct{}),
		provenResumePCs:         make(map[uint32]struct{}),
		provenResumeEdges:       make(map[decoder.Variant]map[decoder.ResumeEdge]struct{}),
		provenContinuationCalls: make(map[decoder.Variant]map[decoder.ResumeEdge]decoder.Variant),
		flattenedResumeEdges:    make(map[decoder.Variant]map[decoder.ResumeEdge]struct{}),
		dormantEntryRoots:       make(map[decoder.Variant]struct{}),
		templateFreeEntryRoots:  make(map[decoder.Variant]struct{}),
		staticEntryDiscoveries:  make(map[decoder.Variant]analysis.EntryFact),
		exitMX:                  make(map[decoder.Variant]decoder.MX), forceVariants: make(map[uint32][2]uint8),
		validVariants: make(map[uint32]map[[2]uint8]struct{}), unresolved: make(map[codegen.Variant]struct{}),
		provenEquivalent:    make(map[uint32]map[[2]uint8]map[[2]uint8]struct{}),
		exactStaticVariants: make(map[codegen.Variant]struct{}),
		cumulativeDirty:     make(map[codegen.Variant]struct{}), cumulativeEmit: make(map[codegen.Variant]struct{}),
		cumulativePrune: make(map[codegen.Variant]struct{}),
	}
	for _, path := range paths {
		match := bankConfigRE.FindStringSubmatch(filepath.Base(path))
		if match == nil {
			continue
		}
		value, parseErr := strconv.ParseUint(match[1], 16, 8)
		if parseErr != nil {
			return nil, parseErr
		}
		cfg, loadErr := config.Load(path)
		if loadErr != nil {
			return nil, loadErr
		}
		bank := byte(value)
		state := &bankState{ID: bank, Path: path, Config: cfg}
		repo.banks = append(repo.banks, state)
		repo.byBank[bank] = state
		for _, entry := range cfg.Entries {
			address := decoder.Address24(bank, entry.Start)
			if repo.canonical[address] == nil {
				repo.canonical[address] = make(map[[2]uint8]struct{})
			}
			mx := [2]uint8{entry.EntryMX.M & 1, entry.EntryMX.X & 1}
			if _, exists := repo.canonical[address][mx]; exists {
				return nil, fmt.Errorf("%s: duplicate function entry $%06X M%dX%d", path, address, mx[0], mx[1])
			}
			repo.canonical[address][mx] = struct{}{}
		}
		for _, region := range cfg.DataRegions {
			repo.allDataRegions = append(repo.allDataRegions, decoder.DataRegion{Bank: region.Bank, Start: region.Start, End: region.End})
		}
		for site, mx := range cfg.ForceVariantAt {
			if _, found := repo.forceVariants[site&0xffffff]; !found {
				repo.forceVariants[site&0xffffff] = [2]uint8{mx.M & 1, mx.X & 1}
			}
		}
	}
	repo.rebuildNames()
	return repo, nil
}

func (repo *repository) expandAutoVectors(logf func(string, ...any)) {
	bank := repo.byBank[0]
	if bank == nil || !bank.Config.AutoVectors || len(repo.image) < 0x8000 {
		return
	}
	previous := len(bank.Config.Entries)
	bank.Config.Entries = config.AppendAutoVectorEntries(
		repo.image, bank.Config.Entries)
	for _, entry := range bank.Config.Entries[previous:] {
		address := decoder.Address24(0, entry.Start)
		if repo.canonical[address] == nil {
			repo.canonical[address] = make(map[[2]uint8]struct{})
		}
		repo.canonical[address][[2]uint8{
			entry.EntryMX.M & 1, entry.EntryMX.X & 1,
		}] = struct{}{}
		logf("auto_vectors: added %s at $00:%04X M%dX%d",
			entry.Name, entry.Start, entry.EntryMX.M&1, entry.EntryMX.X&1)
	}
}

func (repo *repository) promoteCrossBankNames() {
	claimed := make(map[string]struct{})
	for _, bank := range repo.banks {
		for _, entry := range bank.Config.Entries {
			if entry.Name != "" {
				claimed[entry.Name] = struct{}{}
			}
		}
	}
	for _, declaring := range repo.banks {
		for _, declaration := range declaring.Config.Names {
			target := repo.byBank[byte(declaration.Address>>16)]
			if target == nil {
				continue
			}
			present := false
			for _, entry := range target.Config.Entries {
				if entry.Start == uint16(declaration.Address) || entry.Name == declaration.Name {
					present = true
					break
				}
			}
			if _, used := claimed[declaration.Name]; used {
				present = true
			}
			if !present {
				target.Config.Entries = append(target.Config.Entries, config.Entry{Name: declaration.Name, Start: uint16(declaration.Address), EntryMX: config.MX{M: 1, X: 1}})
				claimed[declaration.Name] = struct{}{}
			}
		}
	}
}

func (repo *repository) rebuildNames() {
	repo.names = make(map[uint32]string)
	for _, bank := range repo.banks {
		for _, entry := range bank.Config.Entries {
			if entry.Name != "" {
				repo.names[decoder.Address24(bank.ID, entry.Start)] = entry.Name
			}
		}
		for _, declaration := range bank.Config.Names {
			if declaration.Name != "" {
				repo.names[declaration.Address&0xffffff] = declaration.Name
			}
		}
	}
	for address, name := range cloneNames(repo.names) {
		bank := byte(address >> 16)
		if bank < 0x40 || (bank >= 0x80 && bank < 0xc0) {
			mirror := address ^ 0x800000
			if _, exists := repo.names[mirror]; !exists {
				repo.names[mirror] = name
			}
		}
	}
}

func cloneNames(source map[uint32]string) map[uint32]string {
	result := make(map[uint32]string, len(source))
	for k, v := range source {
		result[k] = v
	}
	return result
}

func (repo *repository) discoverDispatchHelpers(jobs int, logf func(string, ...any)) {
	targets := make(map[uint32]struct{})
	var lock sync.Mutex
	repo.parallelEntries(jobs, nil, func(task entryTask) {
		bank, entry := task.bank, task.bank.Config.Entries[task.index]
		options := repo.entryDecodeOptions(*task.base, entryVariant(bank.ID, entry))
		options.DispatchHelpers = nil
		graph, err := decoder.DecodeFunction(repo.image, bank.ID, entry.Start, entry.EntryMX.M, entry.EntryMX.X, options)
		if err != nil {
			return
		}
		lock.Lock()
		defer lock.Unlock()
		for _, decoded := range graph.Instructions {
			ins := decoded.Instruction
			if ins.Mnemonic == "JSL" || (ins.Mnemonic == "JMP" && ins.Mode == cpu65816.LONG) {
				targets[ins.Operand&0xffffff] = struct{}{}
			}
		}
	})
	short, long := 0, 0
	for target := range targets {
		kind := decoder.ClassifyMappedHelper(repo.code, repo.image, byte(target>>16), uint16(target))
		if kind != "" {
			repo.dispatchHelpers[target] = kind
			if kind == "short" {
				short++
			} else {
				long++
			}
		}
	}
	logf("dispatch helpers: %d short, %d long (%d call targets scanned)", short, long, len(targets))
}

type variantDemandEvidence struct {
	Canonical bool
	Static    bool
	Kind      analysis.EntryKind
	Sources   []string
}

func mergeVariantDemand(left, right variantDemandEvidence) variantDemandEvidence {
	left.Canonical = left.Canonical || right.Canonical
	left.Static = left.Static || right.Static
	if left.Kind == "" {
		left.Kind = right.Kind
	} else if right.Kind != "" && left.Kind != right.Kind {
		left.Kind = ""
	}
	for _, source := range right.Sources {
		found := false
		for _, existing := range left.Sources {
			if existing == source {
				found = true
				break
			}
		}
		if !found {
			left.Sources = append(left.Sources, source)
		}
	}
	sort.Strings(left.Sources)
	return left
}

// reportIndexProvenance summarises where the index register of every indexed
// indirect call and jump comes from, once discovery has settled. With
// SNESRECOMP_INDEX_PROVENANCE set it also writes one line per site and function.
func (repo *repository) reportIndexProvenance(graphs []*decoder.Graph, jobs int) {
	sites := decoder.TraceIndexedIndirectSites(repo.image, graphs, repo.allDataRegions, jobs)
	fmt.Fprintln(os.Stderr, "v2regen:", decoder.IndexProvenanceSummary(sites))
	path := os.Getenv("SNESRECOMP_INDEX_PROVENANCE")
	if path == "" {
		return
	}
	var report strings.Builder
	for _, site := range sites {
		kind := "JMP"
		if site.Call {
			kind = "JSR"
		}
		fmt.Fprintf(&report, "%06X %s in %06X M%dX%d %-15s %s\n", site.SitePC, kind, site.FunctionEntry, site.M, site.X, site.Kind, site.Expression)
	}
	if err := os.WriteFile(path, []byte(report.String()), 0600); err != nil {
		fmt.Fprintln(os.Stderr, "v2regen: index provenance report:", err)
	}
}

// sideBySide runs analyses that only read the program, each on a core of its
// own if there may be more than one job, and joins what they find in order.
func sideBySide(jobs int, analyses ...func() []uint32) []uint32 {
	found := make([][]uint32, len(analyses))
	var wait sync.WaitGroup
	for i, analysis := range analyses {
		if jobs < 2 {
			found[i] = analysis()
			continue
		}
		wait.Go(func() { found[i] = analysis() })
	}
	wait.Wait()
	return slices.Concat(found...)
}

func (repo *repository) addRTLRoots(demands map[codegen.Variant]variantDemandEvidence, roots []decoder.Variant) {
	for _, root := range roots {
		bankID := canonicalBank(repo.byBank, byte(root.Address>>16))
		addr := decoder.Address24(bankID, uint16(root.Address))
		if len(repo.canonical[addr]) != 0 || repo.autorouteWindowBlocked(bankID, uint16(addr), 1, repo.nativeReturnBarriers) ||
			(addr != root.Address && repo.autorouteWindowBlocked(byte(root.Address>>16), uint16(addr), 1, repo.nativeReturnBarriers)) {
			continue // Preserve authored widths and overrides through bank aliases.
		}
		v := codegen.Variant{Address: root.Address, M: root.M, X: root.X}
		demands[v] = mergeVariantDemand(demands[v], variantDemandEvidence{})
	}
}

func (repo *repository) discoverVariants(jobs int) (int, error) {
	totalAdded := 0
	wantRTLTables := slices.ContainsFunc(repo.banks, func(bank *bankState) bool { return bank.Config.AutoRTLTables })
	wantRTLFields := slices.ContainsFunc(repo.banks, func(bank *bankState) bool { return bank.Config.AutoRTLFields })
	for round := 0; round < variantDiscoveryRoundLimit; round++ {
		demands := make(map[codegen.Variant]variantDemandEvidence)
		var lock sync.Mutex
		var firstErr error
		var graphs []*decoder.Graph
		// Retain only cycles from the final round. Earlier graphs can
		// have different return-width inferences and sibling boundaries.
		clear(repo.relocatedLoops)
		var fieldGraphs []*decoder.Graph
		var rtlFields []decoder.RTLFieldFact
		var rtlSelectors []decoder.RTLSelectorFact
		var decodeIssues int
		repo.parallelEntries(jobs, nil, func(task entryTask) {
			bank, entry := task.bank, task.bank.Config.Entries[task.index]
			options := repo.entryDecodeOptions(*task.base, entryVariant(bank.ID, entry))
			// Discover the same external continuations that emission will use.
			// Exit-M/X inference separately retains its full native graph.
			options.End = entry.End
			graph, err := decoder.DecodeFunction(repo.image, bank.ID, entry.Start, entry.EntryMX.M, entry.EntryMX.X, options)
			if err != nil {
				if repo.readHints != nil {
					lock.Lock()
					decodeIssues++
					lock.Unlock()
				}
				return
			}
			local := discoverGraphDemandEvidenceWithPolicy(graph, task.allStarts, repo.exactDirectCallMX, repo.forceVariants, repo.directWidthDemand)
			var fields []decoder.RTLFieldFact
			var selectors []decoder.RTLSelectorFact
			if wantRTLFields || wantRTLTables {
				options.DataRegions = repo.allDataRegions
				if wantRTLTables {
					selectors = decoder.RTLSelectorFacts(graph, options, bank.Config.AutoRTLTables)
				}
				if bank.Config.AutoRTLTables {
					repo.addRTLRoots(local, decoder.PackedRTLTargets(repo.image, graph, options))
				}
				if wantRTLFields {
					fields = decoder.RTLFieldFacts(graph, options, bank.Config.AutoRTLFields)
				}
			}
			if filter := os.Getenv("SNESRECOMP_TRACE_DEMAND"); filter != "" {
				if address, err := strconv.ParseUint(filter, 16, 24); err == nil {
					for variant, evidence := range local {
						if variant.Address == uint32(address) {
							fmt.Fprintf(os.Stderr, "v2regen: discovery $%06X M%dX%d -> $%06X M%dX%d sources=%v\n", graph.Entry.PC, graph.Entry.M, graph.Entry.X, variant.Address, variant.M, variant.X, evidence.Sources)
						}
					}
				}
			}
			var loops []uint32
			if repo.relocatedLoops != nil {
				loops = relocatedLoopPCs(graph)
			}
			lock.Lock()
			for _, pc := range loops {
				repo.relocatedLoops[pc] = struct{}{}
			}
			rtlFields = append(rtlFields, fields...)
			rtlSelectors = append(rtlSelectors, selectors...)
			if (repo.experimentalThreadedTargets || repo.readHints != nil || repo.indirect != nil) && !repo.experimentalStoredTargets {
				graphs = append(graphs, graph)
			}
			if repo.experimentalStoredTargets {
				graphs = append(graphs, graph)
				if entry.End == nil && entry.ExitMX == nil && entry.TailCallPC == nil && entry.EntrySOffset == 0 &&
					len(entryHLEObligations(bank.Config, entry.Start)) == 0 && len(bank.Config.ExcludeRanges) == 0 && len(bank.Config.HLEDispatch) == 0 {
					fieldGraphs = append(fieldGraphs, graph)
				}
			}
			for demand, evidence := range local {
				demands[demand] = mergeVariantDemand(demands[demand], evidence)
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
			lock.Unlock()
		})
		if firstErr != nil {
			return totalAdded, firstErr
		}
		if len(rtlSelectors) != 0 {
			o := decoder.Options{Code: repo.code, DataRegions: repo.allDataRegions, NativeReturnBarriers: repo.nativeReturnBarriers}
			repo.addRTLRoots(demands, decoder.RTLSelectorTargets(repo.image, rtlSelectors, o))
		}
		if len(rtlFields) != 0 {
			repo.addRTLRoots(demands, decoder.RTLFieldTargets(rtlFields))
		}
		if repo.experimentalStoredTargets {
			addresses := sideBySide(jobs,
				func() []uint32 { return decoder.StoredAddressReferences(repo.image, graphs) },
				func() []uint32 { return decoder.ForwardedFieldLiteralTargets(repo.image, fieldGraphs) },
				func() []uint32 {
					return decoder.StackedFieldTableTargetsWithOpenPrefixes(repo.image, graphs, fieldGraphs, repo.allDataRegions)
				},
				func() []uint32 { return decoder.OpenDispatchColdTargets(repo.image, fieldGraphs, repo.allDataRegions) },
				func() []uint32 {
					return decoder.StoredTableDispatchTargets(repo.image, fieldGraphs, repo.allDataRegions)
				},
				func() []uint32 {
					return decoder.LiteralLongPointerTargets(repo.image, fieldGraphs, repo.allDataRegions)
				},
				func() (found []uint32) {
					// Native stack inventories must not mine a body replaced by an
					// authored HLE/width/control-flow policy either.
					for _, graph := range fieldGraphs {
						found = append(found, decoder.PushedReturnTargets(graph)...)
						found = append(found, decoder.PEIReturnTargets(graph)...)
					}
					return found
				})
			for _, address := range addresses {
				for m := uint8(0); m < 2; m++ {
					for x := uint8(0); x < 2; x++ {
						v := codegen.Variant{Address: address, M: m, X: x}
						demands[v] = mergeVariantDemand(demands[v], variantDemandEvidence{})
					}
				}
			}
		}
		if repo.experimentalThreadedTargets {
			// Graph order follows worker scheduling; both queries are set-valued.
			passed := decoder.RegisterPassedCallTargets(repo.image, graphs)
			if repo.discoveryCache == nil {
				repo.discoveryCache = decoder.NewDiscoveryCache()
			}
			scripts := decoder.ScanThreadedScripts(repo.image, graphs, repo.allDataRegions, jobs, repo.discoveryCache)
			scripted := scripts.Targets
			anchored := decoder.AnchoredCodePointerTargets(repo.image, graphs, repo.allDataRegions)
			walked, limits := decoder.IndexedDispatchWalkTargets(repo.image, graphs, repo.allDataRegions, scripts, jobs, repo.discoveryCache)
			if len(limits) != 0 {
				fmt.Fprintf(os.Stderr, "v2regen: warning: the traced dispatch walk reached a limit (%s); some reachable routines are not rooted\n", strings.Join(limits, "; "))
			}
			fmt.Fprintf(os.Stderr, "v2regen: threaded targets: %d passed in a register, %d in interpreter scripts, %d in anchored tables, %d on traced dispatch walks\n", len(passed), len(scripted), len(anchored), len(walked))
			addresses := append(passed, scripted...)
			addresses = append(addresses, anchored...)
			addresses = append(addresses, walked...)
			for _, address := range addresses {
				for m := uint8(0); m < 2; m++ {
					for x := uint8(0); x < 2; x++ {
						v := codegen.Variant{Address: address, M: m, X: x}
						demands[v] = mergeVariantDemand(demands[v], variantDemandEvidence{})
					}
				}
			}
		}
		if repo.indirect != nil {
			repo.indirect.discover(repo, graphs, demands)
		}
		added := repo.applyDemands(demands)
		if added == 0 && repo.experimentalStoredTargets {
			// Reuse conditional native stream analysis only after the cheaper
			// direct/stored queries settle. New cold targets enter this same
			// worklist, so all strategies run again on their decoded bodies.
			configs := make(map[byte]*config.Config, len(repo.banks))
			for _, bank := range repo.banks {
				configs[bank.ID] = bank.Config
			}
			targets := sideBySide(jobs,
				func() []uint32 { return tooling.FiniteStoredTableTargets(repo.image, configs, graphs, fieldGraphs) },
				func() []uint32 {
					values := tooling.AnalyzeColdValueProvenance(repo.image, configs, graphs, fieldGraphs, &repo.coldValues)
					fmt.Fprintln(os.Stderr, "v2regen:", values.Summary())
					return values.Targets
				},
				func() []uint32 { return tooling.QueuedCallbackTargets(repo.image, configs, graphs, fieldGraphs) },
				func() []uint32 {
					return tooling.AnalyzeDecodedCommands(repo.image, configs, graphs, fieldGraphs).Targets
				})
			cold := make(map[codegen.Variant]variantDemandEvidence)
			for _, address := range targets {
				for m := uint8(0); m < 2; m++ {
					for x := uint8(0); x < 2; x++ {
						cold[codegen.Variant{Address: address, M: m, X: x}] = variantDemandEvidence{}
					}
				}
			}
			added = repo.applyDemands(cold)
		}
		totalAdded += added
		if added == 0 {
			if repo.readHints != nil {
				*repo.readHints = collectROMReadHints(repo.image, graphs, decodeIssues)
			}
			if repo.experimentalThreadedTargets {
				repo.reportIndexProvenance(graphs, jobs)
			}
			return totalAdded, nil
		}
	}
	return totalAdded, fmt.Errorf(
		"variant discovery exceeded %d rounds", variantDiscoveryRoundLimit)
}

func discoverGraphDemandEvidence(graph *decoder.Graph, siblingStarts map[uint16]struct{}, exactDirectCallMX bool, forceVariants map[uint32][2]uint8) map[codegen.Variant]variantDemandEvidence {
	return discoverGraphDemandEvidenceWithPolicy(graph, siblingStarts, exactDirectCallMX, forceVariants, false)
}

func discoverGraphDemandEvidenceWithPolicy(graph *decoder.Graph, siblingStarts map[uint16]struct{}, exactDirectCallMX bool, forceVariants map[uint32][2]uint8, directWidthDemand bool) map[codegen.Variant]variantDemandEvidence {
	var uncertain map[decoder.DecodeKey]uint8
	if directWidthDemand {
		uncertain = uncertainWidths(graph)
	}
	result := make(map[codegen.Variant]variantDemandEvidence)
	add := func(variant codegen.Variant, evidence variantDemandEvidence) {
		variant.Address &= 0xffffff
		variant.M &= 1
		variant.X &= 1
		result[variant] = mergeVariantDemand(result[variant], evidence)
	}
	all := func(address uint32) {
		for m := uint8(0); m < 2; m++ {
			for x := uint8(0); x < 2; x++ {
				add(codegen.Variant{Address: address, M: m, X: x}, variantDemandEvidence{})
			}
		}
	}
	// A restricted demand does not grant a static proof or force a
	// compiled callee. The emitter still selects by live M/X.
	demandWidths := func(address uint32, key decoder.DecodeKey) {
		unknown := uncertain[key]
		if unknown == 0 {
			add(codegen.Variant{Address: address, M: key.M, X: key.X}, variantDemandEvidence{})
			return
		}
		for m := uint8(0); m < 2; m++ {
			for x := uint8(0); x < 2; x++ {
				if (unknown&0x20 != 0 || m == key.M) && (unknown&0x10 != 0 || x == key.X) {
					add(codegen.Variant{Address: address, M: m, X: x}, variantDemandEvidence{})
				}
			}
		}
	}
	for _, exit := range graph.BoundaryExits {
		if graph.Instructions[exit] == nil {
			// A byte boundary need not coincide with this variant's next
			// instruction. Register its actual continuation without treating
			// speculative decode demand as proof of gameplay reachability.
			demandWidths(exit.PC, exit)
		}
	}
	for _, decoded := range graph.Instructions {
		ins := decoded.Instruction
		if target, ok := graph.LongCallContinuation(decoded); ok {
			all(target) // RTL resumes with the callee's live M/X, not the caller's.
		}
		if ins.NativeReturnTable != nil {
			for _, target := range ins.NativeReturnTable.Targets {
				all(target) // computed-address evidence, not gameplay reachability
			}
			// Still demand the native helper below: it is not an HLE or a
			// replacement implementation of the helper's register effects.
		}
		if len(ins.DispatchEntries) > 0 {
			if ins.DispatchKind == "rts_trick" {
				continue
			}
			for _, target := range ins.DispatchEntries {
				if target == 0 {
					continue
				}
				if ins.DispatchKind != "long" {
					target = uint32(byte(ins.Address>>16))<<16 | target&0xffff
				}
				if ins.DispatchMXProven {
					m, x := dispatchTargetMX(ins)
					add(codegen.Variant{Address: target, M: m, X: x}, variantDemandEvidence{
						Canonical: true, Static: true, Kind: analysis.EntryComputed,
						Sources: []string{"static.proven_dispatch"},
					})
				} else if (ins.Mnemonic == "JSL" || (ins.Mnemonic == "JMP" && ins.Mode == cpu65816.LONG)) && ins.DispatchIndexReg == "" {
					add(codegen.Variant{Address: target, M: 1, X: 1}, variantDemandEvidence{})
				} else if directWidthDemand && widthPreservingTable(ins) {
					demandWidths(target, decoded.Key)
				} else {
					all(target)
				}
			}
			continue
		}
		switch {
		case ins.Mnemonic == "JSR" && ins.Mode == cpu65816.ABS:
			address := uint32(byte(ins.Address>>16))<<16 | ins.Operand&0xffff
			if forced, found := forceVariants[ins.Address&0xffffff]; found {
				add(codegen.Variant{Address: address, M: forced[0], X: forced[1]}, variantDemandEvidence{
					Canonical: true, Kind: analysis.EntryRoutine, Sources: []string{"authored.force_variant"},
				})
			} else if exactDirectCallMX {
				add(codegen.Variant{Address: address, M: ins.M, X: ins.X}, variantDemandEvidence{
					Canonical: true, Static: true, Kind: analysis.EntryRoutine,
					Sources: []string{"static.direct_jsr"},
				})
			} else if directWidthDemand {
				demandWidths(address, decoded.Key)
			} else {
				all(address)
			}
		case ins.Mnemonic == "JSL":
			if forced, found := forceVariants[ins.Address&0xffffff]; found {
				add(codegen.Variant{Address: ins.Operand, M: forced[0], X: forced[1]}, variantDemandEvidence{
					Canonical: true, Kind: analysis.EntryRoutine, Sources: []string{"authored.force_variant"},
				})
			} else if exactDirectCallMX {
				add(codegen.Variant{Address: ins.Operand, M: ins.M, X: ins.X}, variantDemandEvidence{
					Canonical: true, Static: true, Kind: analysis.EntryRoutine,
					Sources: []string{"static.direct_jsl"},
				})
			} else if directWidthDemand {
				demandWidths(ins.Operand, decoded.Key)
			} else {
				all(ins.Operand)
			}
		case ins.Mnemonic == "JMP" && ins.Mode == cpu65816.LONG:
			if exactDirectCallMX {
				add(codegen.Variant{Address: ins.Operand, M: ins.M, X: ins.X}, variantDemandEvidence{
					Canonical: true, Static: true, Kind: analysis.EntryTailTarget,
					Sources: []string{"static.direct_long_jump"},
				})
			} else if directWidthDemand {
				demandWidths(ins.Operand, decoded.Key)
			} else {
				all(ins.Operand)
			}
		}
		for _, successor := range decoded.Successors {
			if _, known := siblingStarts[uint16(successor.PC)]; !known {
				continue
			}
			if graph.Instructions[successor] != nil {
				continue
			}
			demandWidths(successor.PC, successor)
		}
	}
	return result
}

func discoverGraphDemands(graph *decoder.Graph, siblingStarts map[uint16]struct{}, exactDirectCallMX bool, forceVariants map[uint32][2]uint8) map[codegen.Variant]struct{} {
	evidence := discoverGraphDemandEvidence(graph, siblingStarts, exactDirectCallMX, forceVariants)
	result := make(map[codegen.Variant]struct{}, len(evidence))
	for demand := range evidence {
		result[demand] = struct{}{}
	}
	return result
}

func dispatchTargetMX(instruction *cpu65816.Instruction) (uint8, uint8) {
	m, x := instruction.M&1, instruction.X&1
	if instruction.DispatchTerminal {
		return 1, 1
	}
	if instruction.DispatchSEP&0x20 != 0 {
		m = 1
	}
	if instruction.DispatchSEP&0x10 != 0 {
		x = 1
	}
	return m, x
}

func (repo *repository) applyDemands(demands map[codegen.Variant]variantDemandEvidence) int {
	keys := make([]codegen.Variant, 0, len(demands))
	for demand := range demands {
		keys = append(keys, demand)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Address != keys[j].Address {
			return keys[i].Address < keys[j].Address
		}
		if keys[i].M != keys[j].M {
			return keys[i].M < keys[j].M
		}
		return keys[i].X < keys[j].X
	})
	added := 0
	for _, demand := range keys {
		evidence := demands[demand]
		address := demand.Address & 0xffffff
		pc := uint16(address)
		offset, offsetErr := repo.code.Offset(repo.image, byte(address>>16), pc)
		if offsetErr != nil || offset < 0 || offset >= len(repo.image) {
			// The ordinary direct-call emitter diagnoses invalid LoROM
			// operands inline. Do not create an unreferenced external stub
			// merely because the decoder discovered one; symbolic emitted
			// demands are classified after emission below.
			continue
		}
		bankID := canonicalBank(repo.byBank, byte(address>>16))
		bank := repo.byBank[bankID]
		if bank == nil {
			continue
		}
		if repo.inDataRegion(bankID, pc) {
			continue
		}
		variant := decoder.Variant{Address: decoder.Address24(bankID, pc), M: demand.M & 1, X: demand.X & 1}
		if evidence.Static && evidence.Canonical {
			repo.exactStaticVariants[codegen.Variant{
				Address: variant.Address, M: variant.M, X: variant.X,
			}] = struct{}{}
		}
		found, base := false, (*config.Entry)(nil)
		for index := range bank.Config.Entries {
			entry := &bank.Config.Entries[index]
			if entry.Start != pc {
				continue
			}
			if base == nil {
				base = entry
			}
			if entry.EntryMX.M&1 == demand.M&1 && entry.EntryMX.X&1 == demand.X&1 {
				if repo.activateDemandedEntryRoot(bankID, entry) {
					added++
				}
				found = true
				break
			}
		}
		if found {
			continue
		}
		entry := config.Entry{Name: fmt.Sprintf("bank_%02X_%04X", bankID, pc), Start: pc, EntryMX: config.MX{M: demand.M & 1, X: demand.X & 1}}
		if base != nil {
			entry = *base
			entry.EntryMX = config.MX{M: demand.M & 1, X: demand.X & 1}
		}
		bank.Config.Entries = append(bank.Config.Entries, entry)
		if evidence.Static {
			repo.recordStaticEntryDiscovery(variant, evidence)
		}
		added++
	}
	if added > 0 {
		repo.rebuildNames()
	}
	return added
}

// recordUnresolvedEmittedDemands is deliberately driven by emission, not by
// decoder discovery. Direct calls to invalid LoROM operands diagnose inline
// and therefore need no external body; cfg-authorized dispatch paths still
// emit symbolic calls and do. A valid address inside an explicit data_region
// is also unemittable and must use the same trap body if an authored dispatch
// refers to it.
func (repo *repository) recordUnresolvedEmittedDemands(
	contexts []*codegen.Context) {
	for _, context := range contexts {
		if context == nil {
			continue
		}
		for demand := range context.Demands {
			address := demand.Address & 0xffffff
			pc := uint16(address)
			offset, offsetErr := repo.code.Offset(repo.image, byte(address>>16), pc)
			bankID := canonicalBank(repo.byBank, byte(address>>16))
			if bank := repo.byBank[bankID]; bank != nil && bank.Config != nil && bank.Config.HLEFunctions[pc] != "" {
				// An explicitly authored RAM-code replacement already has a real
				// body. Do not define a second, unresolved body for the same exact
				// variant merely because the bus address is outside ROM.
				authored := false
				for _, entry := range bank.Config.Entries {
					if entry.Start == pc && entry.EntryMX.M == demand.M && entry.EntryMX.X == demand.X {
						authored = true
						break
					}
				}
				if authored {
					continue
				}
			}
			if offsetErr != nil || offset < 0 || offset >= len(repo.image) ||
				repo.byBank[bankID] == nil || repo.inDataRegion(bankID, pc) {
				repo.unresolved[demand] = struct{}{}
			}
		}
	}
}

func canonicalBank(banks map[byte]*bankState, bank byte) byte {
	if banks[bank] != nil {
		return bank
	}
	if bank < 0x40 || (bank >= 0x80 && bank < 0xc0) {
		if banks[bank^0x80] != nil {
			return bank ^ 0x80
		}
	}
	return bank
}

func (repo *repository) inDataRegion(bank byte, pc uint16) bool {
	for _, r := range repo.allDataRegions {
		if r.Bank == bank && pc >= r.Start && pc < r.End {
			return true
		}
	}
	return false
}

func (repo *repository) inferExitMX(jobs int) (bool, int) {
	manual := make(map[decoder.Variant]decoder.MX)
	for _, bank := range repo.banks {
		for _, declaration := range bank.Config.ExitMXAt {
			for m := uint8(0); m < 2; m++ {
				for x := uint8(0); x < 2; x++ {
					manual[decoder.Variant{Address: declaration.Address & 0xffffff, M: m, X: x}] = decoder.MX{M: int8(declaration.Exit.M & 1), X: int8(declaration.Exit.X & 1)}
				}
			}
		}
	}
	current := cloneExitMap(repo.exitMX)
	for key, value := range manual {
		current[key] = value
	}
	for iteration := 0; iteration < exitMXInferenceIterationLimit; iteration++ {
		next := cloneExitMap(manual)
		var lock sync.Mutex
		repo.parallelEntries(jobs, nil, func(task entryTask) {
			bank, entry := task.bank, task.bank.Config.Entries[task.index]
			key := decoder.Variant{Address: decoder.Address24(bank.ID, entry.Start), M: entry.EntryMX.M & 1, X: entry.EntryMX.X & 1}
			if _, fixed := manual[key]; fixed {
				return
			}
			options := repo.entryDecodeOptions(*task.base, entryVariant(bank.ID, entry))
			options.CalleeExitMX = current
			graph, err := decoder.DecodeFunction(repo.image, bank.ID, entry.Start, entry.EntryMX.M, entry.EntryMX.X, options)
			if err != nil {
				return
			}
			modes, complete := decoder.AnalyzeExitModes(graph, current)
			if !complete {
				return // an incomplete walk is not an observed mixed return
			}
			exit := modes[0]
			if len(modes) > 1 {
				if !repo.directWidthDemand && !computedReturnExitChain(graph, current) {
					return // preserve the legacy mixed-exit policy
				}
				exit = decoder.AnalyzeExitMX(graph, current)
			}
			if exit.M == int8(entry.EntryMX.M&1) && exit.X == int8(entry.EntryMX.X&1) {
				return
			}
			lock.Lock()
			next[key] = exit
			lock.Unlock()
		})
		if exitMapsEqual(current, next) {
			current = next
			break
		}
		current = next
	}
	changed := !exitMapsEqual(repo.exitMX, current)
	repo.exitMX = current
	return changed, len(current)
}

// Limit this migration to computed-return/open-target dispatches and callers.
// Unknown widths propagate through calls until native REP/SEP/PLP proves an
// exact exit again. Unrelated legacy mixed summaries are not widened here.
func computedReturnExitChain(graph *decoder.Graph, exits map[decoder.Variant]decoder.MX) bool {
	if decoder.HasComputedReturn(graph) || decoder.HasOpenDispatch(graph) {
		return true
	}
	for _, d := range graph.Instructions {
		i := d.Instruction
		var target uint32
		switch {
		case i.Mnemonic == "JSL":
			target = i.Operand & 0xffffff
		case i.Mnemonic == "JSR" && i.Mode == cpu65816.ABS:
			target = i.Address&0xff0000 | i.Operand&0xffff
		default:
			continue
		}
		key := decoder.Variant{Address: target, M: d.Key.M, X: d.Key.X}
		exit, found := exits[key]
		if !found && (byte(target>>16) < 0x40 || byte(target>>16) >= 0x80 && byte(target>>16) < 0xc0) {
			key.Address ^= 0x800000
			exit, found = exits[key]
		}
		if found && (exit.M < 0 || exit.X < 0) {
			return true
		}
	}
	return false
}

func cloneExitMap(source map[decoder.Variant]decoder.MX) map[decoder.Variant]decoder.MX {
	result := make(map[decoder.Variant]decoder.MX, len(source))
	for k, v := range source {
		result[k] = v
	}
	return result
}
func exitMapsEqual(a, b map[decoder.Variant]decoder.MX) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A standalone decode can start at an internal label rather than its owner.
// These callers still receive a private map excluding the explicit owner.
func (repo *repository) decodeOptions(bank *bankState, current config.Entry) decoder.Options {
	options := repo.bankDecodeOptions(bank)
	delete(options.SiblingEntryPCs, current.Start)
	return repo.entryDecodeOptions(options, entryVariant(bank.ID, current))
}

// Bank-wide maps are immutable for the lifetime of one parallel pass. Rebuild
// them after discovery, root activation, width inference or pruning.
func (repo *repository) bankDecodeOptions(bank *bankState) decoder.Options {
	options := emitter.DecodeOptionsFromConfig(bank.ID, bank.Config)
	options.Code = repo.code
	options.NativeReturnTables = true
	options.NativeReturnBarriers = repo.nativeReturnBarriers
	for site := range repo.provenDispatchMX {
		if auth, found := options.IndirectDispatch[site]; found {
			auth.TargetMXProven = true
			options.IndirectDispatch[site] = auth
		}
	}
	options.DispatchHelpers = repo.dispatchHelpers
	options.DataRegions = repo.allDataRegions
	options.CalleeExitMX = repo.exitMX
	options.SiblingEntryPCs = make(map[uint16]struct{}, len(bank.Config.Entries))
	options.InternalResumePCs = make(map[uint16]struct{})
	for _, sibling := range bank.Config.Entries {
		if !repo.entryRootDormant(bank.ID, sibling) {
			options.SiblingEntryPCs[sibling.Start] = struct{}{}
		}
	}
	for address := range repo.provenResumePCs {
		if byte(address>>16) == bank.ID {
			options.InternalResumePCs[uint16(address)] = struct{}{}
		}
	}
	return options
}

func (repo *repository) entryDecodeOptions(options decoder.Options, owner decoder.Variant) decoder.Options {
	// Only this owner may resume through its exact proven edges.
	options.InternalResumeEdges = make(map[decoder.ResumeEdge]struct{})
	for edge := range repo.provenResumeEdges[owner] {
		options.InternalResumeEdges[edge] = struct{}{}
	}
	for edge := range repo.flattenedResumeEdges[owner] {
		options.InternalResumeEdges[edge] = struct{}{}
	}
	return options
}

type entryTask struct {
	bank      *bankState
	index     int
	base      *decoder.Options
	allStarts map[uint16]struct{} // demand discovery includes dormant entries
}

func (repo *repository) parallelEntries(jobs int, only map[byte]struct{}, fn func(entryTask)) {
	if jobs < 1 {
		jobs = 1
	}
	tasks := make(chan entryTask)
	var wait sync.WaitGroup
	for worker := 0; worker < jobs; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for task := range tasks {
				fn(task)
			}
		}()
	}
	for _, bank := range repo.banks {
		if only != nil {
			if _, selected := only[bank.ID]; !selected {
				continue
			}
		}
		base := repo.bankDecodeOptions(bank)
		base.SharedEntryPCs = true
		allStarts := base.SiblingEntryPCs
		if len(repo.dormantEntryRoots) != 0 {
			allStarts = make(map[uint16]struct{}, len(bank.Config.Entries))
			for _, entry := range bank.Config.Entries {
				allStarts[entry.Start] = struct{}{}
			}
		}
		for index, entry := range bank.Config.Entries {
			if repo.entryRootDormant(bank.ID, entry) {
				continue
			}
			tasks <- entryTask{bank, index, &base, allStarts}
		}
	}
	close(tasks)
	wait.Wait()
}

func (repo *repository) emitFunctions(jobs int, only map[byte]struct{}) (map[byte][]*emitter.FunctionResult, []*codegen.Context, error) {
	if repo.compactCode {
		repo.compactCatalog = codegen.NewProfiledCompactCatalog(repo.compactHotBlocks)
		repo.compactCatalog.RegionState = repo.regionState
		repo.compactCatalog.LookupPlans = repo.lookupPlans
		repo.compactCatalog.NativeShortRuns = repo.nativeShortRuns
		repo.compactCatalog.WholeRuns = repo.wholeRuns
		repo.compactCatalog.Placement = repo.packedPlacement
		repo.compactCatalog.PackedLineBytes = repo.packedLineBytes
		repo.compactCatalog.Semantic = repo.semantic
		repo.compactCatalog.ClockHints = repo.clockHints
		repo.compactCatalog.ClockWindows = repo.clockWindows
		repo.compactCatalog.ClockCounters = repo.clockCounters
		repo.compactCatalog.IndexedReturns = repo.indexedReturns
		repo.compactCatalog.ScriptCallSites = repo.scriptCallSites
		repo.compactCatalog.ScriptPublicEntries = repo.scriptPublicEntries
		repo.compactCatalog.AutoScriptCalls = repo.autoScriptCalls
		repo.compactCatalog.ThreadedCalls = len(repo.threadedPlans) != 0 || len(repo.indexedReturns) != 0
		if repo.reportOptimizations {
			repo.compactCatalog.Effectiveness = &codegen.Effectiveness{}
		}
		if repo.semantic.InterruptFrames || repo.semantic.InterruptDispatch || repo.semantic.NeedsInterruptFlow() {
			repo.compactCatalog.InterruptChildren = repo.interruptChildren
			repo.compactCatalog.InterruptPrograms = repo.interruptPrograms
			// Resolve a vector through the same bank ownership used for code
			// demand. This moves only the analysis hint. PHK still uses live PB.
			roots := emitter.InterruptRoots(repo.image)
			for pc, kind := range roots {
				bank := canonicalBank(repo.byBank, byte(pc>>16))
				owner := decoder.Address24(bank, uint16(pc))
				if _, exists := roots[owner]; !exists {
					roots[owner] = kind
				}
			}
			repo.compactCatalog.InterruptRoots = roots
		}
		repo.compactCatalog.SemanticLibrary = repo.semanticLibrary
		repo.compactCatalog.ChainOwners = repo.chainOwners
		repo.compactCatalog.LeafEffects = repo.leafEffects
		for key := range repo.leafEffects {
			repo.compactCatalog.NoteSemantic("LEAF", key.Address)
		}
		repo.compactCatalog.PackedTickets = repo.packedTickets
		repo.compactCatalog.PackedNarrow = repo.packedNarrow
		repo.compactCatalog.PackedFamilies = repo.packedFamilies
		repo.compactCatalog.PackedLiterals = repo.packedLiterals
		repo.compactCatalog.PackedFlow = repo.packedFlow
		repo.compactCatalog.WholeRunLocals = repo.wholeRunLocals
		repo.compactCatalog.NativeSpans = repo.nativeSpans
		repo.compactCatalog.NativeRegions = repo.nativeRegions
		repo.compactCatalog.PackedRunPairs = repo.packedPairs
		repo.compactCatalog.LayoutPackedHandlers = repo.packedLayout == "handlers" || repo.packedLayout == "both"
		repo.compactCatalog.PackedFastCount = repo.packedFastCount
		repo.compactCatalog.DirectRoutes = repo.directRoutes
		repo.compactCatalog.WRAMRegions = repo.wramRegions
		repo.compactCatalog.DecisionGraphs = repo.decisionGraphs
		repo.compactCatalog.SharedContinuations = repo.sharedContinuations
		repo.compactCatalog.NativeSelect = repo.nativeSelect
		repo.compactCatalog.PackedSecondaryCalls = repo.packedSecondaryCalls
		repo.compactCatalog.PackedSecondarySplit = repo.packedSecondarySplit
		repo.compactCatalog.LayoutPackedRecords = repo.packedLayout == "records" || repo.packedLayout == "both"
		repo.compactCatalog.ShareNZ = repo.compactNZ
		repo.compactCatalog.SharePackedALU = repo.compactALU != ""
		repo.compactCatalog.ShareNativeALU = repo.compactALU == "both"
		repo.compactCatalog.InlinePackedDispatch = repo.inlinePackedDispatch
		repo.compactCatalog.SetMacroSelection(repo.compactMacroSelection)
	}
	regionBodies, regionWrappers, err := repo.sharedRegionEmissionPlans(only)
	if err != nil {
		return nil, nil, err
	}
	continuationBodies, continuationCalls, err := repo.sharedContinuationEmissionPlans(only, regionBodies, regionWrappers)
	if err != nil {
		return nil, nil, err
	}
	repo.sharedRegionBodies = len(regionBodies)
	repo.sharedRegionWrappers = countResumeWrappers(repo.provenResumeEdges, regionWrappers)
	repo.sharedRegionFallbacks = countResumeTargets(repo.provenResumeEdges) - repo.sharedRegionWrappers
	repo.sharedContinuationEdges = countProvenContinuationCalls(repo.provenContinuationCalls)
	repo.routeContinuationCallsThroughResumeOwners(continuationCalls)
	for target, body := range continuationBodies {
		if regionWrappers[target] != nil {
			return nil, nil, fmt.Errorf("continuation $%06X M%dX%d is both a local-region wrapper and a multi-owner body", target.Address, target.M, target.X)
		}
		if localBody := regionBodies[target]; localBody != nil {
			oldHelper := localBody.HelperName
			localBody.HelperName = body.HelperName
			localBody.ExternalLinkage = true
			for _, wrapper := range regionWrappers {
				if wrapper.HelperName == oldHelper {
					wrapper.HelperName = body.HelperName
				}
			}
			continue
		}
		regionBodies[target] = body
	}
	repo.sharedContinuationBodies = len(continuationBodies)
	results := make(map[byte][]*emitter.FunctionResult)
	for _, bank := range repo.banks {
		if only == nil || containsBank(only, bank.ID) {
			results[bank.ID] = make([]*emitter.FunctionResult, len(bank.Config.Entries))
		}
	}
	contexts := make([]*codegen.Context, 0)
	var lock sync.Mutex
	var firstErr error
	repo.parallelEntries(jobs, only, func(task entryTask) {
		bank, index := task.bank, task.index
		entry := bank.Config.Entries[index]
		variant := entryVariant(bank.ID, entry)
		regionCalls := continuationCalls[variant]
		if regionWrappers[variant] != nil {
			// The decoded body is discarded for a public region wrapper. Its
			// containing owner/helper carries any exact internal call sites.
			regionCalls = nil
		}
		emitOptions := repo.functionOptions(bank, entry, repo.entryDecodeOptions(*task.base, variant))
		emitOptions.RegionBody, emitOptions.RegionWrapper = regionBodies[variant], regionWrappers[variant]
		emitOptions.RegionCalls = regionCalls
		context := emitOptions.Codegen
		result, err := emitter.EmitFunction(repo.image, bank.ID, entry.Start, entry.EntryMX.M, entry.EntryMX.X, emitOptions)
		if limit, ok := err.(*decoder.InstructionLimitError); ok && repo.allowDecodeBudgetStubs {
			name := fmt.Sprintf("%s_M%dX%d", entry.Name, entry.EntryMX.M&1, entry.EntryMX.X&1)
			result = &emitter.FunctionResult{DecodeBudgetStub: true, Source: fmt.Sprintf("/* decode budget exhausted (%d instructions); exact variant remains guarded, never interpreted. */\nRecompReturn %s(CpuState *cpu) {\n  return cpu_trace_unresolved_stub_trap(cpu, 0x%06xu, \"%s: decode budget exhausted\");\n}\n", limit.Limit, name, limit.Entry, name)}
			err = nil
		}
		lock.Lock()
		defer lock.Unlock()
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("emit bank $%02X entry $%04X M%dX%d: %w", bank.ID, entry.Start, entry.EntryMX.M&1, entry.EntryMX.X&1, err)
			}
			return
		}
		if index < 0 || index >= len(results[bank.ID]) {
			if firstErr == nil {
				firstErr = fmt.Errorf("internal entry ordering failure at $%02X:%04X", bank.ID, entry.Start)
			}
			return
		}
		results[bank.ID][index] = result
		contexts = append(contexts, context)
	})
	repo.sharedContinuationCalls = 0
	for _, bankResults := range results {
		for _, result := range bankResults {
			if result != nil {
				repo.sharedContinuationCalls += result.RegionCallsEmitted
			}
		}
	}
	return results, contexts, firstErr
}

func (repo *repository) functionOptions(bank *bankState, entry config.Entry, decode decoder.Options) emitter.FunctionOptions {
	context := codegen.NewContext()
	context.ROMSize, context.Names = len(repo.image), repo.names
	context.ROMMapper = repo.image.Mapper()
	context.ForceVariantAt = repo.forceVariants
	context.ValidVariants = repo.validVariants
	context.ProvenEquivalent = repo.provenEquivalent
	context.Compact, context.Promoted = repo.compactCatalog, repo.promotedRecords
	if context.Compact != nil {
		context.Promoted = context.Compact // every pass has a new one
	}
	context.OutlineTailTransfers = repo.outlineTailTransfers
	context.NativeHotPaths = repo.nativeHotPaths
	context.TuneCompactIR = repo.tuneCompactIR
	context.ComposeCompactIR = repo.composeCompactIR
	context.DSP1ProjectionIR = repo.dsp1ProjectionIR
	context.ShareResolvedDispatch = repo.shareResolvedDispatch
	context.ExactDirectCallMX = repo.exactDirectCallMX
	excludes := make([][2]uint16, 0, len(bank.Config.ExcludeRanges))
	for _, r := range bank.Config.ExcludeRanges {
		excludes = append(excludes, [2]uint16{r.Start, r.End})
	}
	_, hleSPC := uint16Set(bank.Config.HLESPCUpload)[entry.Start]
	var exit *decoder.MX
	if value, found := repo.exitMX[entryVariant(bank.ID, entry)]; found {
		copy := value
		exit = &copy
	}
	return emitter.FunctionOptions{
		CollectIR: repo.collectIR, CollectPromoted: repo.collectPromoted, Equivalences: repo.wantEquivalences, Promoted: repo.promoted, CheckPromoted: repo.promoteCheck, Software: repo.software,
		IPLStreams:      repo.iplStreams[ir.HandlerKey(entryVariant(bank.ID, entry))],
		WordStreams:     repo.wordStreams[ir.HandlerKey(entryVariant(bank.ID, entry))],
		ThreadedPrefix:  repo.threadedPrefixes[ir.HandlerKey(entryVariant(bank.ID, entry))],
		CollectThreaded: repo.collectThreaded, Threaded: repo.threadedPlans[ir.HandlerKey(entryVariant(bank.ID, entry))],
		Name: entry.Name, End: entry.End, EntrySOffset: entry.EntrySOffset,
		Decode: decode, Codegen: context,
		RdnmiReadSites:          repo.rdnmiReadSites,
		StripEntryNames:         repo.compactShipping,
		DirectWRAM:              repo.directWRAM,
		ShipHooks:               repo.shipHooks,
		ShareReturnBlocks:       repo.shareReturnBlocks,
		OutlineFunctionEntry:    repo.outlineFunctionEntry,
		InventoryRegions:        repo.inventoryRegions,
		InventoryLoops:          repo.inventoryLoops,
		ShareIRRoutines:         repo.shareIRRoutines,
		PruneProvenCallMX:       repo.pruneProvenCallMX,
		EliminateDeadNZ:         repo.eliminateDeadNZ,
		DisableCompactNZPruning: !repo.eliminateDeadNZ,
		ExcludeRanges:           excludes, TailCallPC: entry.TailCallPC, HLESPCUpload: hleSPC,
		SPCUploadReturn: bank.Config.HLESPCUploadReturns[entry.Start],
		HLEFunction:     bank.Config.HLEFunctions[entry.Start], HLEDispatch: bank.Config.HLEDispatch,
		HLEFunctionIf: bank.Config.HLEFunctionsIf[entry.Start], ExitMX: exit, UnresolvedAllowed: true,
		ParkClosedWaits: repo.parkClosedWaits,
	}
}

// routeContinuationCallsThroughResumeOwners mirrors an exact multi-owner call
// into every single-owner ancestor that decodes the source continuation as an
// internal block. Shared-region wrappers do not emit that block themselves;
// their root helper does. When closure sharing is unavailable both the child
// and ancestor retain generated copies, and both copies need the exact call.
func (repo *repository) routeContinuationCallsThroughResumeOwners(calls map[decoder.Variant]map[decoder.ResumeEdge]emitter.RegionCall) {
	reverse := make(map[decoder.Variant]map[decoder.Variant]struct{})
	for owner, edges := range repo.provenResumeEdges {
		for edge := range edges {
			if reverse[edge.Target] == nil {
				reverse[edge.Target] = make(map[decoder.Variant]struct{})
			}
			reverse[edge.Target][owner] = struct{}{}
		}
	}
	type routedCall struct {
		owner decoder.Variant
		edge  decoder.ResumeEdge
		call  emitter.RegionCall
	}
	var original []routedCall
	for owner, edges := range calls {
		for edge, call := range edges {
			original = append(original, routedCall{owner: owner, edge: edge, call: call})
		}
	}
	for _, call := range original {
		visited := map[decoder.Variant]struct{}{call.owner: {}}
		queue := []decoder.Variant{call.owner}
		for len(queue) != 0 {
			child := queue[0]
			queue = queue[1:]
			for parent := range reverse[child] {
				if _, seen := visited[parent]; seen {
					continue
				}
				visited[parent] = struct{}{}
				if calls[parent] == nil {
					calls[parent] = make(map[decoder.ResumeEdge]emitter.RegionCall)
				}
				calls[parent][call.edge] = call.call
				queue = append(queue, parent)
			}
		}
	}
}

// sharedRegionEmissionPlans selects only ownership trees whose externally
// entered continuation closures are identical to the corresponding subgraphs
// in the root owner. A continuation that owns another exact continuation is
// flattened into the same private body; this preserves local goto semantics
// without adding helper-to-helper activations. Multi-owner graphs and closure
// mismatches retain their standalone generated bodies.
func (repo *repository) sharedRegionEmissionPlans(only map[byte]struct{}) (map[decoder.Variant]*emitter.RegionBodyOptions, map[decoder.Variant]*emitter.RegionWrapperOptions, error) {
	bodies := make(map[decoder.Variant]*emitter.RegionBodyOptions)
	wrappers := make(map[decoder.Variant]*emitter.RegionWrapperOptions)
	repo.flattenedResumeEdges = make(map[decoder.Variant]map[decoder.ResumeEdge]struct{})
	if len(repo.provenResumeEdges) == 0 {
		return bodies, wrappers, nil
	}

	owners := make([]decoder.Variant, 0, len(repo.provenResumeEdges))
	targetOwners := make(map[decoder.Variant]map[decoder.Variant]struct{})
	for owner, edges := range repo.provenResumeEdges {
		owners = append(owners, owner)
		for edge := range edges {
			if targetOwners[edge.Target] == nil {
				targetOwners[edge.Target] = make(map[decoder.Variant]struct{})
			}
			targetOwners[edge.Target][owner] = struct{}{}
		}
	}
	sort.Slice(owners, func(i, j int) bool { return variantLess(owners[i], owners[j]) })

	for _, owner := range owners {
		bankID := byte(owner.Address >> 16)
		if only != nil && !containsBank(only, bankID) {
			continue
		}
		// Only roots build helpers. Descendant owners are flattened into their
		// unique root's region below.
		if len(targetOwners[owner]) != 0 {
			continue
		}
		bank, ownerEntry, found := repo.activeEntryForVariant(owner)
		if !found || bank.ID != bankID {
			continue
		}
		if bank.Config.HLEFunctions[ownerEntry.Start] != "" || uint16SliceContains(bank.Config.HLESPCUpload, ownerEntry.Start) {
			continue
		}

		nodes, targetSet, treeOK := repo.singleOwnerRegionTree(owner, targetOwners)
		if !treeOK {
			continue
		}
		unionEdges := repo.resumeEdgesForOwners(nodes)
		ownerOptions := repo.decodeOptions(bank, ownerEntry)
		ownerOptions.End = ownerEntry.End
		for edge := range unionEdges {
			ownerOptions.InternalResumeEdges[edge] = struct{}{}
		}
		ownerGraph, decodeErr := decoder.DecodeFunction(repo.image, bank.ID, ownerEntry.Start, ownerEntry.EntryMX.M, ownerEntry.EntryMX.X, ownerOptions)
		if decodeErr != nil {
			return nil, nil, fmt.Errorf("plan shared region $%06X M%dX%d: %w", owner.Address, owner.M, owner.X, decodeErr)
		}
		targets := make([]decoder.Variant, 0, len(targetSet))
		for target := range targetSet {
			targets = append(targets, target)
		}
		sort.Slice(targets, func(i, j int) bool { return variantLess(targets[i], targets[j]) })

		var shared []decoder.Variant
		for _, target := range targets {
			targetBank, targetEntry, targetFound := repo.activeEntryForVariant(target)
			if !targetFound || targetBank != bank {
				continue
			}
			targetOptions := repo.decodeOptions(bank, targetEntry)
			targetOptions.End = targetEntry.End
			targetNodes, _, targetTreeOK := repo.singleOwnerRegionTree(target, targetOwners)
			if !targetTreeOK {
				continue
			}
			for edge := range repo.resumeEdgesForOwners(targetNodes) {
				targetOptions.InternalResumeEdges[edge] = struct{}{}
			}
			targetGraph, targetErr := decoder.DecodeFunction(repo.image, bank.ID, targetEntry.Start, targetEntry.EntryMX.M, targetEntry.EntryMX.X, targetOptions)
			if targetErr != nil {
				return nil, nil, fmt.Errorf("plan shared continuation $%06X M%dX%d: %w", target.Address, target.M, target.X, targetErr)
			}
			start := decoder.DecodeKey{PC: target.Address, M: target.M & 1, X: target.X & 1}
			if !sameDecodeClosure(ownerGraph, targetGraph, start) {
				continue
			}
			shared = append(shared, target)
		}
		if len(shared) == 0 {
			continue
		}
		repo.flattenedResumeEdges[owner] = unionEdges

		helper := fmt.Sprintf("sr_region_%02X_%04X_M%dX%d", bank.ID, ownerEntry.Start, owner.M&1, owner.X&1)
		body := &emitter.RegionBodyOptions{HelperName: helper, OwnerPC: ownerEntry.Start}
		for index, target := range shared {
			selector := uint16(index + 1)
			body.Entries = append(body.Entries, emitter.RegionEntry{
				PC: uint16(target.Address), M: target.M, X: target.X, Selector: selector,
			})
			wrappers[target] = &emitter.RegionWrapperOptions{
				HelperName: helper, OwnerPC: ownerEntry.Start, Selector: selector,
			}
		}
		bodies[owner] = body
	}
	return bodies, wrappers, nil
}

// sharedContinuationEmissionPlans gives each acyclic multi-owner continuation
// one externally linked body and coalesces every cyclic ownership component
// into one selector-based body. Exact outside edges retain their current
// _entry_s/_hrv activation context; internal component edges become gotos.
// Registry-visible public wrappers remain the only paths that establish a new
// activation.
func (repo *repository) sharedContinuationEmissionPlans(only map[byte]struct{}, regionBodies map[decoder.Variant]*emitter.RegionBodyOptions, regionWrappers map[decoder.Variant]*emitter.RegionWrapperOptions) (map[decoder.Variant]*emitter.RegionBodyOptions, map[decoder.Variant]map[decoder.ResumeEdge]emitter.RegionCall, error) {
	bodies := make(map[decoder.Variant]*emitter.RegionBodyOptions)
	calls := make(map[decoder.Variant]map[decoder.ResumeEdge]emitter.RegionCall)
	type componentEntry struct {
		root     decoder.Variant
		helper   string
		selector uint16
	}
	componentEntries := make(map[decoder.Variant]componentEntry)
	for _, component := range repo.cyclicContinuationComponents() {
		root := component[0]
		bankID := byte(root.Address >> 16)
		if only != nil && !containsBank(only, bankID) {
			continue
		}
		_, rootEntry, found := repo.activeEntryForVariant(root)
		if !found {
			return nil, nil, fmt.Errorf("cyclic continuation component root $%06X M%dX%d has no active entry", root.Address, root.M, root.X)
		}
		helper := fmt.Sprintf("sr_continuation_%02X_%04X_M%dX%d", bankID, rootEntry.Start, root.M&1, root.X&1)
		entrySet := make(map[decoder.Variant]struct{}, len(component))
		for _, variant := range component {
			if byte(variant.Address>>16) != bankID {
				return nil, nil, fmt.Errorf("cyclic continuation component crosses banks at $%06X", variant.Address)
			}
			if _, _, active := repo.activeEntryForVariant(variant); !active {
				return nil, nil, fmt.Errorf("cyclic continuation component member $%06X M%dX%d has no active entry", variant.Address, variant.M, variant.X)
			}
			entrySet[variant] = struct{}{}
		}

		// Absorb any already-proven single-owner region rooted in the
		// component. Its public wrappers become selectors in the same body.
		for _, variant := range component {
			localBody := regionBodies[variant]
			if localBody == nil {
				continue
			}
			oldHelper := localBody.HelperName
			for wrapped, wrapper := range regionWrappers {
				if wrapper.HelperName == oldHelper {
					entrySet[wrapped] = struct{}{}
					delete(regionWrappers, wrapped)
				}
			}
			delete(regionBodies, variant)
		}

		internalEdges := make(map[decoder.ResumeEdge]struct{})
		for _, variant := range component {
			for edge := range repo.flattenedResumeEdges[variant] {
				internalEdges[edge] = struct{}{}
			}
			for edge := range repo.provenResumeEdges[variant] {
				internalEdges[edge] = struct{}{}
			}
		}
		for _, edges := range repo.provenContinuationCalls {
			for edge, target := range edges {
				if _, inComponent := entrySet[target]; inComponent {
					internalEdges[edge] = struct{}{}
				}
			}
		}
		repo.flattenedResumeEdges[root] = internalEdges

		entries := make([]decoder.Variant, 0, len(entrySet))
		for variant := range entrySet {
			if variant != root {
				entries = append(entries, variant)
			}
		}
		sort.Slice(entries, func(i, j int) bool { return variantLess(entries[i], entries[j]) })
		body := &emitter.RegionBodyOptions{HelperName: helper, OwnerPC: rootEntry.Start, ExternalLinkage: true}
		componentEntries[root] = componentEntry{root: root, helper: helper}
		for index, variant := range entries {
			selector := uint16(index + 1)
			body.Entries = append(body.Entries, emitter.RegionEntry{
				PC: uint16(variant.Address), M: variant.M, X: variant.X, Selector: selector,
			})
			regionWrappers[variant] = &emitter.RegionWrapperOptions{
				HelperName: helper, OwnerPC: rootEntry.Start, Selector: selector,
			}
			componentEntries[variant] = componentEntry{root: root, helper: helper, selector: selector}
		}
		bodies[root] = body
	}
	for owner, edges := range repo.provenContinuationCalls {
		bankID := byte(owner.Address >> 16)
		if only != nil && !containsBank(only, bankID) {
			continue
		}
		if _, _, found := repo.activeEntryForVariant(owner); !found {
			return nil, nil, fmt.Errorf("multi-owner continuation call owner $%06X M%dX%d has no active entry", owner.Address, owner.M, owner.X)
		}
		for edge, target := range edges {
			targetBank, targetEntry, found := repo.activeEntryForVariant(target)
			if !found || targetBank.ID != bankID {
				return nil, nil, fmt.Errorf("multi-owner continuation target $%06X M%dX%d has no active same-bank entry", target.Address, target.M, target.X)
			}
			helper := fmt.Sprintf("sr_continuation_%02X_%04X_M%dX%d", bankID, targetEntry.Start, target.M&1, target.X&1)
			selector := uint16(0)
			bodyTarget := target
			if component, inComponent := componentEntries[target]; inComponent {
				helper = component.helper
				selector = component.selector
				bodyTarget = component.root
			}
			if calls[owner] == nil {
				calls[owner] = make(map[decoder.ResumeEdge]emitter.RegionCall)
			}
			calls[owner][edge] = emitter.RegionCall{HelperName: helper, Selector: selector}
			if bodies[bodyTarget] == nil {
				bodies[bodyTarget] = &emitter.RegionBodyOptions{
					HelperName: helper, OwnerPC: targetEntry.Start, ExternalLinkage: true,
				}
			}
		}
	}
	return bodies, calls, nil
}

// cyclicContinuationComponents returns strongly connected ownership groups
// that include at least one multi-owner target. Sharing one selector-based
// generated body for the whole group turns internal transfers into gotos and
// avoids recursive helper calls or dependence on C tail-call optimization.
func (repo *repository) cyclicContinuationComponents() [][]decoder.Variant {
	graph := make(map[decoder.Variant]map[decoder.Variant]struct{})
	multiTargets := make(map[decoder.Variant]struct{})
	add := func(owner, target decoder.Variant) {
		if graph[owner] == nil {
			graph[owner] = make(map[decoder.Variant]struct{})
		}
		graph[owner][target] = struct{}{}
		if graph[target] == nil {
			graph[target] = make(map[decoder.Variant]struct{})
		}
	}
	for owner, edges := range repo.provenResumeEdges {
		for edge := range edges {
			add(owner, edge.Target)
		}
	}
	for owner, edges := range repo.provenContinuationCalls {
		for _, target := range edges {
			add(owner, target)
			multiTargets[target] = struct{}{}
		}
	}

	index := 0
	indices := make(map[decoder.Variant]int)
	lowlink := make(map[decoder.Variant]int)
	onStack := make(map[decoder.Variant]bool)
	var stack []decoder.Variant
	var components [][]decoder.Variant
	var connect func(decoder.Variant)
	connect = func(node decoder.Variant) {
		indices[node], lowlink[node] = index, index
		index++
		stack = append(stack, node)
		onStack[node] = true
		for next := range graph[node] {
			if _, seen := indices[next]; !seen {
				connect(next)
				if lowlink[next] < lowlink[node] {
					lowlink[node] = lowlink[next]
				}
			} else if onStack[next] && indices[next] < lowlink[node] {
				lowlink[node] = indices[next]
			}
		}
		if lowlink[node] != indices[node] {
			return
		}
		var component []decoder.Variant
		for {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[last] = false
			component = append(component, last)
			if last == node {
				break
			}
		}
		cyclic := len(component) > 1
		if !cyclic {
			_, cyclic = graph[component[0]][component[0]]
		}
		hasMultiTarget := false
		for _, variant := range component {
			if _, found := multiTargets[variant]; found {
				hasMultiTarget = true
				break
			}
		}
		if cyclic && hasMultiTarget {
			sort.Slice(component, func(i, j int) bool { return variantLess(component[i], component[j]) })
			components = append(components, component)
		}
	}
	vertices := make([]decoder.Variant, 0, len(graph))
	for node := range graph {
		vertices = append(vertices, node)
	}
	sort.Slice(vertices, func(i, j int) bool { return variantLess(vertices[i], vertices[j]) })
	for _, node := range vertices {
		if _, seen := indices[node]; !seen {
			connect(node)
		}
	}
	sort.Slice(components, func(i, j int) bool { return variantLess(components[i][0], components[j][0]) })
	return components
}

func (repo *repository) singleOwnerRegionTree(root decoder.Variant, targetOwners map[decoder.Variant]map[decoder.Variant]struct{}) (map[decoder.Variant]struct{}, map[decoder.Variant]struct{}, bool) {
	nodes := make(map[decoder.Variant]struct{})
	targets := make(map[decoder.Variant]struct{})
	visiting := make(map[decoder.Variant]struct{})
	var visit func(decoder.Variant) bool
	visit = func(owner decoder.Variant) bool {
		if _, active := visiting[owner]; active {
			return false
		}
		if _, visited := nodes[owner]; visited {
			return true
		}
		visiting[owner] = struct{}{}
		nodes[owner] = struct{}{}
		for edge := range repo.provenResumeEdges[owner] {
			if len(targetOwners[edge.Target]) != 1 {
				return false
			}
			targets[edge.Target] = struct{}{}
			if len(repo.provenResumeEdges[edge.Target]) != 0 && !visit(edge.Target) {
				return false
			}
		}
		delete(visiting, owner)
		return true
	}
	return nodes, targets, visit(root)
}

func (repo *repository) resumeEdgesForOwners(owners map[decoder.Variant]struct{}) map[decoder.ResumeEdge]struct{} {
	result := make(map[decoder.ResumeEdge]struct{})
	for owner := range owners {
		for edge := range repo.provenResumeEdges[owner] {
			result[edge] = struct{}{}
		}
	}
	return result
}

func (repo *repository) activeEntryForVariant(variant decoder.Variant) (*bankState, config.Entry, bool) {
	bank := repo.byBank[byte(variant.Address>>16)]
	if bank == nil {
		return nil, config.Entry{}, false
	}
	for _, entry := range bank.Config.Entries {
		if entryVariant(bank.ID, entry) == variant && !repo.entryRootDormant(bank.ID, entry) {
			return bank, entry, true
		}
	}
	return nil, config.Entry{}, false
}

func sameDecodeClosure(owner, standalone *decoder.Graph, start decoder.DecodeKey) bool {
	if owner == nil || standalone == nil || owner.Instructions[start] == nil || standalone.Instructions[start] == nil {
		return false
	}
	ownerClosure := graphInstructionClosure(owner, start)
	if len(ownerClosure) != len(standalone.Instructions) {
		return false
	}
	boundarySet := func(graph *decoder.Graph) map[decoder.DecodeKey]bool {
		result := make(map[decoder.DecodeKey]bool, len(graph.BoundaryExits))
		for _, key := range graph.BoundaryExits {
			result[key] = true
		}
		return result
	}
	ownerBoundaries, targetBoundaries := boundarySet(owner), boundarySet(standalone)
	for key, target := range standalone.Instructions {
		if _, found := ownerClosure[key]; !found {
			return false
		}
		// Equal PC/M/X sets alone do not prove equal behavior: configured
		// dispatch metadata, folded branches, and successor edges can differ
		// even when both decodes contain exactly the same instructions. Compare
		// all decoded fields (including future additions), conservatively.
		if target == nil || target.Instruction == nil || !reflect.DeepEqual(owner.Instructions[key], target) {
			return false
		}
		if ownerBoundaries[key] != targetBoundaries[key] {
			return false
		}
		for _, next := range target.Successors {
			if ownerBoundaries[next] != targetBoundaries[next] {
				return false
			}
		}
	}
	return true
}

func graphInstructionClosure(graph *decoder.Graph, start decoder.DecodeKey) map[decoder.DecodeKey]struct{} {
	result := make(map[decoder.DecodeKey]struct{})
	work := []decoder.DecodeKey{start}
	for len(work) > 0 {
		key := work[len(work)-1]
		work = work[:len(work)-1]
		decoded := graph.Instructions[key]
		if decoded == nil {
			continue
		}
		if _, visited := result[key]; visited {
			continue
		}
		result[key] = struct{}{}
		for _, successor := range decoded.Successors {
			if graph.Instructions[successor] != nil {
				work = append(work, successor)
			}
		}
	}
	return result
}

func variantLess(left, right decoder.Variant) bool {
	if left.Address != right.Address {
		return left.Address < right.Address
	}
	if left.M != right.M {
		return left.M < right.M
	}
	return left.X < right.X
}

func countResumeTargets(edges map[decoder.Variant]map[decoder.ResumeEdge]struct{}) int {
	targets := make(map[decoder.Variant]struct{})
	for _, ownerEdges := range edges {
		for edge := range ownerEdges {
			targets[edge.Target] = struct{}{}
		}
	}
	return len(targets)
}

func countResumeWrappers(edges map[decoder.Variant]map[decoder.ResumeEdge]struct{}, wrappers map[decoder.Variant]*emitter.RegionWrapperOptions) int {
	targets := make(map[decoder.Variant]struct{})
	for _, ownerEdges := range edges {
		for edge := range ownerEdges {
			if wrappers[edge.Target] != nil {
				targets[edge.Target] = struct{}{}
			}
		}
	}
	return len(targets)
}

func countProvenContinuationCalls(calls map[decoder.Variant]map[decoder.ResumeEdge]decoder.Variant) int {
	count := 0
	for _, edges := range calls {
		count += len(edges)
	}
	return count
}

func uint16SliceContains(values []uint16, wanted uint16) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func containsBank(set map[byte]struct{}, bank byte) bool { _, found := set[bank]; return found }
func uint16Set(values []uint16) map[uint16]struct{} {
	result := make(map[uint16]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

type emittedVariant struct{ result *emitter.FunctionResult }

func (repo *repository) mergeEquivalences(results map[byte][]*emitter.FunctionResult) int {
	added := 0
	for _, bankResults := range results {
		for _, result := range bankResults {
			if result == nil {
				continue
			}
			for _, equivalence := range result.Equivalences {
				address := equivalence.Address & 0xffffff
				if repo.provenEquivalent[address] == nil {
					repo.provenEquivalent[address] = make(map[[2]uint8]map[[2]uint8]struct{})
				}
				if repo.provenEquivalent[address][equivalence.From] == nil {
					repo.provenEquivalent[address][equivalence.From] = make(map[[2]uint8]struct{})
				}
				if _, found := repo.provenEquivalent[address][equivalence.From][equivalence.To]; !found {
					repo.provenEquivalent[address][equivalence.From][equivalence.To] = struct{}{}
					added++
				}
			}
		}
	}
	return added
}

func (repo *repository) pruneDirtyVariants(results map[byte][]*emitter.FunctionResult) int {
	emitted := make(map[codegen.Variant]emittedVariant)
	hardDirty := make(map[codegen.Variant]struct{}, len(repo.cumulativeDirty))
	for key := range repo.cumulativeDirty {
		hardDirty[key] = struct{}{}
	}
	garbageEvidence := make(map[codegen.Variant][]codegen.Variant)
	for _, bank := range repo.banks {
		bankResults := results[bank.ID]
		for index, entry := range bank.Config.Entries {
			if index >= len(bankResults) || bankResults[index] == nil {
				continue
			}
			key := codegen.Variant{Address: decoder.Address24(bank.ID, entry.Start), M: entry.EntryMX.M & 1, X: entry.EntryMX.X & 1}
			emitted[key] = emittedVariant{result: bankResults[index]}
			for _, evidence := range bankResults[index].GarbageEvidence {
				garbageEvidence[key] = append(garbageEvidence[key], codegen.Variant{Address: key.Address, M: evidence.Sibling[0], X: evidence.Sibling[1]})
			}
			// An unresolved control-flow edge is coverage debt, not evidence
			// of the wrong operand width. A clean-looking sibling must never
			// erase this exact live-M/X body merely because it has fewer traps.
		}
	}
	for key := range emitted {
		repo.cumulativeEmit[key] = struct{}{}
	}

	dirty := make(map[codegen.Variant]struct{}, len(hardDirty)+len(garbageEvidence))
	for key := range hardDirty {
		dirty[key] = struct{}{}
	}
	for key := range garbageEvidence {
		dirty[key] = struct{}{}
	}
	pruned := repo.computePrunable(dirty, repo.cumulativeEmit, repo.cumulativePrune)
	// A split-immediate proof is usable only when at least one sibling that
	// spans the BRK survives this same prune decision. Solve that dependency
	// before mutating the entry set; otherwise mutually speculative garbage
	// variants can incorrectly validate and prune one another.
	for iteration := 0; iteration < pruneProofIterationLimit; iteration++ {
		effective := make(map[codegen.Variant]struct{}, len(hardDirty)+len(garbageEvidence))
		for key := range hardDirty {
			effective[key] = struct{}{}
		}
		for key, siblings := range garbageEvidence {
			for _, sibling := range siblings {
				if _, exists := emitted[sibling]; !exists {
					continue
				}
				if _, old := repo.cumulativePrune[sibling]; old {
					continue
				}
				if _, pending := pruned[sibling]; pending {
					continue
				}
				effective[key] = struct{}{}
				break
			}
		}
		next := repo.computePrunable(effective, repo.cumulativeEmit, repo.cumulativePrune)
		dirty = effective
		if sameVariantSet(next, pruned) {
			pruned = next
			break
		}
		pruned = next
	}
	for key := range dirty {
		repo.cumulativeDirty[key] = struct{}{}
	}
	// Do not propagate "wrong width" through C references. A live-M/X call
	// references several alternatives; a missing alternative does not prove
	// its caller is invalid. The exact target guard remains the authority.
	if len(pruned) == 0 {
		repo.rebuildValidVariants()
		return 0
	}
	if os.Getenv("SNESRECOMP_TRACE_PRUNE") != "" {
		keys := make([]codegen.Variant, 0, len(pruned))
		for key := range pruned {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].Address != keys[j].Address {
				return keys[i].Address < keys[j].Address
			}
			if keys[i].M != keys[j].M {
				return keys[i].M < keys[j].M
			}
			return keys[i].X < keys[j].X
		})
		for _, key := range keys {
			fmt.Fprintf(os.Stderr, "v2regen: prune $%06X M%dX%d\n", key.Address, key.M, key.X)
		}
	}
	for key := range pruned {
		repo.cumulativePrune[key] = struct{}{}
	}
	for _, bank := range repo.banks {
		kept := bank.Config.Entries[:0]
		for _, entry := range bank.Config.Entries {
			key := codegen.Variant{Address: decoder.Address24(bank.ID, entry.Start), M: entry.EntryMX.M & 1, X: entry.EntryMX.X & 1}
			if _, drop := pruned[key]; !drop {
				kept = append(kept, entry)
			}
		}
		bank.Config.Entries = kept
	}
	repo.rebuildValidVariants()
	repo.rebuildNames()
	return len(pruned)
}

func (repo *repository) computePrunable(dirty, emitted, excluded map[codegen.Variant]struct{}) map[codegen.Variant]struct{} {
	pruned := make(map[codegen.Variant]struct{})
	for key := range dirty {
		if _, skip := excluded[key]; skip {
			continue
		}
		if _, required := repo.exactStaticVariants[key]; required {
			continue
		}
		if _, observed := repo.observedVariants[key]; observed {
			continue
		}
		canonical := repo.canonical[key.Address]
		if len(canonical) == 0 {
			canonical = map[[2]uint8]struct{}{{1, 1}: {}}
		}
		if _, isCanonical := canonical[[2]uint8{key.M, key.X}]; isCanonical {
			continue
		}
		for pair := range canonical {
			candidate := codegen.Variant{Address: key.Address, M: pair[0], X: pair[1]}
			if _, exists := emitted[candidate]; !exists {
				continue
			}
			if _, isDirty := dirty[candidate]; !isDirty {
				pruned[key] = struct{}{}
				break
			}
		}
	}
	return pruned
}

func sameVariantSet(left, right map[codegen.Variant]struct{}) bool {
	if len(left) != len(right) {
		return false
	}
	for key := range left {
		if _, found := right[key]; !found {
			return false
		}
	}
	return true
}

var directVariantCallRE = regexp.MustCompile(`([A-Za-z_]\w*)_M([01])X([01])\(cpu\)`)

func (repo *repository) scanDirectReferences(emitted map[codegen.Variant]emittedVariant) map[codegen.Variant]map[codegen.Variant]struct{} {
	nameToAddress := make(map[string]uint32)
	for _, bank := range repo.banks {
		for _, entry := range bank.Config.Entries {
			if entry.Name != "" {
				nameToAddress[entry.Name] = decoder.Address24(bank.ID, entry.Start)
			}
		}
	}
	resolve := func(name string) (uint32, bool) {
		if address, found := nameToAddress[name]; found {
			return address, true
		}
		match := syntheticNameRE.FindStringSubmatch(name)
		if match == nil {
			return 0, false
		}
		bank, bankErr := strconv.ParseUint(match[1], 16, 8)
		pc, pcErr := strconv.ParseUint(match[2], 16, 16)
		if bankErr != nil || pcErr != nil {
			return 0, false
		}
		return uint32(bank)<<16 | uint32(pc), true
	}
	refs := make(map[codegen.Variant]map[codegen.Variant]struct{})
	for caller, item := range emitted {
		for _, line := range strings.Split(item.result.Source, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "case 0:") || strings.HasPrefix(trimmed, "case 1:") || strings.HasPrefix(trimmed, "case 2:") || strings.HasPrefix(trimmed, "case 3:") || strings.HasPrefix(trimmed, "default:") {
				continue
			}
			for _, match := range directVariantCallRE.FindAllStringSubmatch(line, -1) {
				address, found := resolve(match[1])
				if !found {
					continue
				}
				m, _ := strconv.ParseUint(match[2], 10, 8)
				x, _ := strconv.ParseUint(match[3], 10, 8)
				target := codegen.Variant{Address: address & 0xffffff, M: uint8(m), X: uint8(x)}
				if target == caller {
					continue
				}
				if refs[caller] == nil {
					refs[caller] = make(map[codegen.Variant]struct{})
				}
				refs[caller][target] = struct{}{}
			}
		}
	}
	return refs
}

func (repo *repository) rebuildValidVariants() {
	repo.validVariants = make(map[uint32]map[[2]uint8]struct{})
	for _, bank := range repo.banks {
		for _, entry := range bank.Config.Entries {
			address := decoder.Address24(bank.ID, entry.Start)
			if repo.validVariants[address] == nil {
				repo.validVariants[address] = make(map[[2]uint8]struct{})
			}
			repo.validVariants[address][[2]uint8{entry.EntryMX.M & 1, entry.EntryMX.X & 1}] = struct{}{}
		}
	}
}

var stubMarkers = []string{"IndirectGoto: target", "IndirectGoto: dispatch table", "Call indirect SUPPRESSED", "Call: target unknown", "unresolvable cross-fn goto", "cpu_trace_unresolved_goto_trap", "cpu_trace_unresolved_stub_trap(cpu", "Goto with no successor", "unresolvable cross-bank goto", "unresolved IndirectGoto"}

func lintStubs(directory string) (int, error) {
	paths, err := filepath.Glob(filepath.Join(directory, "*_v2.c"))
	if err != nil {
		return 0, err
	}
	hits := 0
	for _, path := range paths {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return hits, readErr
		}
		text := string(data)
		for _, marker := range stubMarkers {
			hits += strings.Count(text, marker)
		}
	}
	return hits, nil
}

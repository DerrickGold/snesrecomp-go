package regen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// Keep the mapping between existing standalone switches and policy names
// bidirectional. Both front ends go through this adapter, including callers
// that construct regen.Options directly.
func (o *Options) optimizationSwitches() map[string]*bool {
	return map[string]*bool{
		"prune-proven-call-mx":    &o.PruneProvenCallMX,
		"outline-function-entry":  &o.OutlineFunctionEntry,
		"share-return-blocks":     &o.ShareReturnBlocks,
		"outline-tail-transfers":  &o.OutlineTailTransfers,
		"share-intersections":     &o.ShareIntersections,
		"share-ir-routines":       &o.ShareIRRoutines,
		"share-resolved-dispatch": &o.ShareResolvedDispatch,
		"tuned-ir":                &o.ExperimentalTunedIR,
		"composed-ir":             &o.ExperimentalComposedIR,
		"direct-routes":           &o.ExperimentalDirectRoutes,
		"packed-flow":             &o.ExperimentalPackedFlow,
		"packed-narrow":           &o.ExperimentalPackedNarrow,
		"packed-families":         &o.ExperimentalPackedFamilies,
		"packed-literals":         &o.ExperimentalPackedLiterals,
	}
}

func resolveOptimizations(o *Options) (optimization.Plan, map[uint32]struct{}, error) {
	var empty optimization.Plan
	r := &o.Optimization
	var hot map[uint32]struct{}
	var err error
	switch r.Profile {
	case "":
		if o.CompactCode {
			o.compactShipping, err = loadCompactShipping(o.ConfigDir)
			if err != nil {
				return empty, nil, err
			}
		}
	case "shipping":
		o.compactShipping = true
	case "diagnostic":
		o.compactShipping = false
	default:
		return empty, nil, fmt.Errorf("unknown --profile %q, want diagnostic or shipping", r.Profile)
	}
	if o.CompactCode {
		hot, err = loadCompactProfile(o.ConfigDir)
		if err != nil {
			return empty, nil, err
		}
	}
	if o.compactShipping {
		o.ShipHooks = true
	}
	t := optimization.Target{Compact: o.CompactCode, Shipping: o.compactShipping, HasNativeExceptions: hot != nil, Semantic: o.ExperimentalSemanticIR, Explicit: map[string]bool{}}
	switches := o.optimizationSwitches()
	for k, b := range switches {
		t.Explicit[k] = *b
	}
	// Legacy options are explicit requests. Keep the existing errors for
	// incompatible profiles rather than silently substituting another backend.
	if t.Semantic != "" {
		old, err := codegen.ParseSemanticOptions(t.Semantic)
		if err != nil {
			return empty, nil, err
		}
		if !t.Compact || !t.Shipping || o.OnlyBanks != nil {
			return empty, nil, fmt.Errorf("--experimental-semantic-ir requires compact shipping and full regeneration")
		}
		if old.ShareCallExits && !old.Calls && !o.ExperimentalDirectRoutes && !slices.Contains(r.Overrides, "direct-routes") {
			return empty, nil, fmt.Errorf("--experimental-semantic-ir=share-call-exits requires --experimental-direct-routes")
		}
		if old.Calls && !o.ExperimentalDirectRoutes && !slices.Contains(r.Overrides, "direct-routes") {
			return empty, nil, fmt.Errorf("--experimental-semantic-ir=calls requires --experimental-direct-routes")
		}
	}
	p, err := optimization.Resolve(*r, t)
	if err != nil {
		return empty, nil, err
	}
	if !p.Enabled["packed-runs"] {
		hot = nil
	} else if hot == nil {
		hot = map[uint32]struct{}{}
	}
	for k, b := range switches {
		// Keep an invalid explicit legacy switch for Run's profile checks.
		// An unrelated override must not turn a configuration error into success.
		shippingOnly := k == "direct-routes" || strings.HasPrefix(k, "packed-")
		if *b && (len(r.Overrides) == 0 || (shippingOnly && !t.Shipping && !slices.Contains(r.Overrides, "no-"+k))) {
			continue
		}
		*b = p.Enabled[k]
	}
	// Preserve the legacy invocation for the emitter. The site report
	// expands prerequisites independently of which CLI spelling was used.
	if r.Level != "" || len(r.Overrides) > 0 {
		o.ExperimentalSemanticIR = p.Semantic
	}
	if r.Manifest == "" && o.OnlyBanks == nil && !o.ROMReadHintsOnly {
		path := filepath.Join(o.OutputDir, "optimization-manifest.json")
		// Refresh a previous automatic manifest on a subsequent ordinary run
		// without adding new sidecars to existing builds.
		if _, e := os.Stat(path); r.Level != "" || len(r.Overrides) > 0 || r.Profile != "" || (e == nil && !o.ROMReadHintsOnly) {
			r.Manifest = path
		}
	}
	if r.Manifest != "" && o.ROMReadHintsOnly {
		return empty, nil, fmt.Errorf("--optimization-manifest requires code generation")
	}
	if err := o.validateReportPaths(); err != nil {
		return empty, nil, err
	}
	return p, hot, nil
}

func (o Options) validateReportPaths() error {
	autoScripts := o.ExperimentalScriptCalls == "auto"
	if !autoScripts && o.IRReport == "" && o.EffectReport == "" && o.IndirectTargetReport == "" && o.Optimization.Manifest == "" && o.OptimizationReport == "" && o.ProgramReport == "" && o.PromotedReport == "" && o.ClockReport == "" && o.ClockHeader == "" {
		return nil
	}
	paths := []string{
		filepath.Join(o.OutputDir, nativeFamiliesFile), filepath.Join(o.OutputDir, ".v2_regen_stamp"),
		filepath.Join(o.ConfigDir, "compact-code.json"), filepath.Join(o.ConfigDir, "compact-hot-pcs.txt"),
		o.ROMPath, o.LoopRegionReport, o.RegionReport, o.ROMReadHints, o.ExperimentalPackedPlacement, o.ExperimentalScriptCalls,
	}
	paths = append(paths, o.PromoteList)
	paths = append(paths, o.HostSources...)
	paths = append(paths, o.ReservedPaths...)
	paths = append(paths, o.ObservedDispatchCensus...)
	type reportPath struct{ flag, path string }
	outputs := []reportPath{{"--optimization-manifest", o.Optimization.Manifest}, {"--optimization-report", o.OptimizationReport},
		{"--ir-report", o.IRReport}, {"--program-report", o.ProgramReport}, {"--promoted-report", o.PromotedReport}, {"--clock-report", o.ClockReport},
		{"--effect-report", o.EffectReport}, {"--clock-header", o.ClockHeader}, {"--indirect-target-report", o.IndirectTargetReport}}
	if autoScripts {
		report := filepath.Join(o.OutputDir, scriptCallsReport)
		if _, err := os.Lstat(report); err == nil && !isGeneratedDiscovery(report) {
			return fmt.Errorf("--experimental-script-calls cannot replace unrelated report %s", report)
		}
		outputs = append(outputs, reportPath{"--experimental-script-calls", report})
	}
	for _, out := range outputs {
		if out.path == "" {
			continue
		}
		target, err := filepath.Abs(out.path)
		if err != nil {
			return err
		}
		conflict := fmt.Errorf("%s needs its own output path", out.flag)
		if out.flag == "--clock-header" {
			if err := checkClockHeader(target); err != nil {
				return err
			}
		} else {
			switch strings.ToLower(filepath.Ext(target)) {
			case ".c", ".h", ".cfg":
				return conflict
			}
		}
		file, _ := os.Stat(target)
		for _, s := range paths {
			if s == "" {
				continue
			}
			p, err := filepath.Abs(s)
			if err != nil {
				return err
			}
			if p == target {
				return conflict
			}
			if file != nil {
				if in, err := os.Stat(p); err == nil && os.SameFile(file, in) {
					return conflict
				}
			}
		}
		paths = append(paths, target)
	}
	return nil
}

func writeOptimizationManifest(path string, p optimization.Plan, r Report, c *codegen.CompactCatalog, o Options) error {
	m := optimization.Manifest{Generated: r.GeneratedSHA256, Version: 1, Plan: p, Source: r.SemanticSourceSHA256, Overrides: o.Optimization.Overrides,
		Runtime: "unmeasured (null). Static counts are compiler transformations, not execution counts."}
	if o.OnlyBanks != nil {
		for bank := range o.OnlyBanks {
			m.Banks = append(m.Banks, fmt.Sprintf("%02X", bank))
		}
		slices.Sort(m.Banks)
	}
	m.IROps = r.IROps
	m.Settings = o.additionalSettings()
	if c != nil {
		m.Events = c.SemanticCounts()
	}
	counts := optimizationEvidence(r, c)
	if p.Enabled["composed-ir"] {
		delete(counts, "dead-nz")
	}
	for i := range m.Passes {
		row := &m.Passes[i]
		if count, ok := counts[row.Name]; ok && row.Enabled {
			row.StaticCount = &count
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	_, err = writeIfChanged(path, string(data)+"\n")
	return err
}

// Include nonzero legacy switches and budgets so two runs at one level
// can be distinguished. Keep local paths and observed game data out.
func (o Options) additionalSettings() map[string]any {
	values := map[string]any{
		"clock-hints":    o.ClockHints,
		"clock-windows":  o.ClockWindows,
		"clock-coarse":   o.ClockCoarse,
		"clock-guards":   o.ClockGuards,
		"clock-shared":   o.ClockShared,
		"clock-wide":     o.ClockWide,
		"clock-counters": o.ClockCounters,
		"no-hle-hooks":   o.NoHLEHooks,
		"ship-hooks":     o.ShipHooks, "rdnmi-read-sites": o.RdnmiReadSites,
		"experimental-native-hotpaths":        o.ExperimentalNativeHotPaths,
		"experimental-native-regions":         o.ExperimentalNativeRegions,
		"experimental-native-short-runs":      o.ExperimentalNativeShortRuns,
		"experimental-native-spans":           o.ExperimentalNativeSpans,
		"experimental-whole-runs":             o.ExperimentalWholeRuns,
		"experimental-whole-run-locals":       o.ExperimentalWholeRunLocals,
		"experimental-dsp1-projection-ir":     o.ExperimentalDSP1ProjectionIR,
		"experimental-packed-tickets":         o.ExperimentalPackedTickets,
		"experimental-packed-pairs":           o.ExperimentalPackedPairs,
		"experimental-packed-layout":          o.ExperimentalPackedLayout,
		"experimental-packed-placement":       o.ExperimentalPackedPlacement != "",
		"experimental-packed-line-bytes":      o.ExperimentalPackedLineBytes,
		"experimental-packed-fast-count":      o.ExperimentalPackedFastCount,
		"experimental-packed-secondary-calls": o.ExperimentalSecondaryCalls,
		"experimental-packed-secondary-split": o.ExperimentalSecondarySplit,
		"experimental-shared-continuations":   o.ExperimentalSharedContinuations,
		"experimental-decision-graphs":        o.ExperimentalDecisionGraphs,
		"experimental-native-select":          o.ExperimentalNativeSelect,
		"experimental-wram-regions":           o.ExperimentalWRAMRegions,
		"experimental-compact-alu":            o.ExperimentalCompactALU,
		"experimental-compact-nz":             o.ExperimentalCompactNZ,
		"experimental-inline-packed-dispatch": o.ExperimentalPackedDispatch,
		"experimental-exact-direct-call-mx":   o.ExperimentalExactDirectCallMX,
		"experimental-sparse-dispatch":        o.ExperimentalSparseDispatch,
		"experimental-direct-width-demand":    o.ExperimentalDirectWidthDemand,
		"experimental-pushed-tables":          o.ExperimentalPushedTables,
		"experimental-callback-records":       o.ExperimentalCallbackRecords,
		"experimental-command-streams":        o.ExperimentalCommandStreams,
		"experimental-stored-targets":         o.ExperimentalStoredTargets,
		"experimental-internal-tails":         o.ExperimentalInternalTails,
		"experimental-threaded-targets":       o.ExperimentalThreadedTargets,
		"experimental-threaded-continuations": o.ExperimentalThreadedLinks,
		"experimental-parked-waits":           o.ExperimentalParkedWaits,
	}
	for k, v := range values {
		if v == false || v == 0 || v == "" {
			delete(values, k)
		}
	}
	if len(o.IndirectSourceRanges) != 0 {
		values["indirect-source-range"] = o.IndirectSourceRanges
	}
	return values
}

package codegen

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// CompactCatalog is shared by the emit workers in one regeneration pass.
// Names depend on their definitions, independently of worker ordering.
type CompactCatalog struct {
	ClockCounters bool // Reserve clocked countdown, shift and VRAM loops.
	ClockWindows  bool // Compile resumable loops on clock-aware runtimes.
	ClockHints    bool // Enable the optional literal checkpoint macro during final emission.
	// LinkedTags prices the blocks that a linked run enters by itself. It gets
	// their PCs and the text written so far, and returns the high byte of each
	// checkpoint token. Nil leaves plain PCs in the stream.
	LinkedTags          func(source string, linked []uint32) map[uint32]uint8
	LinkedGuards        map[uint32]ir.ClockGuard // populated alongside the linked cost tokens
	IndexedReturns      map[uint32][]*ir.ThreadedReturn
	AutoScriptCalls     bool            // Preserve the automatic public-hook return ABI during every pass.
	ScriptPublicEntries map[uint32]bool // selected opaque roots with a possible entered guest arm
	ScriptCallSites     map[uint32]bool // exact 24-bit sites, either explicit or selected after pruning
	ThreadedCalls       bool
	emissionCounts      map[string]int
	packedExecutor      *PackedExecutor
	LookupPlans         map[ir.HandlerKey]*regions.LookupPlan
	RegionState         map[ir.HandlerKey][]*regions.StatePlan
	Effectiveness       *Effectiveness
	InterruptRoots      map[uint32]ir.InterruptRoot
	InterruptPrograms   map[uint32]bool // static interrupt reachability, only for register programming
	InterruptChildren   map[uint32]bool // immutable, installed after variant pruning
	interruptTargets    map[uint32]bool // discovery only
	chainCounts         map[Variant]int
	ChainOwners         map[Variant]Variant // immutable after the discovery pass
	chainParents        map[Variant]Variant
	chainShared         map[Variant]bool
	SemanticLibrary     map[string]bool
	recountPatterns     bool // collect a fresh census with a read-only trial selection
	patterns            map[string]*semanticPattern
	LeafEffects         map[Variant]*ir.LeafSummary
	Semantic            SemanticOptions
	semanticSites       map[string]map[uint32]struct{}
	// NativeShortRuns uses native emission for single-instruction runs.
	NativeShortRuns bool
	// NativeSpans caps shared arithmetic and WRAM spans in packed runs.
	NativeSpans int
	// PackedTickets combine constant block PCs and resident record offsets into one argument.
	PackedTickets bool
	// PackedNarrow shorten proven packed branches, handler IDs and shared address operands.
	PackedNarrow bool
	// PackedFamilies enables the compiler to parameterize related packed memory operations.
	PackedFamilies bool
	// PackedLiterals enables the compiler to form small literals and fixed record pointers from shared high parts.
	PackedLiterals bool
	// PackedFlow enables the compiler to chain closed local branches and loops within one packed stream.
	PackedFlow bool
	// WholeRuns caps direct, parameterized replacements for complete runs.
	WholeRuns      int
	WholeRunLocals bool // carry proven scalar state across instructions in a whole run
	wholeLoops     map[uint32]bool
	Placement      *PackedPlacement
	// PackedRunPairs shares handlers for two adjacent packed instructions.
	PackedRunPairs bool
	// InlinePackedDispatch emits the threaded dispatch at each handler exit.
	InlinePackedDispatch bool
	// LayoutPackedHandlers groups adjacent operations without renumbering IDs.
	LayoutPackedHandlers bool
	// LayoutPackedRecords orders shared operand streams by guest PC.
	LayoutPackedRecords bool
	PackedLineBytes     int
	// PackedFastCount bounds the direct handlers in the separately placeable
	// executor. Zero leaves the original single executor intact.
	PackedFastCount int
	// DirectRoutes uses a dispatch row as the route for unnamed calls.
	DirectRoutes bool
	// SparseDispatch keeps only populated width slots in the public registry.
	SparseDispatch bool
	// DecisionGraphs bounds the number of statically selected native branch regions.
	DecisionGraphs int
	WRAMRegions    string // empty, stores, loops, or continuations
	// SharedContinuations limits native helpers with multiple local exits.
	SharedContinuations int
	// NativeSelect specializes guarded comparisons in shared regions.
	NativeSelect bool
	// PackedSecondaryCalls gives each secondary instruction its own
	// function so it only saves the registers needed by that instruction.
	PackedSecondaryCalls bool
	// Optional boundary within the secondary pointer table. The port
	// chooses placement attributes for each piece.
	PackedSecondarySplit int
	// SharePackedALU shares arithmetic after computing stable packed record keys.
	SharePackedALU bool
	// ShareNativeALU also calls the arithmetic helpers from native code.
	ShareNativeALU bool
	// ShareNZ outlines live flag updates after computing stable helper and record keys.
	ShareNZ        bool
	mu             sync.Mutex
	helpers        map[string]compactDefinition
	checkedCalls   map[string]*ir.LeafSummary
	routes         map[string]compactRoute
	callSites      map[string]compactCallSite
	dispatches     map[string]compactDispatch
	runs           map[string]compactRun
	hotBlocks      map[uint32]struct{}
	macroSites     map[string]map[uint32]struct{}
	compactCosts   map[string]templateCost
	macroSelection map[string]bool
	NativeRegions  int
	regionLength   map[string]int
}

type compactDefinition struct {
	requires    []string
	attribute   string
	declaration string
	body        string
}

type compactOperand struct {
	ctype, token, value string
}

func NewCompactCatalog() *CompactCatalog {
	return &CompactCatalog{
		helpers:    make(map[string]compactDefinition),
		routes:     make(map[string]compactRoute),
		callSites:  make(map[string]compactCallSite),
		dispatches: make(map[string]compactDispatch),
		runs:       make(map[string]compactRun),
		macroSites: make(map[string]map[uint32]struct{}),
	}
}

// NewProfiledCompactCatalog enables record-based emission for unlisted
// blocks. The profile is immutable for the duration of parallel emission.
func NewProfiledCompactCatalog(hotBlocks map[uint32]struct{}) *CompactCatalog {
	catalog := NewCompactCatalog()
	catalog.hotBlocks = hotBlocks
	return catalog
}

func (catalog *CompactCatalog) PackBlock(pc uint32) bool {
	_, hot := catalog.hotBlocks[pc&0xffffff]
	// A non-nil, empty exception set explicitly packs all eligible blocks.
	return catalog.hotBlocks != nil && !hot
}

func compactSymbol(prefix, body string) string {
	sum := sha256.Sum256([]byte(body))
	return fmt.Sprintf("sr_compact_%s_%x", prefix, sum[:12])
}

func (catalog *CompactCatalog) helper(prefix, result, params, body string, requires ...string) string {
	name := compactSymbol(prefix, result+"("+params+")\n"+body)
	return catalog.defineHelper(name, result, params, body, "", requires...)
}

func (catalog *CompactCatalog) defineHelper(name, result, params, body, attribute string, requires ...string) string {
	declaration := fmt.Sprintf("%s %s(%s)", result, name, params)
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	catalog.helpers[name] = compactDefinition{declaration: declaration, body: body, attribute: attribute, requires: requires}
	return name
}

// CompactInstruction shares an entire straight-line instruction, including
// addressing, flag updates and bus operations. It renders the same lowered
// operations as inline code. Only integer operands are bound at the caller.
func (context *Context) CompactInstruction(ops []ir.Op) (string, bool) {
	if context.Compact == nil {
		return "", false
	}
	body, operands, ok := compactInstructionTemplate(ops, false, nil)
	if !ok {
		return "", false
	}
	params, args := []string{"CpuState *cpu"}, []string{"cpu"}
	for i, operand := range operands {
		params = append(params, fmt.Sprintf("%s _operand%d", operand.ctype, i))
		args = append(args, context.Compact.literalArgument(operand.value))
	}
	signature := strings.Join(params, ", ")
	name := compactSymbol("op", "void("+signature+")\n"+body)
	if context.Compact.ShareNZ {
		if shared, _, ok := compactInstructionTemplate(ops, false, context.Compact); ok {
			body = shared
		}
	}
	attribute := ""
	if context.Compact.Semantic.Gathers && len(ops) == 1 {
		switch ops[0].(type) {
		case ir.RepFlags, ir.SepFlags:
			attribute = "SNESRECOMP_STATUS_ATTRIBUTES"
		}
	}
	helper := context.Compact.defineHelper(name, "void", signature, body, attribute)
	return fmt.Sprintf("%s(%s);", helper, strings.Join(args, ", ")), true
}

func compactInstructionTemplate(ops []ir.Op, packed bool, options *CompactCatalog) (string, []compactOperand, bool) {
	return instructionTemplate(ops, packed, options, -1, 0)
}

func instructionTemplate(ops []ir.Op, packed bool, options *CompactCatalog, addressSlot int, form uint8) (string, []compactOperand, bool) {
	shareNZ := options != nil && options.ShareNZ
	var lines []string
	var operands []compactOperand
	for i := 0; i < len(ops); i++ {
		if shareNZ {
			if call, n := compactNZ(ops[i:]); n != 0 {
				lines = append(lines, call)
				i += n - 1
				continue
			}
		}
		template, args, ok := compactOperation(ops[i], packed)
		if !ok {
			return "", nil, false
		}
		var emitted []string
		var err error
		if i == addressSlot {
			var control compactOperand
			emitted, control = addressOperation(template, form)
			args = append(args, control)
		} else if alu, ok := template.(ir.Alu); packed && ok && options != nil && options.SharePackedALU && sharePackedALU(alu) {
			emitted = packedALUCall(alu)
		} else if projection, ok := template.(ir.DSP1Projection); shareNZ && ok {
			emitted, err = emitGuardedProjection(projection)
		} else {
			emitted, err = EmitOperation(&Context{}, template)
		}
		if err != nil {
			return "", nil, false // the ordinary emitter reports the error
		}
		body := strings.Join(emitted, "\n")
		for _, arg := range args {
			if !strings.Contains(body, arg.token) {
				return "", nil, false
			}
			body = strings.ReplaceAll(body, arg.token, fmt.Sprintf("_operand%d", len(operands)))
			operands = append(operands, arg)
		}
		lines = append(lines, body)
	}
	body := strings.Join(lines, "\n")
	// Keep small operations inline unless a packed run can amortize dispatch.
	if !packed && !shareNZ && strings.Count(body, "\n") < 2 && len(body) < 230 {
		return "", nil, false
	}
	values := make(map[string]string)
	body = compactValue.ReplaceAllStringFunc(body, func(token string) string {
		if v := values[token]; v != "" {
			return v
		}
		v := fmt.Sprintf("_value%d", len(values))
		values[token] = v
		return v
	})
	return body, operands, true
}

var compactValue = regexp.MustCompile(`\b_(?:tc[0-9]+_[0-9]+|[vt][0-9]+)\b`)

// Address markers are rendered by the existing opcode emitter, then
// substituted within that opcode's output. They are distinct from the
// emitter's own constants for masks and widths.
func compactSegment(seg ir.SegRef, packed bool) (ir.SegRef, []compactOperand) {
	const offset = 0x4a95
	const bank = 0xcb
	if seg.Kind == ir.WorkRAM {
		template := seg
		template.Offset = 0x16aa5
		return template, []compactOperand{{"uint32", "0x16aa5u", wramBase(seg)}}
	}
	// Leave indirect modes with multiple pointer reads at their original
	// emission sites until the IR explicitly sequences those reads.
	switch seg.Kind {
	case ir.Direct, ir.AbsoluteBank, ir.Long, ir.Stack:
	case ir.DPIndirect, ir.DPIndirectX:
		if !packed || (seg.Kind == ir.DPIndirect && seg.Index != nil) {
			return seg, nil
		}
	default:
		return seg, nil
	}
	template := seg
	template.Offset = offset
	if seg.Kind != ir.Long {
		return template, []compactOperand{{"uint16", "0x4a95", fmt.Sprintf("0x%04xu", uint16(seg.Offset))}}
	}
	var sourceBank byte
	if seg.Bank != nil {
		sourceBank = *seg.Bank
	}
	marker := byte(bank)
	template.Bank = &marker
	if seg.Index != nil {
		return template, []compactOperand{{"uint32", "0xcb4a95", fmt.Sprintf("0x%06xu", uint32(sourceBank)<<16|seg.Offset&0xffff)}}
	}
	return template, []compactOperand{
		{"uint8", "0xcb", fmt.Sprintf("0x%02xu", sourceBank)},
		{"uint16", "0x4a95", fmt.Sprintf("0x%04xu", uint16(seg.Offset))},
	}
}

func compactOperation(operation ir.Op, packed bool) (ir.Op, []compactOperand, bool) {
	switch op := operation.(type) {
	case ir.ConstI:
		template := op
		template.Value = 0xb9ee
		return template, []compactOperand{{ctype(op.Width), "0xb9ee", fmt.Sprintf("0x%xu", op.Value)}}, true
	case ir.Read:
		seg, args := compactSegment(op.Seg, packed)
		op.Seg = seg
		if op.SitePC != 0 {
			if packed || args == nil {
				return nil, nil, false
			}
			args = append(args, compactOperand{"uint32", "0xfedcbau", fmt.Sprintf("0x%06xu", op.SitePC)})
			op.SitePC = 0xfedcba
		}
		return op, args, args != nil
	case ir.Write:
		seg, args := compactSegment(op.Seg, packed)
		op.Seg = seg
		return op, args, args != nil
	case ir.IncMem:
		seg, args := compactSegment(op.Seg, packed)
		op.Seg = seg
		return op, args, args != nil
	case ir.BitSetMem:
		seg, args := compactSegment(op.Seg, packed)
		op.Seg = seg
		return op, args, args != nil
	case ir.BitClearMem:
		seg, args := compactSegment(op.Seg, packed)
		op.Seg = seg
		return op, args, args != nil
	case ir.PushEffectiveAddress:
		seg, args := compactSegment(op.Seg, packed)
		op.Seg = seg
		return op, args, args != nil
	case ir.RepFlags:
		return ir.RepFlags{Mask: 0xc9}, []compactOperand{{"uint8", "0xc9", fmt.Sprintf("0x%02xu", op.Mask)}}, true
	case ir.SepFlags:
		mask := byte(0xc9) | op.Mask&0x10
		return ir.SepFlags{Mask: mask}, []compactOperand{{"uint8", fmt.Sprintf("0x%02x", mask), fmt.Sprintf("0x%02xu", op.Mask)}}, true
	case ir.BlockMove:
		template := op
		template.SourceBank, template.DestinationBank = 0xc9, 0xd3
		return template, []compactOperand{
			{"uint8", "0xc9", fmt.Sprintf("0x%02xu", op.SourceBank)},
			{"uint8", "0xd3", fmt.Sprintf("0x%02xu", op.DestinationBank)},
		}, true
	case ir.Alu:
		// Share the large decimal paths while leaving binary ADC/SBC inline.
		return op, nil, packed || (op.Kind != ir.Add && op.Kind != ir.Sub)
	case ir.DSP1Projection, ir.DSP1ProjectionRead, ir.ReadReg, ir.WriteReg, ir.BitTest, ir.SetFlag, ir.SetNZ, ir.Shift, ir.ShiftRun, ir.IncReg,
		ir.Transfer, ir.Push, ir.Pull, ir.PushReg, ir.PullReg, ir.ExchangeCarryEmulation,
		ir.ExchangeAccumulatorBytes, ir.Nop:
		return op, nil, true
	default:
		// The function emitter owns branches, calls, interrupts and returns.
		return nil, nil, false
	}
}

func (context *Context) outlineDecimal(op ir.Alu, lines []string) []string {
	if context.Compact == nil || op.Out == nil || (op.Kind != ir.Add && op.Kind != ir.Sub) {
		return lines
	}
	if context.Compact.ShareNativeALU && sharePackedALU(op) {
		return packedALUCall(op)
	}
	first, last := -1, -1
	for i, line := range lines {
		switch line {
		case "if (cpu->_flag_D) {":
			first = i + 1
		case "} else {":
			last = i
		}
	}
	if first < 0 || last <= first {
		return lines
	}
	lhs, rhs, result := valueName(op.LHS), valueName(op.RHS), valueName(*op.Out)
	decimal := strings.Join(lines[first:last], "\n")
	decimal = compactValue.ReplaceAllStringFunc(decimal, func(token string) string {
		switch token {
		case lhs:
			return "lhs"
		case rhs:
			return "rhs"
		case result:
			return "result"
		default:
			return token
		}
	})
	typ := ctype(op.Width)
	body := typ + " result;\n" + decimal + "\nreturn result;"
	helper := context.Compact.helper("decimal", typ, "CpuState *cpu, uint16 lhs, uint16 rhs", body)
	replacement := fmt.Sprintf("  %s = %s(cpu, %s, %s);", result, helper, lhs, rhs)
	output := append([]string(nil), lines[:first]...)
	output = append(output, replacement)
	return append(output, lines[last:]...)
}

const CompactHeader = "compact_v2.h"
const CompactSource = "compact_v2.c"

// Sources returns the standalone support unit and its declarations.
func (catalog *CompactCatalog) Sources(used map[string]bool) (header, source string) {
	return catalog.SourcesWithRegistry(used, nil)
}

// SourcesWithRegistry can borrow exact slot vectors from the emitted registry.
func (catalog *CompactCatalog) SourcesWithRegistry(used map[string]bool, registry []DispatchRow) (header, source string) {
	return catalog.SourcesWithRunSites(used, registry, nil)
}

// SourcesWithRunSites may lower complete direct calls in the final units.
// The support set must describe these units before any run is promoted.
func (catalog *CompactCatalog) SourcesWithRunSites(used map[string]bool, registry []DispatchRow, files map[string]string) (header, source string) {
	var h, c strings.Builder
	h.WriteString("#ifndef SR_GENERATED_COMPACT_V2_H\n#define SR_GENERATED_COMPACT_V2_H\n#include \"snesrecomp/game/cpu.h\"\n#include \"snesrecomp/game/trace.h\"\n")
	c.WriteString("/* Auto-generated compact opcode and dispatch helpers. */\n#include <stddef.h>\n#include \"snesrecomp/game/trace.h\"\n#include \"snesrecomp/game/generated_support.h\"\n#include \"compact_v2.h\"\n")
	if catalog.Semantic.Loops || catalog.Semantic.RegionState {
		c.WriteString("#include <string.h>\n")
	}
	if catalog.Semantic.Proofs {
		var frame, copyLoop bool
		for _, d := range catalog.helpers {
			frame = frame || strings.Contains(d.body, "sr_checked_leaf_frame(")
			copyLoop = copyLoop || strings.Contains(d.body, "sr_checked_terminated_copy(")
			if frame && copyLoop {
				break
			}
		}
		if catalog.Semantic.SharedCalls && len(catalog.checkedCalls) > 0 {
			c.WriteString(sharedFrameSupport)
		} else if frame {
			c.WriteString(checkedFrameSupport)
		}
		if copyLoop {
			c.WriteString(leafFastPath + checkedCopySupport + "#endif\n")
		}
	}
	if catalog.Semantic.InterruptDispatch {
		catalog.writeInterruptVectors(&h, &c, registry)
	}
	catalog.writeSemanticCounts(&h)
	if catalog.PackedLiterals {
		h.WriteString(literalHelpers)
	}
	if catalog.WRAMRegions != "" {
		fmt.Fprintf(&h, "#define SNESRECOMP_COMPACT_WRAM_REGIONS_%s 1\n", strings.ToUpper(catalog.WRAMRegions))
	}
	if catalog.SharedContinuations > 0 {
		fmt.Fprintf(&h, "#define SNESRECOMP_COMPACT_SHARED_CONTINUATIONS %d\n", catalog.SharedContinuations)
	}
	if catalog.DecisionGraphs > 0 {
		fmt.Fprintf(&h, "#define SNESRECOMP_COMPACT_DECISION_GRAPHS %d\n", catalog.DecisionGraphs)
	}
	if catalog.NativeSelect {
		h.WriteString("#define SNESRECOMP_COMPACT_NATIVE_SELECT 1\n")
	}
	if catalog.ShareNativeALU {
		writePackedALU(&h, &c, catalog.PackedFastCount > 0)
	}
	if catalog.ShareNZ {
		writeCompactNZ(&c)
	}
	// The final caller scan sees only public roots. Keep their transitive
	// support even when every use is inside another compact helper.
	if used != nil {
		reachable := maps.Clone(used)
		var visit func(string)
		visit = func(name string) {
			for _, next := range catalog.helpers[name].requires {
				if !reachable[next] {
					reachable[next] = true
					visit(next)
				}
			}
		}
		for name, live := range used {
			if live {
				visit(name)
			}
		}
		used = reachable
	}
	names := make([]string, 0, len(catalog.helpers))
	for name := range catalog.helpers {
		if used == nil || used[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if catalog.Effectiveness != nil {
		catalog.Effectiveness.emitted = used
	}
	var shared map[string]bool
	if catalog.Semantic.SharedCalls {
		shared = catalog.writeSharedCalls(&h, &c, names)
	}
	for _, name := range names {
		if shared[name] {
			continue
		}
		definition := catalog.helpers[name]
		fmt.Fprintf(&h, "%s;\n", definition.declaration)
		// Reused instruction bodies can justify speed-oriented compilation even
		// when the surrounding callers are compiled for minimum size.
		speedBody := strings.HasPrefix(definition.declaration, "void sr_compact_op_") ||
			strings.HasPrefix(definition.declaration, "void sr_compact_macro_")
		if speedBody {
			c.WriteString("\n#if defined(SNESRECOMP_COMPACT_OPERATIONS_O2) && SNESRECOMP_COMPACT_OPERATIONS_O2 && defined(__GNUC__) && !defined(__clang__)\n#pragma GCC push_options\n#pragma GCC optimize (\"O2\")\n#endif\n")
		}
		if attr := definition.attribute; attr != "" {
			fmt.Fprintf(&c, "\n#ifdef %s\n%s\n#endif\n", attr, attr)
		}
		fmt.Fprintf(&c, "\nNOINLINE %s {\n%s\n}\n", definition.declaration, definition.body)
		if speedBody {
			c.WriteString("#if defined(SNESRECOMP_COMPACT_OPERATIONS_O2) && SNESRECOMP_COMPACT_OPERATIONS_O2 && defined(__GNUC__) && !defined(__clang__)\n#pragma GCC pop_options\n#endif\n")
		}
	}
	catalog.markCompactDispatchRoutes(used)
	catalog.markCompactCallSiteRoutes(used)
	catalog.writeCompactRoutes(&h, &c, used, registry)
	catalog.writeCompactCallSites(&h, &c, used)
	if catalog.Semantic.InterruptCalls {
		catalog.writeInterruptCalls(&h, &c, used)
	}
	catalog.writeCompactDispatches(&h, &c, used)

	catalog.writeRunSites(&h, &c, used, files)
	h.WriteString("#endif\n")
	return h.String(), c.String()
}

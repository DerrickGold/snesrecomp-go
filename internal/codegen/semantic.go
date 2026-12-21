package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// SemanticOptions is immutable once the parallel bank workers start.
type SemanticOptions struct {
	Rounds, SemanticCompact                                                 bool
	RegionCountdown, RegionStack, RegionMultiExit, SearchLogic, PredicateIR bool
	RegionProfit, ShareRegionBodies, ShareCallExits                         bool
	IPLStreams                                                              bool
	WordStreams                                                             bool
	AlgorithmFill, AlgorithmDispatch                                        bool
	AlgorithmIR, AlgorithmLoops                                             bool
	RegionTraversal, RegionLookups, RegionMemory                            bool
	GraphState, RegionState, RegionAddresses, RegionExits                   bool
	SharedProofs                                                            bool
	InterruptDMA, InterruptRegisters                                        bool
	InterruptFrames, InterruptDispatch, InterruptPhases, InterruptCalls     bool
	BeamPolls, PPUWrites                                                    bool
	Gathers                                                                 bool
	Callbacks                                                               bool
	Nested, Loops, Chains, Entries, Proofs, SharedCalls                     bool
	Live, Boundaries, Profit                                                bool
	Fusion, Summaries, Calls, Library, Forward                              bool
	Scalars, Graphs, Partial                                                bool
}

// NeedsInterruptFlow enables a single discovery pass for any combination.
// The phase and direct-call passes use the same reachability information.
func (o SemanticOptions) NeedsInterruptFlow() bool {
	return o.InterruptPhases || o.InterruptCalls || o.ProgramsRegisters()
}

func (o SemanticOptions) ProgramsRegisters() bool {
	return o.InterruptDMA || o.InterruptRegisters
}

func ParseSemanticOptions(value string) (SemanticOptions, error) {
	var o SemanticOptions
	passes, err := optimization.SemanticPasses(value)
	if err != nil {
		return o, err
	}
	for _, pass := range passes {
		switch pass {
		case "semantic-rounds":
			o.Rounds = true
		case "semantic-compact":
			o.SemanticCompact = true
		case "ipl-streams":
			o.IPLStreams = true
		case "word-streams":
			o.WordStreams = true
		case "algorithm-fill":
			o.AlgorithmFill = true
		case "algorithm-dispatch":
			o.AlgorithmDispatch = true
		case "algorithm-loops":
			o.AlgorithmLoops = true
		case "algorithm-ir":
			o.AlgorithmIR = true
		case "share-region-bodies":
			o.ShareRegionBodies = true
		case "share-call-exits":
			o.ShareCallExits = true
		case "region-profit":
			o.RegionProfit = true
		case "graph-state":
			o.GraphState = true
		case "region-countdown":
			o.RegionCountdown = true
		case "region-stack":
			o.RegionStack = true
		case "region-multi-exit":
			o.RegionMultiExit = true
		case "search-logic":
			o.SearchLogic = true
		case "predicate-ir":
			o.PredicateIR = true
		case "region-memory":
			o.RegionMemory = true
		case "region-lookups":
			o.RegionLookups = true
		case "region-traversal":
			o.RegionTraversal = true
		case "region-exits":
			o.RegionExits = true
		case "region-addresses":
			o.RegionAddresses = true
		case "region-state":
			o.RegionState = true
		case "shared-proofs":
			o.SharedProofs = true
		case "interrupt-dma":
			o.InterruptDMA = true
		case "interrupt-registers":
			o.InterruptRegisters = true
		case "interrupt-routes": // Alias expanded by SemanticPasses.
			continue
		case "interrupt-dispatch":
			o.InterruptDispatch = true
		case "interrupt-phases":
			o.InterruptPhases = true
		case "interrupt-calls":
			o.InterruptCalls = true
		case "interrupt-frames":
			o.InterruptFrames = true
		case "beam-polls":
			o.BeamPolls = true
		case "ppu-writes":
			o.PPUWrites = true
		case "gathers":
			o.Gathers = true
		case "entries":
			o.Entries = true
		case "callbacks":
			o.Callbacks = true
		case "shared-calls":
			o.SharedCalls = true
		case "proofs":
			o.Proofs = true
		case "nested":
			o.Nested = true
		case "loops":
			o.Loops = true
		case "chains":
			o.Chains = true
		case "profit":
			o.Profit = true
		case "boundaries":
			o.Boundaries = true
		case "live":
			o.Live = true
		case "partial":
			o.Partial = true
		case "graphs":
			o.Graphs = true
		case "scalars":
			o.Scalars = true
		case "summaries":
			o.Summaries = true
		case "calls":
			o.Calls = true
		case "library":
			o.Library = true
		case "forward":
			o.Forward = true
		case "fusion":
			o.Fusion = true
		default:
			return o, fmt.Errorf("missing semantic lowering for %q", pass)
		}
	}
	return o, nil
}

// Count distinct transformed guest sites, independent of worker order and
// duplicated width variants. This is static coverage, not execution frequency.
func (c *CompactCatalog) NoteSemantic(kind string, pc uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.semanticSites == nil {
		c.semanticSites = map[string]map[uint32]struct{}{}
	}
	if c.semanticSites[kind] == nil {
		c.semanticSites[kind] = map[uint32]struct{}{}
	}
	c.semanticSites[kind][pc] = struct{}{}
}

func (c *CompactCatalog) writeSemanticCounts(h *strings.Builder) {
	if c.Semantic.Entries {
		// Packed bytes are selected at generation time. Never silently use
		// an entry-elided stream with a runtime that counts every block.
		h.WriteString(`#define SNESRECOMP_SEMANTIC_ENTRIES 1
#if !SNESRECOMP_COMPACT_SHIPPING || SNESRECOMP_TRACE || SNESRECOMP_TRACE_RECORDER || SNESRECOMP_WATCHDOG || SNESRECOMP_COUNT_WATCHDOG_HEADERS || SNESRECOMP_BLOCK_TRACE_MODE != SNESRECOMP_BLOCK_TRACE_LATEST
#error Regenerate without semantic entries for tracing, watchdogs or block history
#endif
`)
	}
	if len(c.SemanticLibrary) > 0 {
		fmt.Fprintf(h, "#define SNESRECOMP_SEMANTIC_LIBRARY %d\n", len(c.SemanticLibrary))
	}
	var keys []string
	for kind := range c.semanticSites {
		keys = append(keys, kind)
	}
	sort.Strings(keys)
	for _, kind := range keys {
		fmt.Fprintf(h, "#define SNESRECOMP_SEMANTIC_%s %d\n", kind, len(c.semanticSites[kind]))
	}
}

func (c *Context) leafAt(op ir.Call, address uint32) *ir.LeafSummary {
	if c.Compact.LeafEffects == nil || !c.Compact.DirectRoutes || op.Indirect || op.Target == nil || *op.Target != address ||
		op.EntryM > 1 || op.EntryX > 1 {
		return nil
	}
	pair := [2]uint8{op.EntryM, op.EntryX}
	target, ok := c.variantDispatchTarget(address, c.variantsAt(address), pair)
	if !ok || target != pair {
		return nil
	}
	s := c.Compact.LeafEffects[Variant{Address: address, M: pair[0], X: pair[1]}]
	if s == nil || s.Long != op.Long || pair[0] != s.M || pair[1] != s.X {
		return nil
	}
	return s
}

// Preserve the real stack image even when nothing in the callee can
// observe S or PB. In particular a WRAM load may alias the pushed bytes.
// The caller sees precisely the normal balanced return. All guards run
// before the first write, including the guards on later guest operations.
func (c *CompactCatalog) leafHelper(s *ir.LeafSummary) string {
	if s.Graph == nil && len(s.Body) > 8 || len(s.Memory.Guards) > 3 {
		return ""
	}
	if c.Semantic.SharedCalls {
		s = s.RefineCall()
	} else if c.Semantic.Proofs && s.Graph != nil {
		s = s.ForwardProofReads()
	}
	body := c.renderLeaf(s, nil)
	if body == "" {
		return ""
	}
	name := c.helper("macro", "int", leafParams, body)
	if c.Semantic.SharedCalls {
		c.mu.Lock()
		if c.checkedCalls == nil {
			c.checkedCalls = make(map[string]*ir.LeafSummary)
		}
		c.checkedCalls[name] = s
		c.mu.Unlock()
	}
	return name
}

const leafParams = "CpuState *cpu, uint16 entry_s, const void *raw"

func (c *CompactCatalog) renderLeaf(s *ir.LeafSummary, args *ir.CallOperands) string {
	bytes := 2
	if s.Long {
		bytes++
	}
	var b strings.Builder
	b.WriteString("\n    const SrRowCallSite *site = raw;\n")
	if s.Graph != nil {
		// Only the final block is observable in this trace mode.
		b.WriteString("#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n")
	}
	b.WriteString(leafFastPath)
	pushed := false
	if c.Semantic.SharedCalls {
		pushed = sharedCallEntry(&b, s, args, bytes)
	} else {
		c.writeLeafEntry(&b, s, bytes)
	}
	b.WriteString("        (void)real;\n")
	deferred := 0
	if c.Semantic.Boundaries {
		deferred = s.Graph.DeferredStack()
	}
	if g := s.Graph; g != nil && (g.CopyGuard || g.Status || g.RegisterStack) && (!c.Semantic.Proofs || !c.Semantic.Boundaries) {
		return ""
	}
	if s.Graph != nil && s.Graph.CopyGuard {
		if s.Graph.Partial {
			return ""
		}
		// The preflight must see guest pushes, including those of nested
		// JSLs, so save their complete byte range before the first write.
		fmt.Fprintf(&b, "        uint8 saved[%d]; memcpy(saved, low-%d, sizeof saved);\n", bytes+s.Graph.ExtraBytes, s.Graph.ExtraBytes)
	}
	if s.Graph != nil && s.Graph.Partial && deferred == 0 {
		for i := 0; i < bytes; i++ {
			fmt.Fprintf(&b, "        const uint8 old%d = low[%d];\n", i, i)
		}
	}
	if deferred == 0 && !pushed {
		writeReturnImage(&b, s.Long, false)
	}
	if s.Graph != nil {
		if !c.emitLeafGraph(&b, s, bytes, deferred, args) {
			return ""
		}
	} else {
		b.WriteString(`        cpu->host_return_valid = 1;
        cpu_trace_block(cpu, site->route->pc24);
`)
		if c.Semantic.Boundaries {
			b.WriteString(beginCallState(s.Inputs, s, args))
		}
		if !c.emitLeafBody(&b, s, s.Body, nil, args) {
			return ""
		}
		if c.Semantic.Boundaries {
			b.WriteString(CommitState(s.Outputs))
			b.WriteString("      }\n")
		}
		b.WriteString("        return -1;\n")
	}
	b.WriteString("    }\n#endif\n")
	if s.Graph != nil {
		b.WriteString("#endif\n")
	}
	b.WriteString("    return sr_call_row(cpu, entry_s, NULL, site);")
	return b.String()
}

func (c *CompactCatalog) writeLeafEntry(b *strings.Builder, s *ir.LeafSummary, bytes int) {
	if c.Semantic.Proofs {
		b.WriteString("    CpuState *real = cpu;\n")
		if g := s.Graph; g != nil && (g.CopyGuard || g.Calls > 0 || g.RegisterStack) {
			b.WriteString("    const unsigned top = cpu->S;\n")
		}
		fmt.Fprintf(b, "    uint8 *low = sr_checked_leaf_frame(cpu, entry_s, %du, %du);\n    if (low", bytes, 2*s.M+s.X)
	} else {
		b.WriteString(`    extern bool g_tailcall_context_valid;
    CpuState *real = cpu;
    const unsigned top = cpu->S;
    if (!cpu->emulation && cpu->ram && !g_tailcall_context_valid &&
        (unsigned)g_recomp_stack_top < kRuntimeRecompStackCapacity &&
        top - 3u < 0x2000u - 3u`)
		fmt.Fprintf(b, " && top - %du <= entry_s && cpu->m_flag == %du && cpu->x_flag == %du", bytes, s.M, s.X)
	}
	if g := s.Graph; g != nil && (g.Calls > 0 || g.RegisterStack) {
		fmt.Fprintf(b, " && top >= %du && (unsigned)g_recomp_stack_top + %du < kRuntimeRecompStackCapacity", bytes+g.ExtraBytes, g.Depth)
	}
	if s.Memory.Binary {
		b.WriteString(" && !cpu->_flag_D")
	}
	if g := WRAMGuards(s.Memory, s.X); g != "" {
		fmt.Fprintf(b, " && !(%s)", g)
	}
	fmt.Fprintf(b, `) {
        const uint16 ret = (uint16)(site->pc_flags + %du);
`, bytes)
	if !c.Semantic.Proofs {
		fmt.Fprintf(b, "        uint8 *low = cpu->ram + top + 1u - %du;\n", bytes)
	}
}

func (c *CompactCatalog) emitLeafBody(b *strings.Builder, s *ir.LeafSummary, body [][]ir.Op, stack *int, args *ir.CallOperands) bool {
	if c.Semantic.Forward {
		body = ir.ForwardChecked(body)
	}
	for _, ins := range body {
		if op, ok := ir.CallStackOp(ins); ok && stack != nil && s.Graph.RegisterStack {
			writeRegisterStack(b, op, stack)
			continue
		}
		if s.Graph != nil && s.Graph.Status && writeLeafStatus(b, ins) {
			continue
		}
		if args != nil {
			ins = args.BindInstruction(ins)
		}
		lines, err := decisionInstruction(ins, s.M, s.X, "", true, s.Memory.FullBank)
		if err != nil {
			return false
		}
		b.WriteString("        {\n")
		for _, line := range lines {
			fmt.Fprintf(b, "            %s\n", line)
		}
		b.WriteString("        }\n")
	}
	return true
}

// GuardedForward shares the paired operation outside packed runs. Keep all
// original bus expressions in the slow path, even if they look identical.
func (c *CompactCatalog) GuardedForward(code [][]ir.Op, m, x uint8) (string, int) {
	ops, n, check := ir.GuardedForward(code)
	if n == 0 || m > 1 || x > 1 {
		return "", 0
	}
	fast, err := WRAMInstruction(ops, m, x)
	if err != nil {
		return "", 0
	}
	var out strings.Builder
	out.WriteString(`
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION)
    CpuState *real = cpu;
    if (!cpu->emulation && cpu->ram`)
	fmt.Fprintf(&out, " && cpu->m_flag == %du && cpu->x_flag == %du", m, x)
	if check.Binary {
		out.WriteString(" && !cpu->_flag_D")
	}
	if g := WRAMGuards(check, x); g != "" {
		fmt.Fprintf(&out, " && !(%s)", g)
	}
	out.WriteString(") {\n")
	for _, line := range fast {
		fmt.Fprintf(&out, "        %s\n", line)
	}
	out.WriteString("        return;\n    }\n#endif\n")
	for _, ins := range code[:n] {
		for _, raw := range ins {
			lines, err := EmitOperation(nil, raw)
			if err != nil {
				return "", 0
			}
			for _, line := range lines {
				fmt.Fprintf(&out, "    %s\n", line)
			}
		}
	}
	return c.helper("macro", "void", "CpuState *cpu", out.String()) + "(cpu);", n
}

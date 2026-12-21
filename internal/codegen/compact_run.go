package codegen

import (
	"fmt"
	"math/bits"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// PackedExecutor describes the rank order used to assign packed IDs,
// before optional placement swaps. Counts are static instruction uses.
type PackedExecutor struct {
	HandlerUses     []int `json:"handler_uses"`
	PrimaryHandlers int   `json:"primary_handlers"`
	SecondaryCalls  bool  `json:"secondary_calls"`
	AutoSplit       bool  `json:"auto_split"`
}

// PackedExecutor returns a snapshot of the last emitted executor. Whole-run
// promotion can remove every remaining run, in which case there is none.
func (catalog *CompactCatalog) PackedExecutor() *PackedExecutor {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	if catalog.packedExecutor == nil {
		return nil
	}
	result := *catalog.packedExecutor
	result.HandlerUses = slices.Clone(result.HandlerUses)
	return &result
}

type compactRunArg struct {
	width int
	value uint32
}

// CompactRunOp is one complete lowered instruction with its integer operands
// separated from its executable template.
type CompactRunOp struct {
	typed       []ir.Op
	key, body   string
	args        []compactRunArg
	addressMode int  // selector slot immediately after its offset, or zero
	relative    bool // first operand is a stream-local transfer
	enters      int  // operand slot after the PC of a block this op enters, or zero
	pair        *[2]CompactRunOp
}

func BuildCompactRunOp(ops []ir.Op) (CompactRunOp, bool) {
	return buildCompactRunOp(ops, nil)
}

func (catalog *CompactCatalog) BuildCompactRunOp(ops []ir.Op) (CompactRunOp, bool) {
	return buildCompactRunOp(ops, catalog)
}

func buildCompactRunOp(ops []ir.Op, options *CompactCatalog) (CompactRunOp, bool) {
	body, operands, ok := compactInstructionTemplate(ops, true, nil)
	if !ok || len(ops) == 0 {
		return CompactRunOp{}, false
	}
	operation := CompactRunOp{body: body}
	if options != nil && (options.Semantic.SemanticCompact || options.NativeSpans > 0 || options.WholeRuns > 0 || options.Placement != nil || options.PackedFamilies) {
		operation.typed = ops
	}
	if options != nil && (options.ShareNZ || options.SharePackedALU) {
		if shared, _, ok := compactInstructionTemplate(ops, true, options); ok {
			operation.body = shared
		}
	}
	return bindRunOperands(operation, body, operands)
}

func bindRunOperands(operation CompactRunOp, key string, operands []compactOperand) (CompactRunOp, bool) {
	for _, operand := range operands {
		value, err := strconv.ParseUint(strings.TrimSuffix(operand.value, "u"), 0, 32)
		if err != nil {
			return CompactRunOp{}, false
		}
		var width int
		switch operand.ctype {
		case "uint8":
			width = 1
		case "uint16":
			width = 2
		case "uint32":
			width = 4
		default:
			return CompactRunOp{}, false
		}
		operation.args = append(operation.args, compactRunArg{width, uint32(value)})
		key += " " + operand.ctype
	}
	operation.key = compactSymbol("run_op", key)
	return operation, true
}

type compactRun struct {
	ops []CompactRunOp
	pc  *uint32
}

// CompactRun records a sequence of lowered instructions and optionally the
// block PC whose history entry and watchdog check must run before them.
func (catalog *CompactCatalog) CompactRun(ops []CompactRunOp, pc *uint32) string {
	var key strings.Builder
	if pc != nil {
		fmt.Fprintf(&key, "pc:%06x\n", *pc)
	}
	for _, op := range ops {
		key.WriteString(op.key)
		for _, operand := range op.args {
			fmt.Fprintf(&key, ":%x", operand.value)
		}
		key.WriteByte('\n')
	}
	name := compactSymbol("sequence", key.String())
	catalog.mu.Lock()
	catalog.runs[name] = compactRun{ops, pc}
	catalog.mu.Unlock()
	if pc != nil {
		return fmt.Sprintf("sr_compact_run_block(cpu, %s, 0x%06Xu);", name, *pc&0xffffff)
	}
	return fmt.Sprintf("sr_compact_run(cpu, %s);", name)
}

func (catalog *CompactCatalog) writeCompactRuns(h, c *strings.Builder, used map[string]bool) {
	catalog.writeRunSites(h, c, used, nil)
}

func (catalog *CompactCatalog) writeRunSites(h, c *strings.Builder, used map[string]bool, files map[string]string) {
	evidence := catalog.regionCounts(used)
	var executor *PackedExecutor
	defer func() {
		catalog.mu.Lock()
		catalog.emissionCounts = evidence
		catalog.packedExecutor = executor
		catalog.mu.Unlock()
	}()

	var names []string
	operations := make(map[string]CompactRunOp)
	counts := make(map[string]int)
	operandWidths := make(map[string][]int)
	operandVaries := make(map[string][]bool)
	for name := range catalog.runs {
		if used == nil || used[name] {
			names = append(names, name)
		}
	}
	runs := catalog.linkedTokens(names, h, c)
	if catalog.PackedFamilies {
		runs, evidence["packed-families"] = catalog.groupAddressForms(names, runs, h, c)
	}
	if catalog.SharePackedALU && !catalog.ShareNativeALU {
		writePackedALU(nil, c, catalog.PackedFastCount > 0)
	}
	if catalog.PackedRunPairs {
		runs = combinePackedRunPairs(names, runs)
	} else if catalog.Semantic.SemanticCompact {
		runs, evidence["semantic-compact"] = compactSemanticPairs(names, runs)
	}
	for _, name := range names {
		run := runs[name]
		for _, op := range run.ops {
			previous, seen := operations[op.key]
			operations[op.key] = op
			counts[op.key]++
			widths, found := operandWidths[op.key]
			if !found {
				widths = make([]int, len(op.args))
				operandWidths[op.key] = widths
				operandVaries[op.key] = make([]bool, len(op.args))
			}
			for i, operand := range op.args {
				widths[i] = max(widths[i], (bits.Len32(operand.value)+7)/8)
				if seen && previous.args[i].value != operand.value {
					operandVaries[op.key][i] = true
				}
			}
		}
	}
	// A handler sees only these immutable records. Uniform operands can be
	// constants in its body, including each independent slot of a fused pair.
	for key, widths := range operandWidths {
		for i := range widths {
			if !operandVaries[key][i] {
				widths[i] = 0
			}
		}
	}
	if catalog.PackedNarrow && catalog.PackedFamilies {
		for key, op := range operations {
			if hasFixedAddress(op, operandWidths[key]) {
				c.WriteString(strings.Replace(packedAddressHelper, "sr_packed_address(", "sr_packed_fixed_address(", 1))
				break
			}
		}
	}
	if catalog.PackedFlow {
		for key, op := range operations {
			if op.relative {
				operandWidths[key][0] = 2
			}
		}
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	if catalog.PackedRunPairs {
		h.WriteString("#define SNESRECOMP_COMPACT_PACKED_PAIRS 1\n")
	}
	if catalog.InlinePackedDispatch {
		h.WriteString("#define SNESRECOMP_COMPACT_INLINE_PACKED_DISPATCH 1\n")
	}
	if catalog.NativeShortRuns {
		h.WriteString("#define SNESRECOMP_COMPACT_NATIVE_SHORT_RUNS 1\n")
	}
	keys := make([]string, 0, len(operations))
	for key := range operations {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if counts[a] != counts[b] {
			return counts[a] > counts[b]
		}
		return a < b
	})
	// Record ID 0 ends a run. ID 1 selects an optional native span. The 255 escape carries
	// a full 16-bit ID or a proven byte index relative to 255. All multibyte record fields are little-endian.
	ids := make(map[string]uint32, len(keys))
	uses := make([]int, len(keys))
	for i, key := range keys {
		ids[key] = uint32(i + 2)
		uses[i] = counts[key]
	}
	cursor := "(code)"
	if catalog.PackedLiterals {
		cursor = "sr_compact_cursor(code)"
	}
	enterTrace := "cpu_trace_block"
	if catalog.LinkedTags != nil {
		enterTrace = "cpu_trace_block_clocked" // a stream operand may carry a tag
	}
	h.WriteString(`void sr_compact_run(CpuState *cpu, const uint8 *code);
#define sr_compact_run_enter_block(cpu, pc) do { \
    ` + enterTrace + `((cpu), (pc)); \
    WatchdogCheck(); \
} while (0)
#define sr_compact_run_block(cpu, code, pc) do { \
    sr_compact_run_enter_block((cpu), (pc)); \
    sr_compact_run((cpu), ` + cursor + `); \
} while (0)
`)
	if catalog.ClockHints {
		h.WriteString(`#define sr_compact_run_block_clocked(cpu, code, token) do { \
    cpu_trace_block_clocked((cpu), (token)); \
    WatchdogCheck(); \
    sr_compact_run((cpu), ` + cursor + `); \
} while (0)
`)
	}
	// Establish all encodings before selecting whole runs. The optional
	// placement plan then trades equal-width IDs among remaining handlers.
	allNames := names
	if catalog.PackedFlow {
		n := 0
		for _, name := range names {
			if linkedRun(runs[name].ops) {
				n++
			}
		}
		fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_PACKED_FLOW %d\n", n)
	}
	if (catalog.WholeRuns > 0 || catalog.Placement != nil) && files != nil {
		names = catalog.promoteWholeRuns(h, c, files, names, runs, ids, keys)
		if len(names) == 0 {
			return
		}
	}
	escapeBytes := 2
	if catalog.PackedNarrow {
		h.WriteString("#define SNESRECOMP_COMPACT_PACKED_NARROW 1\n")
		if len(keys)+1 <= 510 {
			escapeBytes = 1
		}
	}
	var spans spanTable
	if catalog.NativeSpans > 0 {
		spans = nativeSpans(names, runs, ids, operandWidths, catalog.NativeSpans, escapeBytes, catalog.Semantic)
		fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_NATIVE_SPANS %d\n#define SNESRECOMP_COMPACT_SPAN_SITES %d\n", len(spans.bodies), len(spans.prefixes))
	}
	if catalog.PackedNarrow && catalog.PackedFlow {
		narrowBranches(names, runs, ids, operandWidths, spans, escapeBytes)
	}
	evidence["packed-runs"] = len(names)
	records := make(map[string]string, len(names))
	for i, name := range names {
		run := runs[name]
		var bytes []byte
		var starts []int
		if catalog.PackedFlow && linkedRun(run.ops) {
			evidence["packed-flow"]++
			starts = make([]int, len(run.ops)+1)
		}
		for j, operation := range run.ops {
			if starts != nil {
				starts[j] = len(bytes)
			}
			if spans.prefixes != nil {
				bytes = spans.prefix(bytes, i, j)
			}
			if catalog.PackedNarrow && narrowedRecord(operation, ids[operation.key], operandWidths[operation.key], escapeBytes) {
				evidence["packed-narrow"]++
			}
			bytes = appendRunInstruction(bytes, operation, ids[operation.key], operandWidths[operation.key], escapeBytes)
		}
		if starts != nil {
			starts[len(run.ops)] = len(bytes)
			relocateEdges(bytes, run.ops, starts, ids, operandWidths, escapeBytes)
		}
		records[name] = string(append(bytes, 0))
	}
	data, offsets := poolCompactRuns(records)
	if catalog.LayoutPackedRecords {
		h.WriteString("#define SNESRECOMP_COMPACT_RECORD_LAYOUT 1\n")
		if catalog.PackedLineBytes > 0 {
			fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_PACKED_LINE_BYTES %d\n", catalog.PackedLineBytes)
		}
		data = compactPoolByPC(records, runs, data, offsets, catalog.PackedLineBytes)
	}
	fmt.Fprintf(h, "extern const uint8 sr_compact_run_data[%d];\n", len(data))
	for _, name := range names {
		pc := uint32(0xffffff)
		if run := runs[name]; run.pc != nil {
			pc = *run.pc & 0xffffff
		}
		// Stable per-site aliases describe the range to target backends
		// that materialize records in a different storage class.
		fmt.Fprintf(h, "#define %s (sr_compact_run_data + %du) /* %d bytes, pc $%06X */\n",
			name, offsets[records[name]], len(records[name]), pc)
	}
	if catalog.PackedTickets && files != nil {
		writeRecordTickets(h, c, files, records, offsets, len(data))
	}
	fmt.Fprintf(c, "const uint8 sr_compact_run_data[%d] = {", len(data))
	for i, value := range data {
		if i%16 == 0 {
			c.WriteString("\n    ")
		}
		fmt.Fprintf(c, "0x%02x,", value)
	}
	c.WriteString("\n};\n")
	c.WriteString(`
static inline uint32 sr_compact_read_operand(const uint8 *p, unsigned bytes) {
    uint32 value = p[0];
    if (bytes >= 2) value |= (uint32)p[1] << 8;
    if (bytes >= 3) value |= (uint32)p[2] << 16;
    if (bytes == 4) value |= (uint32)p[3] << 24;
    return value;
}

`)
	spans.writeHandlers(c)
	handlerOrder := keys
	if catalog.LayoutPackedHandlers {
		h.WriteString("#define SNESRECOMP_COMPACT_HANDLER_LAYOUT 1\n")
		handlerOrder = compactHandlerOrder(keys, allNames, runs)
	}
	// The serialized stream uses the final assigned IDs. Reorder
	// bodies only after their IDs and operand widths have been fixed.
	cutoff := catalog.PackedFastCount + 2 // 0 stops, 1 is reserved
	split := catalog.PackedFastCount > 0 && len(keys) > catalog.PackedFastCount
	// Capture only once it is certain that an executor will be emitted.
	// Families and pairs have already been ranked. Only explicit placement
	// may specialize or swap those handlers based on the requested cutoff.
	executor = &PackedExecutor{
		HandlerUses: uses, PrimaryHandlers: len(keys),
		SecondaryCalls: split && catalog.PackedSecondaryCalls,
		AutoSplit:      len(keys) > 1 && catalog.PackedFastCount == 0 && catalog.Placement == nil,
	}
	if split {
		executor.PrimaryHandlers = catalog.PackedFastCount
	}
	var bus *strings.Replacer
	if split && catalog.PackedSecondaryCalls {
		bus = writeSharedPackedBus(c, keys[:catalog.PackedFastCount], operations)
	}
	writeCase := func(key string) {
		operation := operations[key]
		fmt.Fprintf(c, "        SR_COMPACT_RUN_CASE(%d) {\n", ids[key])
		widths := operandWidths[key]
		stepBody := func(step CompactRunOp) {
			if bus != nil && int(ids[key]) < cutoff {
				step.body = bus.Replace(step.body)
			}
			writeCompactRunStep(c, step, widths)
			widths = widths[len(step.args):]
		}
		if operation.pair == nil {
			stepBody(operation)
		} else {
			for _, step := range operation.pair {
				c.WriteString("            {\n")
				stepBody(step)
				c.WriteString("            }\n")
			}
		}
		c.WriteString("            SR_COMPACT_RUN_NEXT();\n        }\n")
	}
	if split {
		fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_FAST_COUNT %d\n", catalog.PackedFastCount)
		// Cold handlers execute exactly one operation and hand the operand
		// cursor back to the primary dispatcher. They can never see a live
		// label from another function. A null cursor rejects unknown IDs.
		c.WriteString(`#ifndef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#define SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
`)
		if catalog.PackedSecondaryCalls {
			h.WriteString("#define SNESRECOMP_COMPACT_SECONDARY_CALLS 1\n")
			c.WriteString(`#define SR_COMPACT_RUN_CASE(id) NOINLINE SNESRECOMP_COMPACT_COLD_ATTRIBUTES static const uint8 *sr_compact_wide_##id(CpuState *cpu, const uint8 *code)
#define SR_COMPACT_RUN_NEXT() return code
`)
		} else {
			c.WriteString(`NOINLINE SNESRECOMP_COMPACT_COLD_ATTRIBUTES
static const uint8 *sr_compact_wide(CpuState *cpu, const uint8 *code, unsigned opcode) {
#define SR_COMPACT_RUN_CASE(id) case id:
#define SR_COMPACT_RUN_NEXT() return code
    switch (opcode) {
`)
		}
		for _, key := range handlerOrder {
			if int(ids[key]) >= cutoff {
				writeCase(key)
			}
		}
		if catalog.PackedSecondaryCalls {
			catalog.writeSecondaryCalls(h, c, cutoff, len(keys)+2)
		} else {
			c.WriteString(`    default: return 0;
    }
#undef SR_COMPACT_RUN_CASE
#undef SR_COMPACT_RUN_NEXT
}

`)
		}
	}
	c.WriteString(`#ifndef SNESRECOMP_COMPACT_RUN_ATTRIBUTES
#define SNESRECOMP_COMPACT_RUN_ATTRIBUTES
#endif
#if defined(SNESRECOMP_COMPACT_INLINE_PACKED_DISPATCH) && SNESRECOMP_COMPACT_THREADED_RUN && defined(__GNUC__) && !defined(__clang__)
#define SR_INLINE_PACKED_DISPATCH 1
__attribute__((optimize("no-crossjumping")))
#else
#define SR_INLINE_PACKED_DISPATCH 0
#endif
NOINLINE SNESRECOMP_COMPACT_RUN_ATTRIBUTES
void sr_compact_run(CpuState *cpu, const uint8 *code) {
#if SNESRECOMP_COMPACT_THREADED_RUN && (defined(__GNUC__) || defined(__clang__))
#ifndef SNESRECOMP_COMPACT_DISPATCH_ATTRIBUTES
#define SNESRECOMP_COMPACT_DISPATCH_ATTRIBUTES
#endif
    static const void *const direct[256] SNESRECOMP_COMPACT_DISPATCH_ATTRIBUTES = {
`)
	if len(spans.bodies) > 0 {
		c.WriteString("        &&sr_done, &&sr_op_1,\n")
	} else {
		c.WriteString("        &&sr_done, &&sr_done,\n")
	}
	for id := 2; id < 255; id++ {
		if split && id >= cutoff && id < len(keys)+2 {
			c.WriteString("        &&sr_slow,\n")
		} else if id < len(keys)+2 {
			fmt.Fprintf(c, "        &&sr_op_%d,\n", id)
		} else {
			c.WriteString("        &&sr_done,\n")
		}
	}
	if split && len(keys) >= 254 {
		c.WriteString("        &&sr_escape,\n    };\n")
	} else if len(keys) >= 254 {
		c.WriteString(`        &&sr_escape,
    };
    static const void *const extended[] = {
`)
		for id := 255; id < len(keys)+2; id++ {
			fmt.Fprintf(c, "        &&sr_op_%d,\n", id)
		}
		c.WriteString("    };\n")
	} else {
		c.WriteString("        &&sr_done,\n    };\n")
	}
	c.WriteString(`#if SR_INLINE_PACKED_DISPATCH
    const void *const *jump = direct;
    /* Materialize the table base once so dispatch needs only an indexed load. */
    __asm__("" : "+r"(jump));
#define SR_PACKED_DISPATCH() goto *jump[*code++]
#else
#define SR_PACKED_DISPATCH() goto *direct[*code++]
#endif
    goto sr_next;
`)
	if split && cutoff < 255 {
		c.WriteString(`sr_slow:
    code = sr_compact_wide(cpu, code, code[-1]);
    goto sr_next;
`)
	}
	if escapeBytes == 1 && len(keys) >= 254 {
		if split {
			c.WriteString(`sr_escape: {
        const unsigned opcode = 255u + *code++;
        code = sr_compact_wide(cpu, code, opcode);
        if (!code) return;
    }
`)
		} else {
			c.WriteString(`sr_escape: {
        const unsigned slot = *code++;
        if (slot >= sizeof extended / sizeof extended[0]) return;
        goto *extended[slot];
    }
`)
		}
	} else if split && len(keys) >= 254 {
		c.WriteString(`sr_escape: {
        const unsigned opcode = sr_compact_read_operand(code, 2);
        if (opcode < 255) return;
        code = sr_compact_wide(cpu, code + 2, opcode);
        if (!code) return;
    }
`)
	} else if len(keys) >= 254 {
		c.WriteString(`sr_escape: {
        const unsigned opcode = sr_compact_read_operand(code, 2);
        code += 2;
        if (opcode < 255 || opcode - 255 >= sizeof extended / sizeof extended[0])
            return;
        goto *extended[opcode - 255];
    }
`)
	}
	c.WriteString(`sr_next:
    SR_PACKED_DISPATCH();
#define SR_COMPACT_RUN_CASE(id) sr_op_##id:
#if SR_INLINE_PACKED_DISPATCH
#define SR_COMPACT_RUN_NEXT() SR_PACKED_DISPATCH()
#else
#define SR_COMPACT_RUN_NEXT() goto sr_next
#endif
#else
    for (;;) {
        unsigned opcode = *code++;
`)
	if escapeBytes == 1 && len(keys) >= 254 {
		c.WriteString("        if (opcode == 255) opcode = 255u + *code++;\n")
	} else if len(keys) >= 254 {
		c.WriteString(`        if (opcode == 255) {
            opcode = sr_compact_read_operand(code, 2);
            code += 2;
        }
`)
	}
	if split {
		fmt.Fprintf(c, `        if (opcode >= %d) {
            code = sr_compact_wide(cpu, code, opcode);
            if (!code) return;
            continue;
        }
`, cutoff)
	}
	c.WriteString(`        switch (opcode) {
        case 0: return;
#define SR_COMPACT_RUN_CASE(id) case id:
#define SR_COMPACT_RUN_NEXT() break
#endif
`)
	spans.writeCase(c)
	for _, key := range handlerOrder {
		if !split || int(ids[key]) < cutoff {
			writeCase(key)
		}
	}
	c.WriteString(`#undef SR_COMPACT_RUN_CASE
#undef SR_COMPACT_RUN_NEXT
#undef SR_PACKED_DISPATCH
#undef SR_INLINE_PACKED_DISPATCH
#if SNESRECOMP_COMPACT_THREADED_RUN && (defined(__GNUC__) || defined(__clang__))
sr_done:
    return;
#else
        default: return;
        }
    }
#endif
}
`)
}

// Bodies follow layout order. The dispatch tables follow serialized ID
// order so splitting a table never changes the packed instruction stream.
func (catalog *CompactCatalog) writeSecondaryCalls(h, c *strings.Builder, first, end int) {
	c.WriteString(`#undef SR_COMPACT_RUN_CASE
#undef SR_COMPACT_RUN_NEXT
`)
	emit := func(suffix, attr string, low, high int) {
		if attr != "" {
			fmt.Fprintf(c, "#ifndef %s\n#define %s\n#endif\n", attr, attr)
		}
		fmt.Fprintf(c, "static const uint8 *(*const sr_secondary%s[])(CpuState *, const uint8 *) %s = {\n", suffix, attr)
		for id := low; id < high; id++ {
			fmt.Fprintf(c, "    sr_compact_wide_%d,\n", id)
		}
		c.WriteString("};\n")
	}
	n := catalog.PackedSecondarySplit
	split := n > 0 && n < end-first
	if split {
		fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_SECONDARY_SPLIT %d\n", n)
		emit("_low", "SNESRECOMP_COMPACT_LOW_TABLE_ATTRIBUTES", first, first+n)
		emit("_high", "SNESRECOMP_COMPACT_HIGH_TABLE_ATTRIBUTES", first+n, end)
	} else {
		emit("", "", first, end)
	}
	// Subtracting the first ID also rejects IDs below the table on unsigned
	// underflow. Check before indexing either table, including escaped IDs.
	fmt.Fprintf(c, `#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline const uint8 *sr_compact_wide(CpuState *cpu, const uint8 *code, unsigned opcode) {
    if (opcode - %du >= %du) return 0;
`, first, end-first)
	if split {
		fmt.Fprintf(c, "    if (opcode < %du) return sr_secondary_low[opcode - %du](cpu, code);\n", first+n, first)
		fmt.Fprintf(c, "    return sr_secondary_high[opcode - %du](cpu, code);\n", first+n)
	} else {
		fmt.Fprintf(c, "    return sr_secondary[opcode - %du](cpu, code);\n", first)
	}
	c.WriteString("}\n\n")
}

// Longest records come first so identical records and byte-exact suffixes
// can point into a single immutable stream. Offsets remain deterministic.
func poolCompactRuns(records map[string]string) ([]byte, map[string]int) {
	unique := make(map[string]struct{}, len(records))
	for _, record := range records {
		unique[record] = struct{}{}
	}
	ordered := make([]string, 0, len(unique))
	for record := range unique {
		ordered = append(ordered, record)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if len(ordered[i]) != len(ordered[j]) {
			return len(ordered[i]) > len(ordered[j])
		}
		return ordered[i] < ordered[j]
	})
	var data []byte
	offsets := make(map[string]int, len(ordered))
	for _, record := range ordered {
		if _, found := offsets[record]; found {
			continue
		}
		start := len(data)
		data = append(data, record...)
		for i := 0; i < len(record); i++ {
			suffix := record[i:]
			if _, needed := unique[suffix]; needed {
				if _, found := offsets[suffix]; !found {
					offsets[suffix] = start + i
				}
			}
		}
	}
	return data, offsets
}

func writeCompactRunStep(c *strings.Builder, operation CompactRunOp, widths []int) {
	if hasFixedAddress(operation, widths) {
		operation.addressMode = 0
		operation.body = strings.Replace(operation.body, "sr_packed_address(", "sr_packed_fixed_address(", 1)
	}
	for arg, operand := range operation.args {
		if operation.addressMode != 0 {
			if arg+1 == operation.addressMode {
				fmt.Fprintf(c, "            const uint8 *_operand%d = code;\n", arg)
				continue
			}
			if arg == operation.addressMode {
				fmt.Fprintf(c, "            uint8 _operand%d = code[1];\n            code += 2 + (_operand%d >> 7);\n", arg, arg)
				continue
			}
		}
		width := widths[arg]
		if operation.relative && arg == 0 && width == 1 {
			c.WriteString("            uint16 _operand0 = 32640u + *code++;\n")
			continue
		}
		fmt.Fprintf(c, "            uint%d _operand%d = ", 8*operand.width, arg)
		if width == 0 {
			fmt.Fprintf(c, "%du;\n", operand.value)
		} else {
			fmt.Fprintf(c, "sr_compact_read_operand(code, %d);\n            code += %d;\n", width, width)
		}
	}
	for _, line := range strings.Split(operation.body, "\n") {
		fmt.Fprintf(c, "            %s\n", line)
	}
}

package promote

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Body is the emitted form of one routine.
type Body struct {
	Descriptor string // its SrPromoted
	Source     string
	// Declaration covers the function, the descriptor and the ordinary entry.
	Declaration string
	// Resumes are the blocks the ordinary body must be able to continue at.
	Resumes []Resume
}

// Resume pairs a result of sr_promoted_run with the ordinary block it stands
// for, by what the decoder knows it by.
type Resume struct {
	Code    uint32
	PC      uint32
	Label   uint8
	Context uint64
}

// resume is the result that continues the ordinary body at a block.
func resume(pc uint32, label, twin uint8) uint32 {
	return 0x40000 | uint32(twin)<<19 | uint32(label)<<16 | pc&0xffff
}

func (e Edge) resume() uint32   { return resume(e.PC, e.Label, e.Twin) }
func (b *Block) resume() uint32 { return resume(b.PC, b.Label, b.Twin) }

// Calls writes the transfers that need names from the ordinary emission.
type Calls interface {
	// Direct names the site record of a JSR or JSL through the call runtime,
	// and says whether its route is a row of the dispatch table.
	Direct(op *ir.Call) (site string, row bool)
	// Table is the shared dispatch at a resolved site. A jump passes the packed
	// entry context its target takes over, a call none. An empty string declines.
	Table(pc uint32, context string) string
}

// function is one C function. Several routines can ask for the same one.
type function struct {
	once    sync.Once
	source  string
	resumes []uint32
	err     error
}

type writer struct {
	*routine
	ordinary     Calls
	record       *recordSpan
	exportRecord bool
	stream       bool // caller owns a bounded record window
	streamLeaf   bool // leaf consumes a record from the caller
	hoisted      guards
	burst        map[*Instr]int
	reuse        *recordSpan
	users        map[*Instr]bool
	attempt      map[int]int
	b            bytes.Buffer
	resumes      []uint32
	stops        map[int]bool
	goes         map[int][]int // the blocks each one jumps to in this body
	sites        strings.Builder
	nextSite     int
	usesD        bool
	usesDB       bool
	usesFree     bool
	frame        string // the pointer S counts from here, sp or fp
	// handed says that the address of the current instruction can turn out to
	// be a register with a callback, which hands the block back. With exact it
	// always is one, and CpuState is ready for that.
	handed   bool
	exact    bool
	asked    *Instr // has its answer already, for all that it does
	checking bool
	at       int // the current block
	ins      *Instr
	err      error
}

func (r *routine) symbol() string {
	name := fmt.Sprintf("sr_promoted_%06x_m%dx%d", r.Key.Address, r.Key.M&1, r.Key.X&1)
	if r.piece != 0 {
		// Two pieces can start at the same instruction with different stacks.
		name += fmt.Sprintf("_p%d", r.piece)
	}
	return name
}

func (r *routine) signature() string {
	return fmt.Sprintf("int %s(CpuState *cpu, uint8 *sp)", r.symbol())
}

// Emit writes the promoted body for a unit, or returns nil when it has none.
func (p *Program) Emit(key ir.HandlerKey, calls Calls) (*Body, error) {
	r := p.routines[key]
	if r == nil || r.reason != "" {
		return nil, nil
	}
	body := &Body{Descriptor: r.symbol() + "_entry"}
	// The ordinary body continues whatever any part of the routine hands back.
	for _, part := range r.parts() {
		part.write(calls, p.Checking)
		if part.text.err != nil {
			return nil, fmt.Errorf("%06x M%dX%d: %w", part.Key.Address, part.Key.M, part.Key.X, part.text.err)
		}
		for _, code := range part.text.resumes {
			at, ok := r.labels[code]
			if !ok {
				return nil, fmt.Errorf("%06x M%dX%d has no block for %05x", key.Address, key.M, key.X, code)
			}
			if !slices.Contains(body.Resumes, at) {
				body.Resumes = append(body.Resumes, at)
			}
		}
	}
	descriptor, err := r.descriptor()
	if err != nil {
		return nil, err
	}
	body.Source = r.text.source + descriptor
	body.Declaration = fmt.Sprintf("%s;\nextern const SrPromoted %s;\nRecompReturn %s(CpuState *cpu);\n", r.signature(), body.Descriptor, r.Name)
	return body, nil
}

// Pieces returns the shared functions of everything emitted so far.
func (p *Program) Pieces() (declarations string, sources []string) {
	var out strings.Builder
	for _, r := range p.order {
		if r.piece != 0 && r.text.source != "" {
			fmt.Fprintf(&out, "%s;\n", r.signature())
			sources = append(sources, r.text.source)
		}
	}
	return out.String(), sources
}

// Table defines the sorted list of routines a computed transfer may enter. A
// hooked routine keeps its predicate in front and stays out.
func (p *Program) Table() string {
	var list []*routine
	for _, r := range p.order {
		if r.reach.pointed && r.reason == "" && !r.Hooked && r.text.source != "" {
			list = append(list, r)
		}
	}
	key := func(r *routine) uint32 { return uint32(r.Key.M<<1|r.Key.X)<<24 | r.Key.Address }
	slices.SortFunc(list, func(a, b *routine) int { return cmp.Compare(key(a), key(b)) })
	var out strings.Builder
	out.WriteString("static const SrPromotedTarget sr_promoted_targets[] = {\n")
	for _, r := range list {
		fmt.Fprintf(&out, "    {0x%07xu, &%s_entry},\n", key(r), r.symbol())
	}
	if len(list) == 0 {
		out.WriteString("    {0, 0},\n")
	}
	fmt.Fprintf(&out, "};\nconst SrPromotedTable sr_promoted_table = {%d, sr_promoted_targets};\n", len(list))
	return out.String()
}

// parts lists the functions a routine can run in without a call, its own
// first.
func (r *routine) parts() []*routine {
	list := []*routine{r}
	for n := 0; n < len(list); n++ {
		for i := range list[n].tails {
			for _, t := range list[n].tails[i] {
				if t.piece && t.direct && !slices.Contains(list, t.target) {
					list = append(list, t.target)
				}
			}
		}
	}
	return list
}

// blocks writes the code of the listed blocks, then the ways out of them.
func (r *routine) blocks(calls Calls, checking, streamLeaf bool, list []int) *writer {
	w := &writer{routine: r, ordinary: calls, checking: checking, stops: map[int]bool{}, goes: map[int][]int{}}
	if r.dispatchHandler {
		w.burst = r.dispatchStores()
	}
	if streamLeaf {
		w.streamLeaf = true
		for _, g := range r.guards {
			w.hoisted = w.hoisted.or(g)
		}
		for n, reg := range indexes {
			if r.writes&register(reg, 0) != 0 {
				w.hoisted[n] = guard{}
			}
		}
	}
	if r.recordsEnabled {
		w.record = r.recordSpan()
	}
	for _, i := range list {
		w.block(i)
	}
	for _, i := range list {
		if w.stops[i] {
			w.stopBlock(i)
		}
	}
	return w
}

// entered lists the blocks the body can get to from its first. Calls that
// leave at the widths of a block this body hands back do without it.
func (w *writer) entered() []int {
	seen := map[int]bool{w.Entry: true}
	list := []int{w.Entry}
	for n := 0; n < len(list); n++ {
		for _, to := range w.goes[list[n]] {
			if !seen[to] {
				seen[to] = true
				list = append(list, to)
			}
		}
	}
	slices.Sort(list)
	return list
}

func (r *routine) write(calls Calls, checking bool) {
	r.text.once.Do(func() {
		w := r.body(calls, checking, false)
		var out strings.Builder
		out.WriteString(w.sites.String())
		fmt.Fprintf(&out, "SR_PROMOTED_CODE(%s)\n%s {\n", r.symbol(), r.signature())
		out.WriteString(w.functionBody())
		r.text.source, r.text.resumes, r.text.err = out.String(), w.resumes, w.err
	})
}

func (r *routine) body(calls Calls, checking, streamLeaf bool) *writer {
	var all []int
	for i := range r.Blocks {
		if r.in[i].seen {
			all = append(all, i)
		}
	}
	w := r.blocks(calls, checking, streamLeaf, all)
	if list := w.entered(); len(list) < len(all) {
		w = r.blocks(calls, checking, streamLeaf, list)
	}
	return w
}

func (w *writer) functionBody() string {
	r := w.routine
	var out strings.Builder
	if w.streamLeaf {
		// Fail before the first guest effect and run the original leaf.
		// Its per-block checks still decide the exact handback point.
		tests := []string{"!resident"}
		for n, reg := range []string{"cpu->X", "cpu->Y"} {
			if test := w.hoisted[n].fails(reg, below(2)); test != "" {
				tests = append(tests, test)
			}
		}
		fmt.Fprintf(&out, "    if (SR_PROMOTED_UNLIKELY(%s)) return %s(cpu, sp);\n", strings.Join(tests, " || "), r.symbol())
	}
	fmt.Fprintf(&out, "    SR_PROMOTED_ENTERED(0x%08xu);\n", uint32(r.Key.M<<1|r.Key.X)<<24|r.Key.Address)
	out.WriteString("    uint8 *const ram = cpu->ram;\n    uint32 a = 0, al = 0, ah = 0, x = 0, y = 0, nv = 0, zv = 0, c = 0, vv = 0;\n")
	if w.usesDB {
		out.WriteString("    uint32 db = cpu->DB;\n")
	}
	if w.usesD {
		out.WriteString("    uint32 d = cpu->D;\n")
	}
	if w.usesFree {
		if r.in[r.Entry].free {
			out.WriteString("    uint8 *fp = ram + cpu->S;\n")
		} else {
			out.WriteString("    uint8 *fp = sp;\n")
		}
	}
	out.WriteString(load(r.live[r.Entry], r.Blocks[r.Entry].M))
	if w.stream && w.reuse != nil {
		fmt.Fprintf(&out, "    uint8 window[%d], *saved = window; unsigned remaining = 0; int ready = 0;\n", recordWindow)
	} else if w.reuse != nil {
		fmt.Fprintf(&out, "    uint8 saved[%d]; int ready = 0;\n", w.reuse.end-w.reuse.first)
	}
	if rec := w.record; rec != nil && !w.streamLeaf {
		size := rec.end - rec.first
		if !w.exportRecord {
			fmt.Fprintf(&out, "    uint8 record[%d];\n", size)
		}
		fmt.Fprintf(&out, "    const int resident = %s <= 0x%xu && sr_bus_peek_rom_span(((uint32)cpu->DB << 16) + %s + %du, record, %du);\n", indexName(rec.index), 0x10000-rec.end, indexName(rec.index), rec.first, size)
		if w.exportRecord {
			out.WriteString("    *hit = resident;\n")
		}
	}
	fmt.Fprintf(&out, "    goto B%d;\n", r.Entry)
	out.WriteString(w.b.String())
	out.WriteString("    SR_PROMOTED_UNUSED(ram, a, al, ah, x, y, nv, zv, c, vv);\n}\n")
	return out.String()
}

// descriptor writes the entry record the runtime checks.
func (r *routine) descriptor() (string, error) {
	entry := &r.Blocks[r.Entry]
	flags := uint32(entry.M<<1 | entry.X)
	bank, page := uint32(0), uint32(0)
	if r.needDB {
		flags |= 4
		if r.start.db.kind == baseConst {
			flags, bank = flags^(4|64), r.start.db.c
		}
	}
	if r.needD {
		flags |= 8
		if r.start.d.kind == baseConst {
			flags, page = flags^(8|128), r.start.d.c
		}
	}
	if r.needPB {
		flags |= 16
	}
	if r.long {
		flags |= 32
	}
	returns := r.returns
	if returns == 0 {
		returns = r.Key.Address
	}
	if r.low > 255*4 || r.above > 255 {
		return "", fmt.Errorf("%06x needs %d and %d stack bytes", r.Key.Address, r.low, r.above)
	}
	return fmt.Sprintf("const SrPromoted %s_entry = {%s, 0x%08xu, 0x%08xu, %du, %du, 0x%04xu};\n",
		r.symbol(), r.symbol(), flags<<24|r.Key.Address, bank<<24|r.bank()<<16|returns&0xffff, (r.low+3)/4, r.above, page), nil
}

func (w *writer) line(format string, args ...any) { fmt.Fprintf(&w.b, "    "+format+"\n", args...) }

// hand registers a block the ordinary body has to continue at.
func (w *writer) hand(code uint32) uint32 {
	if !slices.Contains(w.resumes, code) {
		w.resumes = append(w.resumes, code)
	}
	return code
}

func load(s state, m uint8) string {
	var b strings.Builder
	add := func(have state, text string) {
		if s&have != 0 {
			b.WriteString("    " + text + "\n")
		}
	}
	if m == 0 {
		add(sA|sB, "a = cpu->A;")
	} else {
		add(sA, "al = sr_promoted_low(&cpu->A);")
		add(sB, "ah = sr_promoted_high(&cpu->A);")
	}
	add(sX, "x = cpu->X;")
	add(sY, "y = cpu->Y;")
	add(sN, "nv = (uint32)cpu->_flag_N << 31;")
	add(sZ, "zv = cpu->_flag_Z ^ 1u;")
	add(sC, "c = cpu->_flag_C;")
	add(sV, "vv = (uint32)cpu->_flag_V << 15;")
	return b.String()
}

func store(s state, m uint8) string {
	var b strings.Builder
	add := func(on bool, text string) {
		if on {
			b.WriteString("    " + text + "\n")
		}
	}
	both := s&(sA|sB) == sA|sB
	switch {
	case m == 0:
		add(both, "cpu->A = (uint16)a;")
		add(!both && s&sA != 0, "sr_promoted_put_low(&cpu->A, a);")
		add(!both && s&sB != 0, "sr_promoted_put_high(&cpu->A, a >> 8);")
	default:
		add(both, "cpu->A = (uint16)(ah << 8 | al);")
		add(!both && s&sA != 0, "sr_promoted_put_low(&cpu->A, al);")
		add(!both && s&sB != 0, "sr_promoted_put_high(&cpu->A, ah);")
	}
	add(s&sX != 0, "cpu->X = (uint16)x;")
	add(s&sY != 0, "cpu->Y = (uint16)y;")
	add(s&sN != 0, "cpu->_flag_N = (uint8)(nv >> 31);")
	add(s&sZ != 0, "cpu->_flag_Z = zv == 0;")
	add(s&sC != 0, "cpu->_flag_C = (uint8)c;")
	add(s&sV != 0, "cpu->_flag_V = (uint8)(vv >> 15 & 1u);")
	return b.String()
}

// syncWidths makes CpuState's M and X agree with the code about to run.
func (w *writer) syncWidths(held int8, m, x uint8) {
	if held != int8(m<<1|x) {
		w.line("sr_promoted_widths(cpu, %du, %du);", m, x)
	}
}

func (w *writer) leave(depth int, code uint32) {
	w.line("cpu->S = (uint16)(%s - ram - %d);", w.frame, depth)
	w.line("return 0x%05x;", w.hand(code))
}

// meet prepares for an instruction that can reach a register of the host.
func (w *writer) meet(i int, ins *Instr, reach hostReach) {
	w.handed, w.exact, w.at, w.ins = false, false, i, ins
	switch first := ins == &w.Blocks[i].Code[0]; {
	case reach == hostNever || w.asked == ins:
	case !first || reach == hostAlways && !w.yields(i):
		w.err = fmt.Errorf("$%06x can call the host in the middle of a block", ins.PC)
	case reach == hostAlways:
		w.exact = true
	default:
		w.handed, w.stops[i] = true, true
	}
}

// refuse hands the block back if the condition holds. Nothing that shows may
// have happened by then: the ordinary body starts the instruction over.
func (w *writer) refuse(condition string) {
	if w.handed {
		w.back(w.at, backHost, condition)
	}
}

// The reasons a block goes back to the ordinary body, for the check.
const (
	backHost    = 1 + iota // an address is a register with a callback
	backBank               // DB does not map low RAM
	backPage               // D is another one
	backIndex              // an index register is out of its bounds
	backTable              // and one for a jump table
	backStack              // S has left its buffer
	backCode               // this block was not promoted
	backMachine            // the machine changed behind a call or a callback
)

// back writes a test in front of a block's effects that hands it back.
func (w *writer) back(i, why int, condition string) {
	w.stops[i] = true
	if w.checking {
		w.line("if (SR_PROMOTED_UNLIKELY(%s)) { SR_PROMOTED_BACK(0x%08xu, %d); goto S%d; }", condition, w.Blocks[i].name(), why, i)
		return
	}
	w.line("if (SR_PROMOTED_UNLIKELY(%s)) goto S%d;", condition, i)
}

// left returns what ends the body behind a call, if anything does.
func (w *writer) left(i int, call string) {
	if w.checking {
		w.line("{ const int left = %s; if (left) { SR_PROMOTED_BACK(0x%08xu, left > 0 ? %d : 0); return left; } }", call, w.Blocks[i].name(), backMachine)
		return
	}
	w.line("{ const int left = %s; if (left) return left; }", call)
}

// name identifies an ordinary block by its PC and widths, like an entry.
func (b *Block) name() uint32 { return uint32(b.Label)<<24 | b.PC&0xffffff }

// stopBlock hands a whole block back before any of its effects.
func (w *writer) stopBlock(i int) {
	b := &w.Blocks[i]
	fmt.Fprintf(&w.b, "  S%d: /* %s $%06x */\n", i, w.stop[i], b.PC)
	w.b.WriteString(store(w.dirty[i], b.M))
	w.syncWidths(w.widths[i], b.M, b.X)
	w.enterFrame(i)
	w.leave(w.in[i].depth, b.resume())
}

func (w *writer) enterFrame(i int) {
	w.frame = "sp"
	if w.in[i].free {
		w.frame, w.usesFree = "fp", true
	}
}

func (w *writer) block(i int) {
	b := &w.Blocks[i]
	w.enterFrame(i)
	if w.stop[i] != "" {
		w.stops[i] = true
		fmt.Fprintf(&w.b, "  B%d:\n", i)
		if w.checking {
			w.line("SR_PROMOTED_BACK(0x%08xu, %d);", b.name(), backCode)
		}
		w.line("goto S%d;", i)
		return
	}
	fmt.Fprintf(&w.b, "  B%d: /* $%06x M%dX%d */\n", i, b.PC, b.M, b.X)
	if c := w.checks[i]; c != 0 {
		if c&checkDB != 0 {
			w.usesDB = true
			w.back(i, backBank, "!sr_promoted_low_bank(db)")
		}
		if c&checkD != 0 {
			w.usesD = true
			if page := w.expectedPage(w.in[i]); page.kind == baseConst {
				w.back(i, backPage, fmt.Sprintf("d != 0x%04xu", page.c))
			} else {
				w.back(i, backPage, "!sr_promoted_low_page(d)")
			}
		}
	}
	for n, g := range w.guards[i] {
		if w.hoisted[n].on {
			continue
		}
		before := w.in[i].index(indexes[n])
		if test := g.fails(indexName(indexes[n]), *before); test != "" {
			w.back(i, backIndex, test)
		}
	}
	if c := &w.calls[i]; c.kind == callTable && c.direct(b.Table) {
		test := fmt.Sprintf("%s >= %du", b.Table.index(), len(b.Table.Entries))
		if slices.Contains(b.Table.Entries, 0) {
			test += fmt.Sprintf(" || !%s[%s]", w.tableName(i), b.Table.index())
		}
		w.back(i, backTable, test)
	}
	if w.in[i].free {
		if under, over := w.slide(i); under > 0 || over > 0 {
			w.back(i, backStack, fmt.Sprintf("(uint32)(fp - ram) - %du > %du", under, 0x1fff-over-under))
		}
	}
	f := w.checked(i)
	dirty := w.dirty[i]
	if w.yields(i) {
		w.b.WriteString(store(dirty, b.M))
		w.syncWidths(w.widths[i], b.M, b.X)
		w.line("cpu->S = (uint16)(sp - ram - %d);", f.depth)
		w.position(i)
	}
	w.raster(i)
	// Each instruction has a scope for its temporaries, if it needs any code.
	var current *Instr
	open, code := 0, 0
	closed := func() {
		if current != nil && w.b.Len() > code {
			w.b.WriteString("    }\n")
		} else if current != nil {
			w.b.Truncate(open)
		}
	}
	m, x := w.run(i, &f, func(ins *Instr, raw ir.Op, at *facts, m, x uint8) {
		if ins != current {
			closed()
			current, open = ins, w.b.Len()
			w.b.WriteString("    {\n")
			code = w.b.Len()
		}
		w.meet(i, ins, w.reachOf(i, ins, raw, at))
		if op, ok := raw.(ir.PullReg); ok && op.Reg == ir.P {
			w.pullStatus(i, at, dirty, m, x)
		} else if op, ok := raw.(ir.Transfer); ok && op.Destination == ir.S {
			w.moveStack(i, op, at, dirty, m, x)
		} else {
			w.operation(raw, at, m, x, w.bank())
		}
		if _, stop := raw.(ir.Break); w.exact || stop && b.Yields {
			w.b.WriteString(load(sAll, m)) // the callback may have changed them
		}
		_, def, _ := effects(raw, m, x)
		dirty |= def
	})
	closed()
	if w.checking {
		w.line("SR_PROMOTED_BLOCK(0x%08xu);", b.name())
	}
	if f.slid != 0 {
		w.line("fp -= %d;", f.slid)
	}
	switch c := w.calls[i]; c.kind {
	case callDirect:
		w.direct(i, &f, c, m, x)
		return
	case callOrdinary, callIndexed, callOpen:
		w.ordinaryCall(i, &f, c, m, x)
		return
	case callTable:
		w.tableCall(i, &f, &w.calls[i], m, x)
		return
	}
	switch w.leaves[i] {
	case leaveReturn:
		s := w.end(i)
		exit := "0"
		// An inline stream leaf lets the host compiler eliminate flags
		// overwritten by its caller before they reach CpuState.
		if s&sNZ == sNZ && !w.streamLeaf {
			// Almost every return stores these. The runtime does it once.
			exit = "sr_promoted_exit_nz(cpu, nv, zv)"
			switch {
			case s&sV != 0 && s&sC != 0:
				exit = "sr_promoted_exit_nzcv(cpu, nv, zv, c | (vv & 0x8000u))"
				s &^= sV | sC
			case s&sC != 0:
				exit = "sr_promoted_exit_nzc(cpu, nv, zv, c)"
				s &^= sC
			}
			s &^= sNZ
		}
		w.b.WriteString(store(s, m))
		w.syncWidths(w.widths[i], m, x)
		w.line("return %s;", exit)
		return
	case leaveFrame:
		ret, _ := b.ret()
		w.commit(i, f.depth, m, x)
		w.position(i)
		flags := "0u"
		if ret.Long {
			flags = "SR_RETURN_LONG"
		}
		w.line("return sr_promoted_return(cpu, 0x%06xu, %s);", b.last().PC, flags)
		return
	case leaveIndirect:
		w.indirect(i, &f, m, x)
		return
	case leaveTable:
		w.commit(i, f.depth, m, x)
		w.position(i)
		w.line("return -1 - (int)%s;", w.table(b.last().PC, "sr_promoted_context()"))
		return
	case leaveInterrupt:
		w.b.WriteString(store(w.end(i)&sRegs, m))
		w.line("cpu->S = (uint16)(sp - ram - %d);", f.depth)
		w.line("return sr_promoted_interrupt(cpu);")
		return
	}
	if br, ok := b.branch(); ok && len(b.Next) == 2 {
		w.line("if (%s) {", condition(br))
		w.onward(i, 1, &f, m, x)
		w.line("}")
		w.onward(i, 0, &f, m, x)
		return
	}
	if len(b.Next) != 1 {
		w.err = fmt.Errorf("block %06x has %d successors", b.PC, len(b.Next))
		return
	}
	w.onward(i, 0, &f, m, x)
}

// onward takes an edge, and checks the machine first where the host may have
// run an interrupt meanwhile. A poll offers it the wait, as the ordinary body
// does on this edge.
func (w *writer) onward(i, e int, f *facts, m, x uint8) {
	to := w.Blocks[i].Next[e]
	if w.attempt != nil && w.attempt[i] != to.Target {
		w.line("return 1;")
		return
	}
	if !w.waits(i, to) {
		if w.beam && e == 1 && to.Target == i && m == 1 && !w.checking && !w.Hooked && !w.mismatched(i, i) {
			if bank := beamBank(&w.Blocks[i], w.predicateIR); bank != "" {
				if bank == "db" {
					w.usesDB = true
				}
				w.line("sr_promoted_poll_beam(%s);", bank)
			}
		}
		if b := &w.Blocks[i]; b.Poll != "" && e == 1 && (f.db.kind != baseConst || fullWorkRAM(f.db.c)) {
			w.usesDB = true
			w.line("if (SR_PROMOTED_UNLIKELY((db & 0xfeu) == 0x7eu)) {")
			w.b.WriteString(store(w.end(i), m))
			w.syncWidths(w.widths[i], m, x)
			w.leave(f.depth, to.resume())
			w.line("}")
		}
		w.edge(i, e, f.depth, m, x)
		return
	}
	w.commit(i, f.depth, m, x)
	if w.Blocks[i].Poll != "" && e == 1 {
		w.position(i)
		w.line("%s", w.Blocks[i].Poll)
	}
	w.left(i, fmt.Sprintf("sr_promoted_check(cpu, sp - %d, &%s)", f.depth, w.behind("", f, &Block{Next: []Edge{to}})))
	w.rejoin(i, e, f)
}

func (w *writer) table(pc uint32, context string) string {
	text := w.ordinary.Table(pc, context)
	if text == "" {
		w.err = fmt.Errorf("no shared dispatch at %06x", pc)
	}
	return text
}

// commit makes CpuState exact at the end of a block.
func (w *writer) commit(i, depth int, m, x uint8) {
	w.b.WriteString(store(w.end(i), m))
	w.syncWidths(w.widths[i], m, x)
	w.line("cpu->S = (uint16)(%s - ram - %d);", w.frame, depth)
}

// indirect reads the live pointer once. Targets inside this unit stay in the
// promoted body. Anything else is the registry's to resolve.
func (w *writer) indirect(i int, f *facts, m, x uint8) {
	b := &w.Blocks[i]
	site := b.last().PC
	pb := fmt.Sprintf("0x%06xu", w.bank()<<16)
	if !w.needPB {
		pb = "((uint32)cpu->PB << 16)"
	}
	inside := func(pc uint32) string {
		if !w.needPB && b.Indirect != 0xdc {
			return fmt.Sprintf("(target & 0xffffu) == 0x%04xu", pc&0xffff) // it cannot leave the bank
		}
		return fmt.Sprintf("target == 0x%06xu", w.bank()<<16|pc&0xffff)
	}
	w.line("{")
	from := fmt.Sprintf("0x%04xu", b.Operand)
	if b.Indirect == 0x7c {
		from = fmt.Sprintf("%s | (uint16)(0x%04xu + x)", pb, b.Operand)
	}
	w.refuse(fmt.Sprintf("sr_promoted_hosts(%s, 3u)", from))
	switch b.Indirect {
	case 0x6c:
		w.line("const uint32 target = %s | sr_promoted_pointer(cpu, 0u, 0x%04xu);", pb, b.Operand)
	case 0x7c:
		w.line("const uint32 target = %s | sr_promoted_pointer(cpu, %s, (uint16)(0x%04xu + x));", pb, pb, b.Operand)
	case 0xdc:
		w.line("uint32 target = sr_promoted_pointer(cpu, 0u, 0x%04xu);", b.Operand)
		w.line("target |= sr_promoted_read8(cpu, 0x%04xu) << 16;", uint16(b.Operand+2))
	default:
		w.err = fmt.Errorf("unsupported indirect jump $%02x", b.Indirect)
	}
	if f.depth >= 0 {
		for e, to := range b.Next {
			// The flags at the jump are the ones this body runs with.
			if (to.Target >= 0 || to.Piece != nil) && to.M == m && to.X == x {
				w.line("if (%s) {", inside(to.PC))
				w.edge(i, e, f.depth, m, x)
				w.line("}")
			}
		}
	}
	w.commit(i, f.depth, m, x)
	w.position(i)
	if t := w.predicted[i]; t != nil && f.depth == 0 && !f.free && t.Key.M == m && t.Key.X == x {
		w.line("if (x == 0) {")
		w.line("const int hit = sr_promoted_try_jump(cpu, target, &%s_entry);", t.symbol())
		w.line("if (hit) return hit;")
		w.line("}")
	}
	w.line("return sr_promoted_jump(cpu, target, 0x%06xu, &sr_promoted_table);", site)
	w.line("}")
}

func condition(br ir.CondBranch) string {
	test := map[ir.Reg][2]string{
		ir.N:  {"(int32)nv >= 0", "(int32)nv < 0"},
		ir.ZF: {"zv != 0", "zv == 0"},
		ir.C:  {"c == 0", "c != 0"},
		ir.V:  {"(vv & 0x8000u) == 0", "(vv & 0x8000u) != 0"},
	}[br.Flag]
	return test[br.TakeIf&1]
}

// edge follows one successor of a block that ends without a call.
func (w *writer) edge(i, e, depth int, m, x uint8) {
	if to := w.Blocks[i].Next[e]; to.Target < 0 && to.Piece == nil {
		w.leaveUnit(i, e, depth, m, x)
		return
	}
	w.follow(i, e, depth, m, x, w.end(i), 0, w.widths[i])
}

// follow continues at a block of this body or of a shared piece. dirty names
// the locals that are newer than CpuState, stale those that are older, and
// held the widths CpuState has. The accumulator is in its form for m.
func (w *writer) follow(i, e, depth int, m, x uint8, dirty, stale state, held int8) {
	to := w.Blocks[i].Next[e]
	if to.Target >= 0 && !w.mismatched(i, to.Target) {
		// Registers are converted for a block decoded at other widths.
		w.widthsTo(m, x, to.M, to.X)
		w.b.WriteString(load(stale&w.live[to.Target], to.M))
		w.line("goto B%d;", to.Target)
		w.goes[i] = append(w.goes[i], to.Target)
		return
	}
	if to.Target < 0 && w.tails[i][e].direct {
		t := w.tails[i][e].target
		w.b.WriteString(store(t.handover(dirty), m))
		w.syncWidths(held, to.M, to.X)
		if w.frame == "fp" {
			w.line("cpu->S = (uint16)(fp - ram);")
		}
		w.line("return %s(cpu, sp);", t.symbol())
		return
	}
	w.b.WriteString(store(dirty, m))
	w.syncWidths(held, to.M, to.X)
	w.leave(depth, to.resume())
}

// leaveUnit jumps to another routine, which takes over the activation.
func (w *writer) leaveUnit(i, e, depth int, m, x uint8) {
	to, t := w.Blocks[i].Next[e], w.tails[i][e]
	if t.target == nil {
		w.err = fmt.Errorf("block %06x leaves its unit", w.Blocks[i].PC)
		return
	}
	if !t.direct {
		w.commit(i, depth, m, x)
		if t.light {
			if to.Long {
				w.line("cpu->PB = 0x%02xu;", to.PC>>16&0xff)
			}
			w.line("return sr_promoted_goto(&%s_entry);", t.target.symbol())
		} else if w.position(i); to.Long {
			w.line("{ extern RecompReturn %s(CpuState *cpu); return sr_promoted_far(cpu, %s, 0x%06xu); }", t.target.Name, t.target.Name, to.PC&0xffffff)
		} else {
			w.line("return sr_promoted_tail(cpu, 0x%04xu);", to.PC&0xffff)
		}
		return
	}
	w.b.WriteString(store(t.target.handover(w.end(i)), m))
	w.syncWidths(w.widths[i], m, x)
	if to.Long {
		w.line("cpu->PB = 0x%02xu;", to.PC>>16&0xff)
	}
	site := w.site(t.target, siteTail, w.Blocks[i].last().PC, to.PC, to.Long)
	w.line("{")
	w.line("const int stopped = %s(cpu, sp);", t.target.symbol())
	w.line("return SR_PROMOTED_UNLIKELY(stopped) ? sr_promoted_unwind(cpu, &%s, stopped, sp) : 0;", site)
	w.line("}")
}

const (
	siteLong  = 1 << 26
	siteTail  = 1 << 27
	siteMixed = 1 << 28
)

// siteWidths says which decode of the next instruction the ordinary body
// continues at. It looks at the live widths only where it knows several.
func siteWidths(b *Block) uint32 {
	if len(b.Next) > 1 && !b.Fixed {
		return siteMixed | uint32(b.Next[0].Twin)<<29
	}
	return uint32(b.Next[0].Twin)<<29 | uint32(b.Next[0].Label)<<24
}

// maxTwin is what the records of a call have room for.
const maxTwin = 7

// siteFlags packs a direct transfer: its PC, the bank it enters and its kind.
func siteFlags(flags, pc, target uint32, long bool) uint32 {
	if long {
		flags |= siteLong
	}
	return flags | target&0xff0000 | pc&0xffff
}

// site describes one direct transfer, for rebuilding its activation. The
// ordinary body continues behind the instruction, at the widths left there.
func (w *writer) site(t *routine, flags, pc, target uint32, long bool) string {
	name := fmt.Sprintf("%s_site%d", w.symbol(), w.nextSite)
	w.nextSite++
	fmt.Fprintf(&w.sites, "static const SrPromotedSite %s = {%s, 0x%08xu};\n", name, t.Name, siteFlags(flags, pc, target, long))
	return name
}

func (w *writer) widthsTo(m, x, toM, toX uint8) {
	if m == 0 && toM == 1 {
		w.line("al = a & 0xffu; ah = a >> 8;")
	} else if m == 1 && toM == 0 {
		w.line("a = ah << 8 | al;")
	}
	if x == 0 && toX == 1 {
		w.line("x &= 0xffu; y &= 0xffu;")
	}
}

// fullWorkRAM decides a constant bank when compiling. A dynamic DB is tested
// by the generated code.
func fullWorkRAM(bank uint32) bool {
	_, full := ir.FullWorkRAMBank(byte(bank))
	return full
}

func (w *writer) returnAddress(c call, depth int) ([]string, int) {
	var pushed []string
	frame := ir.CallFrameAt(*c.op.SourcePC, c.op.Long)
	word, bytes := frame.Word, frame.Bytes
	at := depth
	if c.op.Long {
		pushed = append(pushed, fmt.Sprintf("sp[%d] = 0x%02xu;", -at, w.bank()))
		at++
	}
	pushed = append(pushed, fmt.Sprintf("sp[%d] = 0x%02xu;", -at, word>>8), fmt.Sprintf("sp[%d] = 0x%02xu;", -at-1, word&0xff))
	return pushed, bytes
}

func (w *writer) direct(i int, f *facts, c call, m, x uint8) {
	t := c.target
	dirty := w.end(i)
	pushed, bytes := w.returnAddress(c, f.depth)
	for _, p := range pushed {
		w.line("%s", p)
	}
	w.b.WriteString(store(dirty&t.entry, m))
	w.syncWidths(w.widths[i], m, x)
	next := w.Blocks[i].Next
	callee, args, plain := w.inlineLeaf(i, t)
	if plain {
		w.line("(void)%s(cpu, sp - %d%s);", callee, f.depth+bytes, args)
	} else {
		site := w.site(t, siteWidths(&w.Blocks[i]), *c.op.SourcePC, *c.op.Target, c.op.Long)
		for _, to := range next {
			w.hand(to.resume()) // a rebuilt call returns there
		}
		w.line("{")
		w.line("const int stopped = %s(cpu, sp - %d%s);", callee, f.depth+bytes, args)
		if w.Blocks[i].Banked {
			// The runtime takes this frame for the caller's only while it names
			// the caller.
			word := ir.CallFrameAt(*c.op.SourcePC, false).Word
			w.line("if (SR_PROMOTED_UNLIKELY(stopped || sr_promoted_moved(sp - %d, 0x%06xu))) {", f.depth+1, w.bank()<<16|uint32(word))
		} else {
			w.line("if (SR_PROMOTED_UNLIKELY(stopped)) {")
		}
		// What the callee neither needed nor touched is still only here.
		w.b.WriteString(store(dirty&^(t.entry|t.writes), m))
		w.line("return sr_promoted_unwind(cpu, &%s, stopped, sp - %d);", site, f.depth)
		w.line("}")
		w.line("}")
	}
	if t.movesPB {
		// Only RTL routines do, and their caller gets its bank back.
		w.line("cpu->PB = 0x%02xu;", w.bank())
	}
	after := w.after(i)
	behind := w.popped(i, f)
	w.exitsTo(next, t.exits, func(e int) {
		to := next[e]
		w.bases(behind, t.writesDB, t.writesD, after, m, to)
		w.follow(i, e, behind.depth, m, x, after, t.writes, int8(to.M<<1|to.X))
	})
}

// popped returns the facts behind a call, which can have pulled one byte more
// than it pushed.
func (w *writer) popped(i int, f *facts) *facts {
	if !w.Blocks[i].Banked {
		return f
	}
	g := *f
	g.depth--
	return &g
}

// exitsTo selects the block behind calls that can only end at the widths in
// exits.
func (w *writer) exitsTo(next []Edge, exits map[[2]uint8]bool, each func(e int)) {
	var can []int
	for e, to := range next {
		if exits[[2]uint8{to.M, to.X}] {
			can = append(can, e)
		}
	}
	if len(can) == 1 {
		each(can[0])
		return
	}
	w.line("switch (cpu->m_flag << 1 | cpu->x_flag) {")
	for n, e := range can {
		if n == len(can)-1 {
			w.line("default:")
		} else {
			w.line("case %d:", next[e].M<<1|next[e].X)
		}
		each(e)
	}
	w.line("}")
}

// bases reloads D and DB behind a call and keeps the facts the rest of the
// body was compiled with, or stops.
func (w *writer) bases(f *facts, bank, page bool, dirty state, m uint8, to Edge) {
	var test []string
	if bank {
		w.usesDB = true
		w.line("db = cpu->DB;")
		switch f.db.kind {
		case baseConst:
			test = append(test, fmt.Sprintf("db != 0x%02xu", f.db.c))
		case baseLow:
			test = append(test, "!sr_promoted_low_bank(db)")
		}
	}
	if page {
		w.usesD = true
		w.line("d = cpu->D;")
		switch f.d.kind {
		case baseConst:
			test = append(test, fmt.Sprintf("d != 0x%04xu", f.d.c))
		case baseLow:
			test = append(test, "!sr_promoted_low_page(d)")
		}
	}
	if len(test) == 0 {
		return
	}
	w.line("if (SR_PROMOTED_UNLIKELY(%s)) {", strings.Join(test, " || "))
	w.b.WriteString(store(dirty, m))
	w.leave(f.depth, to.resume())
	w.line("}")
}

// position reports the guest's position before anything that can reach a hook.
// It is the last block the ordinary body would have entered.
func (w *writer) position(i int) {
	w.line("cpu_trace_block(cpu, 0x%06xu);", w.Blocks[i].Lead)
}

func (w *writer) ordinaryCall(i int, f *facts, c call, m, x uint8) {
	w.b.WriteString(store(c.leaves(w.end(i)), m))
	w.syncWidths(w.widths[i], m, x)
	if c.kind != callOpen {
		w.position(i)
	}
	var target, by string
	if c.kind == callIndexed {
		target, by = fmt.Sprintf("%s_index%d", w.symbol(), w.nextSite), "index"
		fmt.Fprintf(&w.sites, "static const SrPromotedIndex %s = {0x%06xu, 0x%04xu, &sr_promoted_table};\n", target, *c.op.SourcePC&0xffffff, *c.op.TableBase)
	} else if c.kind == callOpen {
		target, by = fmt.Sprintf("%s_open%d", w.symbol(), w.nextSite), "open"
		fmt.Fprintf(&w.sites, "static const SrPromotedOpen %s = {&%s_entry, 0x%08xu};\n", target, c.target.symbol(),
			siteFlags(0, *c.op.SourcePC, *c.op.Target, c.op.Long))
	} else {
		by = "site"
		var row bool
		if target, row = w.ordinary.Direct(c.op); row {
			by = "row"
		}
	}
	site := w.behind(target, f, &w.Blocks[i])
	if early := w.earlyCall(i, c); early != "" {
		w.left(i, fmt.Sprintf("sr_promoted_call_guarded(cpu, sp - %d, &%s, %s)", f.depth, site, early))
	} else {
		w.left(i, fmt.Sprintf("sr_promoted_call_%s(cpu, sp - %d, &%s)", by, f.depth, site))
	}
	w.resumed(i, w.popped(i, f))
}

// behind records what has to hold when the runtime comes back to this body:
// the stack, the widths, PB, and whatever is known about DB and D. It names
// the PC to continue at ordinarily when something does not.
func (w *writer) behind(target string, f *facts, b *Block) string {
	next := b.Next
	name := fmt.Sprintf("%s_call%d", w.symbol(), w.nextSite)
	w.nextSite++
	expect := uint32(next[0].Label)
	if len(next) > 1 {
		if here := w.continues(b); len(here) == 1 {
			expect = uint32(next[here[0]].Label)
		} else {
			expect |= 32
		}
		if !b.Fixed {
			expect |= 1 << 28
		}
	}
	if w.needPB {
		expect |= 16 | w.bank()<<8
	}
	switch f.db.kind {
	case baseLow:
		expect |= 4
	case baseConst:
		expect |= 64 | f.db.c<<16
	}
	page := uint32(0)
	switch f.d.kind {
	case baseLow:
		expect |= 8
	case baseConst:
		expect |= 128
		page = f.d.c
	}
	address := "0"
	if target != "" {
		address = "&" + target
	}
	for _, to := range next {
		w.hand(to.resume())
	}
	expect |= uint32(next[0].Twin) << 24
	if b.Banked {
		expect |= 1 << 27
	}
	fmt.Fprintf(&w.sites, "static const SrPromotedCall %s = {%s, 0x%08xu, 0x%04xu, 0x%04xu};\n", name, address, expect, page, next[0].PC&0xffff)
	return name
}

// continues lists the edges behind a call on which this body goes on. The
// others lead to blocks it would only hand back. A call with one continuation
// in the ordinary body needs all of them, or its record could not tell.
func (w *writer) continues(b *Block) (here []int) {
	for e, to := range b.Next {
		if to.Target < 0 || w.stop[to.Target] == "" || b.Fixed || to.Label != to.M<<1|to.X {
			here = append(here, e)
		}
	}
	return here
}

// resumed selects the block behind a call the runtime made and checked. That
// leaves all of CpuState but S exact, so it can hand back the others alike.
func (w *writer) resumed(i int, f *facts) {
	b := &w.Blocks[i]
	here := w.continues(b)
	if len(here) == 1 {
		w.rejoin(i, here[0], f) // the runtime compared the widths
		return
	}
	other := fmt.Sprintf("0x%05x", b.Next[0].resume())
	if !b.Fixed {
		other = fmt.Sprintf("0x%05x | (cpu->m_flag << 1 | cpu->x_flag) << 16", resume(b.Next[0].PC, 0, b.Next[0].Twin))
	}
	if len(here) > 0 {
		w.line("switch (cpu->m_flag << 1 | cpu->x_flag) {")
		for _, e := range here {
			w.line("case %d:", b.Next[e].M<<1|b.Next[e].X)
			w.rejoin(i, e, f)
		}
		w.line("}")
	}
	w.line("cpu->S = (uint16)(%s - ram - %d);", w.frame, f.depth)
	w.line("return %s;", other)
}

// rejoin continues in this body behind anything that left all of its state in
// CpuState and was checked since.
func (w *writer) rejoin(i, e int, f *facts) {
	to := w.Blocks[i].Next[e]
	if to.Target >= 0 {
		w.usesDB, w.usesD = true, true
		w.line("db = cpu->DB; d = cpu->D;")
	}
	w.follow(i, e, f.depth, to.M, to.X, 0, sAll, int8(to.M<<1|to.X))
}

func (t *Table) index() string {
	r := "x"
	if t.UseY {
		r = "y"
	}
	switch t.Divisor {
	case 1:
		return r
	case 2:
		return "(" + r + " >> 1)"
	}
	return fmt.Sprintf("(%s / %du)", r, t.Divisor)
}

func (w *writer) tableName(i int) string {
	return fmt.Sprintf("%s_table%d", w.symbol(), i)
}

// A strict majority of at most 255 slots share one open target, so the
// dense list of closed targets never needs either reserved selector.
const (
	tableOpenSlot     = 254
	tableFallbackSlot = 255
)

// compactTable gives each distinct closed target one body/site pair.
// The open target and ordinary dispatch have distinct out-of-range tags.
// Bounds checking must precede any lookup, including a hole in the table.
func (c *call) compactTable(t *Table) ([]*routine, []uint8) {
	var targets []*routine
	slots := make([]uint8, len(t.Entries))
	for j, address := range t.Entries {
		callee := c.targets[j]
		switch {
		case callee != nil:
			slot := slices.Index(targets, callee)
			if slot < 0 {
				slot = len(targets)
				targets = append(targets, callee)
			}
			slots[j] = uint8(slot)
		case address == c.target.Key.Address:
			slots[j] = tableOpenSlot
		default:
			slots[j] = tableFallbackSlot
		}
	}
	return targets, slots
}

// tableCall enters closed targets as C functions. The light activation
// checks its own return. All routes share the same continuation.
func (w *writer) tableCall(i int, f *facts, c *call, m, x uint8) {
	b := &w.Blocks[i]
	all := c.direct(b.Table)
	w.commit(i, f.depth, m, x)
	some, writesDB, writesD, exits := false, false, false, map[[2]uint8]bool{}
	for _, t := range c.targets {
		if t == nil {
			continue
		}
		some = true
		writesDB, writesD = writesDB || t.writesDB, writesD || t.writesD
		maps.Copy(exits, t.exits)
	}
	w.line("{")
	index, targets := b.Table.index(), c.targets
	var behind string
	if c.target != nil && some {
		name := w.tableName(i)
		compact, slots := c.compactTable(b.Table)
		fmt.Fprintf(&w.sites, "static const uint8 %s_choices[] = {", name)
		for _, slot := range slots {
			fmt.Fprintf(&w.sites, "%d,", slot)
		}
		fmt.Fprintln(&w.sites, "};")
		fmt.Fprintf(&w.sites, "static const SrPromotedOpen %s_open = {&%s_entry, 0x%08xu};\n",
			name, c.target.symbol(), siteFlags(0, *c.op.SourcePC, c.target.Key.Address, false))
		behind = w.behind(name+"_open", f, b)
		w.line("const unsigned choice = %s < %du ? %s_choices[%s] : %du;", index, len(slots), name, index, tableFallbackSlot)
		w.line("if (choice == %du) {", tableOpenSlot)
		w.left(i, fmt.Sprintf("sr_promoted_call_open(cpu, sp - %d, &%s)", f.depth, behind))
		w.line("} else {")
		index, targets = "choice", compact
	}
	if some {
		w.directTable(i, f, c, targets, index)
	}
	if !all {
		if some {
			// Bodies called as C functions leave S at some depth of their own.
			w.line("cpu->S = (uint16)(sp - ram - %d);", f.depth)
			w.line("} else {")
		}
		w.position(i)
		w.line("const int left = %s;", w.table(b.last().PC, ""))
		w.line("if (left >= 0) return sr_promoted_abandon(left);")
	}
	if some {
		w.line("}")
	}
	if !all {
		if behind == "" {
			behind = w.behind("", f, b)
		}
		w.left(i, fmt.Sprintf("sr_promoted_check(cpu, sp - %d, &%s)", f.depth, behind))
		if c.target != nil && some {
			w.line("}")
		}
		w.line("}")
		w.resumed(i, f)
		return
	}
	w.line("}")
	w.exitsTo(b.Next, exits, func(e int) {
		to := b.Next[e]
		w.bases(f, writesDB, writesD, 0, m, to)
		w.follow(i, e, f.depth, to.M, to.X, 0, sAll, int8(to.M<<1|to.X))
	})
}

func (w *writer) directTable(i int, f *facts, c *call, targets []*routine, index string) {
	b := &w.Blocks[i]
	name := w.tableName(i)
	var bodies, sites strings.Builder
	for _, t := range targets {
		if t == nil {
			bodies.WriteString("    0,\n")
			sites.WriteString("    {0, 0u},\n")
			continue
		}
		fmt.Fprintf(&bodies, "    %s,\n", t.symbol())
		fmt.Fprintf(&sites, "    {%s, 0x%08xu},\n", t.Name, siteFlags(siteWidths(b), *c.op.SourcePC, b.PC, false))
	}
	for _, to := range b.Next {
		w.hand(to.resume())
	}
	fmt.Fprintf(&w.sites, "static const SrPromotedBody %s[] = {\n%s};\n", name, bodies.String())
	fmt.Fprintf(&w.sites, "static const SrPromotedSite %s_sites[] = {\n%s};\n", name, sites.String())
	guard := fmt.Sprintf("%s[%s]", name, index)
	if !c.direct(b.Table) {
		w.line("const SrPromotedBody body = %s < %du ? %s : 0;", index, len(targets), guard)
		w.line("if (body) {")
	} else {
		w.line("const SrPromotedBody body = %s;", guard)
		w.line("{")
	}
	// The index can change in the callee. Its site is chosen before that.
	w.line("const SrPromotedSite *const site = &%s_sites[%s];", name, index)
	pushed, bytes := w.returnAddress(*c, f.depth)
	for _, p := range pushed {
		w.line("%s", p)
	}
	w.line("const int stopped = body(cpu, sp - %d);", f.depth+bytes)
	w.line("if (SR_PROMOTED_UNLIKELY(stopped)) return sr_promoted_unwind(cpu, site, stopped, sp - %d);", f.depth)
}

package codegen

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestPackedTicketExecution(t *testing.T) {
	c := NewCompactCatalog()
	c.PackedTickets = true
	var calls strings.Builder
	for i := 0; i < 8; i++ {
		pc := uint32(0x123400 + i)
		if i > 3 {
			pc |= 0xc00000
		}
		op, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: ir.X, Delta: i + 1}})
		if !ok {
			t.Fatal("bad fixture")
		}
		fmt.Fprintf(&calls, "%s if (seen!=%du || checks!=%d || cpu->X!=%d) return 1;\n", c.CompactRun([]CompactRunOp{op}, &pc), pc, i+1, (i+1)*(i+2)/2)
	}
	files := map[string]string{"banks": calls.String()}
	h, _ := c.SourcesWithRunSites(nil, nil, files)
	if !strings.Contains(h, "PACKED_TICKETS 8\n") || strings.Count(files["banks"], "sr_compact_ticket(") != 8 {
		t.Fatal("tickets missing")
	}
	calls.WriteString("uint32 head_pc=0x44; ")
	p := uint32(0x1234ff)
	op, _ := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}})
	dynamic := strings.Replace(c.CompactRun([]CompactRunOp{op}, &p), "0x1234FFu", "head_pc", 1)
	unanchored := c.CompactRun([]CompactRunOp{op}, nil)
	files = map[string]string{"banks": calls.String() + dynamic + unanchored}
	c.SourcesWithRunSites(nil, nil, files)
	if !strings.HasSuffix(files["banks"], dynamic+unanchored) {
		t.Fatal("rewrote a dynamic or unanchored site")
	}
	program := `
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
static unsigned seen,checks;
#define cpu_trace_block(cpu,pc) (seen=(pc))
#define WatchdogCheck() (++checks)
#include "compact_v2.c"
int main(void) {
    CpuState state={0}, *cpu=&state;
    ` + calls.String() + dynamic + unanchored + `
    return !(seen==0x44 && checks==9 && cpu->X==38);
}
`
	compileLocality(t, c, program, true)
	compileLocality(t, c, "#define SNESRECOMP_COMPACT_TICKET_OFFSETS 1\n"+program, false)
}

func TestPackedNarrowAddressEncoding(t *testing.T) {
	for _, mode := range []uint32{0, 1, 2, 4, 5, 6} {
		for off := uint32(0); off <= 65535; off++ {
			var buf [3]byte
			p := appendAddress(buf[:0], off, mode)
			high := uint32(p[1] >> 3)
			if p[1]&128 != 0 {
				high = uint32(p[2])
			}
			if p[1]&7 != byte(mode) || high<<8|uint32(p[0]) != off || len(p) != 2+int(p[1]>>7) {
				t.Fatalf("offset=%#x mode=%d record=%v", off, mode, p)
			}
		}
	}
}

func TestPackedNarrowAddressExecution(t *testing.T) {
	for _, paired := range []bool{false, true} {
		c := NewCompactCatalog()
		c.PackedNarrow, c.PackedFamilies, c.PackedRunPairs = true, true, paired
		c.PackedLiterals = true
		x := ir.X
		val := ir.Value{ID: 1}
		var calls strings.Builder
		for i := 0; i < 36; i++ {
			offset := uint32([]int{0xff, 0xfff, 0x1000, 0x4321, 0xffff, 0x800}[i%6])
			seg := ir.SegRef{Kind: ir.AbsoluteBank, Offset: offset, Index: &x}
			if i%6 == 0 {
				seg.Kind = ir.Direct
			}
			read, ok := c.BuildCompactRunOp([]ir.Op{ir.Read{Seg: seg, Width: 1, Out: val}, ir.WriteReg{Reg: ir.A, Width: 1, Src: val}})
			if !ok {
				t.Fatal("read rejected")
			}
			write, ok := c.BuildCompactRunOp([]ir.Op{ir.ReadReg{Reg: ir.A, Out: val}, ir.Write{Seg: seg, Width: 1, Src: val}})
			if !ok {
				t.Fatal("write rejected")
			}
			pc := uint32(i)
			fmt.Fprintf(&calls, "direct=%d; offset=%d; %s\n", map[bool]int{true: 1}[seg.Kind == ir.Direct], offset, c.CompactRun([]CompactRunOp{read, write}, &pc))
		}
		// Even after all read/write pairs fuse, retain enough distinct
		// handlers to split the executor and run the slow path.
		var tail []CompactRunOp
		for _, reg := range []ir.Reg{ir.X, ir.Y} {
			op, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: reg, Delta: 1}})
			if !ok {
				t.Fatal("increment rejected")
			}
			tail = append(tail, op)
		}
		calls.WriteString(c.CompactRun(tail, nil))
		c.Sources(nil)
		before := c.PackedExecutor()
		// Without fusion, put one of the variable-length address handlers
		// itself in secondary code. With fusion, exercise a larger cutoff.
		c.PackedFastCount = 1
		want := []int{36, 36, 1, 1}
		if paired {
			c.PackedFastCount = 2
			want = []int{36, 1, 1}
		}
		c.PackedSecondaryCalls = true
		h, body := c.Sources(nil)
		after := c.PackedExecutor()
		if before == nil || !before.AutoSplit || !slices.Equal(before.HandlerUses, want) ||
			after == nil || !after.SecondaryCalls || after.PrimaryHandlers != c.PackedFastCount || !slices.Equal(after.HandlerUses, want) {
			t.Fatalf("inconsistent split (paired=%t): %+v -> %+v", paired, before, after)
		}
		if !strings.Contains(h, "PACKED_FAMILIES 2\n") || !strings.Contains(body, "const uint8 *_operand") {
			t.Fatal("no shared variable address")
		}
		compileLocality(t, c, `
#include <stdlib.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
#define cpu_trace_block(cpu,pc) ((void)0)
#define WatchdogCheck() ((void)0)
static unsigned offset,direct,count;
static void check(CpuState *c,uint8 bank,uint16 addr){
    uint32 sum=c->X+offset;
    uint32 want=direct?(uint16)(c->D+sum):(((uint32)c->DB<<16)+sum)&0xffffff;
    if ((((uint32)bank<<16)|addr)!=want) abort();
    count++;
}
uint8 cpu_read8(CpuState *c,uint8 bank,uint16 addr){check(c,bank,addr);c->X^=0xffff;c->DB^=0x80;return 42;}
void cpu_write8(CpuState *c,uint8 bank,uint16 addr,uint8 v){check(c,bank,addr);if (v!=42) abort();}
#include "compact_v2.c"
int main(void){
    CpuState state={0}, *cpu=&state;
    cpu->D=0xff80;cpu->DB=0xff;cpu->X=0xfffc;
    `+calls.String()+`
    return count!=72 || cpu->X!=0xfffd || cpu->Y!=1;
}
`, paired)
	}
}

func TestPackedNarrowHandlerIDs(t *testing.T) {
	for _, n := range []int{254, 509, 510} {
		for _, threaded := range []bool{false, true} {
			c := NewCompactCatalog()
			c.PackedNarrow = true
			if n != 509 {
				c.PackedFastCount = 1
			}
			c.PackedSecondaryCalls = threaded
			var ops []CompactRunOp
			var expected uint16
			for i := 0; i < n; i++ {
				ops = append(ops, CompactRunOp{key: fmt.Sprintf("op%04d", i), body: fmt.Sprintf("cpu->X = (uint16)(cpu->X * 33u + %du);", i)})
				expected = expected*33 + uint16(i)
			}
			call := c.CompactRun(ops, nil)
			_, src := c.Sources(nil)
			if strings.Contains(src, "255u + *code++") != (n <= 509) {
				t.Fatalf("wrong extension at %d", n)
			}
			compileLocality(t, c, `
#include "snesrecomp/game/generated_support.h"
#include "compact_v2.c"
int main(void){
    CpuState state={0}, *cpu=&state;
    `+call+fmt.Sprintf(" return cpu->X!=%d; }\n", expected), threaded)
		}
	}
}

func TestPackedNarrowEdgeBounds(t *testing.T) {
	edge := func(dst int) CompactRunOp {
		return CompactRunOp{key: "branch", relative: true, args: []compactRunArg{{2, uint32(dst)}}}
	}
	for _, n := range []int{126, 127, 128} {
		ops := []CompactRunOp{edge(n + 1)}
		for range n {
			ops = append(ops, CompactRunOp{key: "nop"})
		}
		names := []string{"a"}
		runs := map[string]compactRun{"a": {ops: ops}}
		widths := map[string][]int{"branch": {2}}
		ids := map[string]uint32{"branch": 255, "nop": 2}
		narrowBranches(names, runs, ids, widths, spanTable{}, 1)
		if (widths["branch"][0] == 1) != (n < 128) {
			t.Fatalf("bad width at %d", n)
		}
		// A wide back edge in another record forces the shared handler wide.
		runs["b"] = compactRun{ops: append(ops[1:], edge(0))}
		widths["branch"][0] = 2
		narrowBranches(append(names, "b"), runs, ids, widths, spanTable{}, 1)
		if widths["branch"][0] != 2 {
			t.Fatalf("shared unsafe short encoding at %d", n)
		}
	}
}

func TestPackedNarrowConstantElision(t *testing.T) {
	op := CompactRunOp{addressMode: 1, args: []compactRunArg{{2, 0x5000}, {1, 4}}, body: "sr_packed_address(cpu, _operand0, _operand1);"}
	for _, w := range [][]int{{0, 0}, {0, 1}, {2, 0}, {2, 1}} {
		var src strings.Builder
		writeCompactRunStep(&src, op, w)
		data := appendRunStep(nil, op, w)
		if len(data) != w[0]+w[1] || strings.Contains(src.String(), "sr_packed_fixed_address(") != (len(data) < 3) {
			t.Fatalf("widths %v have inconsistent layout %x and decoder %s", w, data, src.String())
		}
	}
}

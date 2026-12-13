package upd77c25

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativePhaseContinuationFlags(t *testing.T) {
	var p Program
	p.Code[0] = aluWord(1, opAdd, false, 0, 0, false, 0, 0, true)
	p.Code[1] = aluWord(1, opXor, false, 0, 0, false, 0, 0, false)
	p.Code[2] = aluWord(1, opAdc, true, 0, 0, false, 0, 0, false)
	// Three copies of the same return. The first caller discards A's flags,
	// the second exposes them to the host, and the third consumes only carry.
	phase := nativePhase{nodes: []phaseNode{
		{state: phaseState{pc: 0}, edges: []int{1}},
		{state: phaseState{pc: 1}, edges: []int{2}},
		{state: phaseState{pc: 3}},
		{state: phaseState{pc: 0}, edges: []int{2}},
		{state: phaseState{pc: 0}, edges: []int{5}},
		{state: phaseState{pc: 2}, edges: []int{1}},
		{state: phaseState{pc: 0}, edges: []int{7}},
		{state: phaseState{pc: 1}, normalize: true, edges: []int{1, 2}},
		{state: phaseState{pc: 3}, edges: []int{1, 5}},
	}}
	const all = flagAll | flagAll<<6
	got := phase.liveFlags(&p, false)
	for i, want := range []uint16{flagAll << 6, all, all, all, flagC | (flagOv1|flagS1)<<6, flagAll << 6, all, all, flagAll<<6 | flagC} {
		if got[i] != want {
			t.Errorf("node %d: got %#x want %#x", i, got[i], want)
		}
	}
}

func TestInferWaitExit(t *testing.T) {
	p := &Program{}
	p.Code[0] = loadWord(0, 6)
	p.Code[1] = jumpWord(brJrqm, 1)
	p.Code[2] = aluWord(0, opNop, false, 0, 0, false, srcDr, 1, false)
	p.Code[3] = jumpWord(brJnova0, 5)
	p.Code[4] = loadWord(1, 2)
	p.Code[5] = jumpWord(brJrqm, 5)
	p.Code[6] = jumpWord(brJmp, 0)
	a := analyze(p)
	if phase, ok := provePhase(p, a, 1, -1, 5); !ok || len(phase.nodes) != 5 {
		t.Fatal("failed to infer unique wait")
	}
	for _, limit := range []int{0, 4, MaxNativePhaseNodes + 1} {
		if _, ok := provePhase(p, a, 1, -1, limit); ok {
			t.Errorf("accepted invalid budget %d", limit)
		}
	}
	p.Code[4] = jumpWord(brJrqm, 4)
	if _, ok := provePhase(p, analyze(p), 1, -1, 5); ok {
		t.Fatal("accepted two different host exits")
	}
}

func TestCarryOnlyEmission(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("requires C compiler")
	}
	var c strings.Builder
	c.WriteString(`#include <snesrecomp/dsp1_program.h>
int main(void) {
 static const uint16_t rhs[]={0,1,0x7fff,0x8000,0xfffe,0xffff};
 for (unsigned x=0;x<65536;x++) for(unsigned i=0;i<6;i++) for(unsigned cin=0;cin<2;cin++) {
  uint16_t trb=rhs[i];
  uint8_t fb=cin?SR_UPD77C25_FLAG_C:0;
`)
	for _, op := range []uint32{opAdd, opAdc, opSub, opSbb, opInc, opDec} {
		w := aluWord(1, op, false, 0, 0, false, 0, 0, false)
		c.WriteString("{ uint16_t a=x; uint8_t fa=0x3f;\n")
		emitAlu(&c, flagAll, w, 0, false)
		c.WriteString("uint16_t expected=a; uint8_t carry=fa & SR_UPD77C25_FLAG_C; a=x; fa=0x3f;\n")
		emitAlu(&c, flagC, w, 0, true)
		c.WriteString("if (a!=expected || fa!=carry) return 1; }\n")
	}
	c.WriteString("} return 0; }\n")
	if strings.Count(c.String(), "0x10000u") != 6 {
		t.Fatal("expected 6 carry-only expressions")
	}
	out := filepath.Join(t.TempDir(), "carry")
	build := exec.Command(cc, "-std=c11", "-O2", "-I../../runtime/include", "-x", "c", "-", "-o", out)
	build.Stdin = strings.NewReader(c.String())
	if msg, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building carry check: %v\n%s", err, msg)
	}
	if err := exec.Command(out).Run(); err != nil {
		t.Fatalf("carry or result mismatch: %v", err)
	}
}

// Every return goes to its own caller. The first outer stack write dies on
// all paths, but the first nested write survives when B's Z skips the call.
func TestPhaseLivenessAtHostWait(t *testing.T) {
	p := &Program{}
	p.Code[0] = loadWord(0, 6)
	p.Code[1] = jumpWord(brJrqm, 1)
	p.Code[2] = jumpWord(brCall, 0x10)
	p.Code[3] = jumpWord(brCall, 0x18)
	p.Code[4] = aluWord(1, opAdd, false, 0, 0, false, 0, 0, false)
	p.Code[5] = aluWord(1, opAnd, false, 0, 0, false, 1, 0xd, false)
	p.Code[6] = jumpWord(0x08a, 9)
	p.Code[7] = aluWord(1, opAdd, false, 1, 0, false, 1, 0xd, false)
	p.Code[8] = jumpWord(brJnova0, 7)
	p.Code[9] = loadWord(0, 6)
	p.Code[10] = jumpWord(brJrqm, 10)
	p.Code[11] = jumpWord(brJmp, 0)
	ret := aluWord(0, opNop, false, 0, 0, false, 0, 0, true)
	p.Code[0x10], p.Code[0x11] = jumpWord(brCall, 0x20), ret
	p.Code[0x18] = jumpWord(0x08e, 0x1a)
	p.Code[0x19], p.Code[0x1a] = jumpWord(brCall, 0x20), ret
	p.Code[0x20] = ret
	phase, ok := proveNativePhase(p, analyze(p), 1, 10)
	if !ok {
		t.Fatal("expected a closed phase")
	}
	stack, flags := phase.liveStack(p), phase.liveFlags(p, true)
	for i, n := range phase.nodes {
		w := p.Code[n.state.pc]
		if form(w) == formJump && branch(w) == brCall {
			if live := stack[i]&(1<<n.state.depth) != 0; live != (n.state.pc != 2) {
				t.Errorf("unexpected live slot at %#x", n.state.pc)
			}
		}
		if n.state.pc == 4 && flags[i] != flagAll<<6 {
			t.Errorf("normalization must only preserve B flags, got %#x", flags[i])
		}
	}
	var native strings.Builder
	phase.emit(&native, p, true)
	if strings.Contains(native.String(), "POP()") || strings.Count(native.String(), "s->stack[") != 3 {
		t.Fatal("expected three visible stack writes and no dynamic pops")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("requires C compiler")
	}
	generic, _ := Translate(p, p.image())
	test := generic + native.String() + `
#include <string.h>
int main(void) {
    for (unsigned x = 0; x <= 65535; ++x) for (unsigned i = 0; i < 8; ++i) {
        SrUpd77c25State a = {0}, b;
        a.pc = 1; a.dp = 0xfd; a.sp = i & 3;
        a.flag_a = 0x3f; a.flag_b = 0x33 | (i & 4); a.acc_a = x; a.k = 0x7eff;
        a.stack[0] = 7; a.stack[1] = 8; a.stack[2] = 9; a.stack[3] = 10;
        memcpy(&b, &a, sizeof a);
        RunWork(&a); NativePhase001(&b);
        if (a.stalled || a.pc != 10 || memcmp(&a, &b, sizeof a)) return 1;
    }
    return 0;
}
`
	out := filepath.Join(t.TempDir(), "phase")
	build := exec.Command(cc, "-std=c11", "-O2", "-I../../runtime/include", "-x", "c", "-", "-o", out)
	build.Stdin = strings.NewReader(test)
	if msg, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building phase check: %v\n%s", err, msg)
	}
	if err := exec.Command(out).Run(); err != nil {
		t.Fatalf("optimized phase differs from the generic chip: %v", err)
	}
}

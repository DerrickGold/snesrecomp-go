package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

func TestScriptCallSelection(t *testing.T) {
	pc, alias := uint32(0x018211), uint32(0x818211)
	base, other := uint16(0), uint16(2)
	site := ir.Call{SourcePC: &pc, TableBase: &base, Indirect: true}
	ctx := NewContext()
	c := NewCompactCatalog()
	ctx.Compact, ctx.StripEntryNames = c, true
	check := func(call ir.Call, selected bool) {
		t.Helper()
		lines, err := EmitOperation(ctx, call)
		if err != nil || strings.Contains(strings.Join(lines, "\n"), "sr_compact_script_call_") != selected {
			t.Fatalf("selection=%t for %+v: %v %v", selected, call, lines, err)
		}
	}
	check(site, false)
	c.ScriptCallSites = map[uint32]bool{pc: true}
	for _, callbacks := range []bool{false, true} {
		c.Semantic.Callbacks = callbacks
		check(site, true)
		check(ir.Call{SourcePC: &alias, TableBase: &base, Indirect: true}, false)
		check(ir.Call{SourcePC: &pc, TableBase: &other, Indirect: true}, false)
		check(ir.Call{SourcePC: &pc, TableBase: &base, Indirect: true, EntryX: 1}, false)
		check(ir.Call{SourcePC: &pc, TableBase: &base, Indirect: true, EntryM: 1}, false)
	}
	ctx.StripEntryNames = false
	check(site, false)
	c.ThreadedCalls = true
	_, name := c.indexedExpr(site, "cpu", "_entry_s")
	_, source := c.Sources(map[string]bool{name: true})
	if !strings.Contains(source, "return sr_call_indexed_resolved(cpu, entry_s, jsr, 0x0000u);") {
		t.Fatal("script decline lost the resolved indexed driver")
	}
}

func TestScriptCallCallbackDependencies(t *testing.T) {
	for _, auto := range []bool{false, true} {
		c := NewCompactCatalog()
		pc, base := uint32(0x018211), uint16(0)
		c.AutoScriptCalls = auto
		c.ScriptCallSites = map[uint32]bool{pc: true}
		c.ThreadedCalls = true
		c.IndexedReturns = map[uint32][]*ir.ThreadedReturn{pc: {{
			Key:   ir.HandlerKey{Address: 0x019014},
			Nodes: []ir.CallbackNode{{Branch: &ir.CondBranch{Flag: ir.ZF, TakeIf: 1}}},
			RTS:   []uint32{0x019016}, Take: []int{1},
		}}}
		call := ir.Call{SourcePC: &pc, TableBase: &base, Indirect: true}
		body := [][]ir.Op{{ir.IncReg{Reg: ir.X, Delta: 1}}}
		state := ir.PlanRegionState([]ir.StateBlock{{Body: body}}, false)
		cb := c.CallbackHelper(&ir.CallbackLoop{State: state, Nodes: []ir.CallbackNode{{PC: pc, Body: body, Call: &call}}})
		// After sharing, the bank may only reference the outer callback.
		h, s := c.Sources(map[string]bool{cb: true})
		for _, prefix := range []string{"sr_compact_callback_", "sr_compact_script_call_", "sr_compact_indexed_return_"} {
			if !strings.Contains(h, prefix) || !strings.Contains(s, "NOINLINE int "+prefix) {
				t.Fatalf("lost dependency %s", prefix)
			}
		}
		if !strings.Contains(s, "return sr_call_indexed_guarded(cpu, entry_s, jsr, 0x0000u, sr_compact_indexed_return_") {
			t.Fatal("script decline bypassed the site-specific short return proof")
		}
		// A different bank with the same low PC must keep its own return
		// proof without pulling the script adapter in through a callback.
		other := pc + 0x10000
		c.IndexedReturns[other] = c.IndexedReturns[pc]
		call.SourcePC = &other
		cb = c.CallbackHelper(&ir.CallbackLoop{State: state, Nodes: []ir.CallbackNode{{PC: other, Body: body, Call: &call}}})
		h, s = c.Sources(map[string]bool{cb: true})
		if strings.Contains(h+s, "sr_compact_script_call_") || !strings.Contains(s, "sr_call_indexed_guarded(real, entry_s, 0x028211u, 0x0000u, sr_compact_indexed_return_") {
			t.Fatal("non-selected callback did not use its own guarded indexed path")
		}
	}
}

// Compile the adapter separately, as ports do. The script does not own the
// host activation even on non-local exit. The ordinary dispatcher does.
func TestScriptCallActivation(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	c := NewCompactCatalog()
	pc, base := uint32(0x018211), uint16(0)
	c.ScriptCallSites = map[uint32]bool{pc: true, pc + 3: true}
	op := ir.Call{SourcePC: &pc, TableBase: &base, Indirect: true}
	_, name := c.indexedExpr(op, "cpu", "_entry_s")
	pc += 3
	if _, second := c.indexedExpr(op, "cpu", "_entry_s"); second != name {
		t.Fatal("identical fallback drivers not shared")
	}
	h, s := c.Sources(map[string]bool{name: true})
	adapter := strings.ReplaceAll(`
#include <assert.h>
#include "snesrecomp/game/generated_support.h"
#include "compact_v2.h"
int g_recomp_stack_top;
static int called, declined, script, ordinary;
int sr_try_script_call(CpuState *cpu, uint16 entry, uint32 jsr) {
    assert(entry == 0x1fe && jsr == 0x018214 && cpu->S == 0x1fc);
    assert(g_recomp_stack_top == 4 && !called++ && !declined);
    return script;
}
int sr_call_indexed(CpuState *cpu, uint16 entry, uint32 jsr, uint16 base) {
    assert(entry == 0x1fe && jsr == 0x018214 && cpu->S == 0x1fc && base == 0);
    assert(g_recomp_stack_top == 4 && called == 1 && !declined++ && script == -2);
    if (ordinary >= 0) RecompStackPop();
    return ordinary;
}
int main(void) {
    CpuState cpu = {.S = 0x1fc};
    for (script = -2; script <= 1; ++script) {
        for (ordinary = -1; ordinary <= 1; ++ordinary) {
            called = declined = 0;
            g_recomp_stack_top = 4;
            int want = script == -2 ? ordinary : script;
            int result = SELECTOR(&cpu, 0x1fe, 0x018214);
            assert(result == want && called == 1 && declined == (script == -2));
            assert(g_recomp_stack_top == 4 - (want >= 0));
        }
    }
}
`, "SELECTOR", name)
	dir := t.TempDir()
	for file, body := range map[string]string{"compact_v2.h": h, "compact_v2.c": s, "adapter.c": adapter} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "test")
	cmd := exec.CommandContext(t.Context(), cc, "-std=c11", "-O2", "-I../../runtime/include",
		"-DSNESRECOMP_COMPACT_SHIPPING=1", "-DSNESRECOMP_MINIMAL_ACTIVATION_STACK=1", "-DSNESRECOMP_FAST_BUS=0",
		filepath.Join(dir, "compact_v2.c"), filepath.Join(dir, "adapter.c"), "-o", bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func TestAutoScriptCallSelection(t *testing.T) {
	pc, alias, invalid := uint32(0x028135), uint32(0x828135), uint32(0x1028135)
	zero, offset := uint16(0), uint16(2)
	call := ir.Call{SourcePC: &pc, Indirect: true, TableBase: &zero}
	c := NewCompactCatalog()
	if c.scriptCall(call) || (*CompactCatalog)(nil).scriptCall(call) {
		t.Fatal("script calls must be opt-in")
	}
	c.AutoScriptCalls = true
	if c.scriptCall(call) {
		t.Fatal("public hook ABI alone must not select a script site")
	}
	c.ScriptCallSites = map[uint32]bool{pc: true}
	if !c.scriptCall(call) {
		t.Fatal("missed a wide indexed JSR")
	}
	for name, change := range map[string]func(*ir.Call){
		"unknown source":   func(o *ir.Call) { o.SourcePC = nil },
		"truncated source": func(o *ir.Call) { o.SourcePC = &invalid },
		"direct":           func(o *ir.Call) { o.Indirect = false },
		"known target":     func(o *ir.Call) { o.Target = &alias },
		"long":             func(o *ir.Call) { o.Long = true },
		"unknown table":    func(o *ir.Call) { o.TableBase = nil },
		"other table":      func(o *ir.Call) { o.TableBase = &offset },
		"narrow A":         func(o *ir.Call) { o.EntryM = 1 },
		"narrow index":     func(o *ir.Call) { o.EntryX = 1 },
	} {
		o := call
		change(&o)
		if c.scriptCall(o) {
			t.Errorf("unexpected script candidate for %s", name)
		}
	}
	c.ScriptCallSites = map[uint32]bool{alias: true}
	if c.scriptCall(call) {
		t.Fatal("automatic selection widened an explicit site list to a bank alias")
	}
	call.SourcePC = &alias
	if !c.scriptCall(call) {
		t.Fatal("explicit script site lost")
	}
}

func TestAutoScriptCallEmission(t *testing.T) {
	ins := &cpu65816.Instruction{Address: 0x028135, Opcode: 0xfc, Length: 3, Mnemonic: "JSR", Mode: cpu65816.INDIRX}
	ops := lowering.Lower(ins, nil)
	call := ops[0].(ir.Call)
	for _, c := range []*CompactCatalog{NewCompactCatalog(), NewProfiledCompactCatalog(map[uint32]struct{}{})} {
		c.AutoScriptCalls = true
		c.ScriptCallSites = map[uint32]bool{ins.Address: true}
		ctx := NewContext()
		ctx.Compact, ctx.StripEntryNames = c, true
		// A packed run ends before the call. Likewise a native template
		// must leave the original PC available for the indexed helper.
		if c.PackBlock(ins.Address) {
			if _, ok := c.BuildCompactRunOp(ops); ok {
				t.Fatal("packed template consumed the indirect call")
			}
		}
		if _, ok := ctx.CompactInstruction(ops); ok {
			t.Fatal("shared template consumed the indirect call")
		}
		lines, err := EmitOperation(ctx, call)
		if err != nil || len(lines) == 0 || !strings.Contains(lines[0], "sr_compact_script_call_") ||
			!strings.Contains(lines[0], "(cpu, _entry_s, 0x028135u)") {
			t.Fatalf("automatic script boundary: %v %v", lines, err)
		}
		ctx.StripEntryNames = false
		lines, err = EmitOperation(ctx, call)
		if err != nil || strings.Contains(strings.Join(lines, "\n"), "sr_compact_script_call_") {
			t.Fatalf("unstripped call changed: %v %v", lines, err)
		}
	}
}

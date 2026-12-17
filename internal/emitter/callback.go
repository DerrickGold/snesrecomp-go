package emitter

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// The IR slice leaves the original graph in place. Check the final transfers
// as well, including all width landings, before adding a speculative entry.
// Scalar payloads have already been checked in the IR. Do not require
// one particular textual form here. Even a packed block can lower its
// last store as inline C. Hooks are excluded by the caller.
func callbackTransfers(catalog *codegen.CompactCatalog, f ir.RoutineFlow, i int, order []decoder.DecodeKey, body []string, blocked []bool) bool {
	b := f.Blocks[i]
	c := b.Exit.Call
	if c == nil {
		return !blocked[i] && ordinaryTransfers(f, i, order, body)
	}
	call := catalog.IndexedCallLines(*c)
	start := len(body) - len(b.Exit.Edges) - 3 - len(call)
	if start < 0 || !slices.Equal(body[start:start+len(call)], call) {
		return false
	}
	tail := body[start+len(call):]
	if tail[0] != "switch (((cpu->m_flag & 1) << 1) | (cpu->x_flag & 1)) { /* live post-call M/X */" ||
		!strings.HasPrefix(tail[len(tail)-2], "default: RecompStackPop(); return sr_missing_mx_variant_warn(") || tail[len(tail)-1] != "}" {
		return false
	}
	for _, e := range b.Exit.Edges {
		if !slices.Contains(tail[1:len(tail)-2], fmt.Sprintf("case %d: goto %s;", 2*e.M+e.X, label(order[e.Target]))) {
			return false
		}
	}
	return true
}

func emitCallbacks(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, barriers []bool, hooked func(decoder.DecodeKey) bool) bool {
	added := false
nextPlan:
	for _, p := range f.CallbackLoops() {
		for _, i := range p.Members {
			// An indirect call is itself a state barrier. Check its original
			// instructions for hooks independently of the transfer proof.
			if hooked(order[i]) || !callbackTransfers(c, f, i, order, lines[order[i]], barriers) {
				continue nextPlan
			}
		}
		name := c.CallbackHelper(&p)
		if name == "" {
			continue
		}
		key := order[p.Root]
		var guard strings.Builder
		fmt.Fprintf(&guard, "{ int _cb = %s(cpu, _entry_s);\n      if (_cb >= 0) return (RecompReturn)_cb;", name)
		for slot, dst := range p.Exits {
			fmt.Fprintf(&guard, "\n      if (_cb == %d) { goto %s; }", -2-slot, label(order[dst]))
			barriers[dst] = true
		}
		guard.WriteString("\n    }")
		lines[key] = append([]string{guard.String()}, lines[key]...)
		barriers[p.Root] = true
		added = true
		c.NoteSemantic("CALLBACK_LOOP", key.PC)
		if p.Forwarded > 0 {
			c.NoteSemantic("CALLBACK_FORWARD", key.PC)
		}
		for _, i := range p.Members {
			kind := "CALLBACK_NATIVE"
			if c.PackBlock(order[i].PC) {
				kind = "CALLBACK_PACKABLE"
			}
			c.NoteSemantic(kind, order[i].PC)
		}
	}
	return added
}

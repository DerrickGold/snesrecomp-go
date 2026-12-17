package codegen

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Only a wide JSR ($0000,X) retains the caller and cursor contract. The
// automatic selector and explicit contracts both supply exact source PCs.
// An empty selection always uses the normal indexed driver. The generated
// script still checks the full site, target and live state.
func (c *CompactCatalog) scriptCall(op ir.Call) bool {
	if c == nil || op.SourcePC == nil || *op.SourcePC > 0xffffff || op.Target != nil ||
		!op.Indirect || op.Long || op.TableBase == nil || *op.TableBase != 0 ||
		op.EntryM != 0 || op.EntryX != 0 {
		return false
	}
	return c.ScriptCallSites[*op.SourcePC]
}

// Both regular call sites and shared callback loops enter before any stack
// mutation. The ordinary driver already pops the caller on non-local exits.
// A script that takes ownership instead leaves this one pop to its caller.
func (c *CompactCatalog) indexedExpr(op ir.Call, cpu, entry string) (string, string) {
	site := fmt.Sprintf("0x%06xu", *op.SourcePC&0xffffff)
	if !c.scriptCall(op) {
		return c.indexedFallback(op, cpu, entry, site)
	}
	fallback, guard := c.indexedFallback(op, "cpu", "entry_s", "jsr")
	var requires []string
	if guard != "" {
		requires = append(requires, guard)
	}
	// The adapter includes script_calls.h in one translation unit. Sharing
	// the site parameter keeps one helper per distinct fallback guard.
	body := `    extern int sr_try_script_call(CpuState *, uint16, uint32);
    int result = sr_try_script_call(cpu, entry_s, jsr);
    if (result == -2) return ` + fallback + `;
    if (result >= 0) RecompStackPop();
    return result;`
	name := c.helper("script_call", "int", "CpuState *cpu, uint16 entry_s, uint32 jsr", body, requires...)
	return fmt.Sprintf("%s(%s, %s, %s)", name, cpu, entry, site), name
}

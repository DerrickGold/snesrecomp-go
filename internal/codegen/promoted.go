package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// PromotedCall names the ordinary call site of a direct JSR or JSL inside a
// promoted body.
func (context *Context) PromotedCall(op *ir.Call) string {
	address := *op.Target & 0xffffff
	base := context.Names[address]
	if base == "" {
		base = fmt.Sprintf("bank_%02X_%04X", byte(address>>16), uint16(address))
	}
	packed := *op.SourcePC & 0xffff
	if !context.StripEntryNames {
		// The diagnostics of an ordinary build name the whole PC and the
		// widths the call was decoded at.
		packed = *op.SourcePC&0xffffff | uint32(op.EntryM&1)<<24 | uint32(op.EntryX&1)<<25
	}
	if op.Long {
		packed |= 1 << 26
	}
	site := compactCallSite{context.callRoute(context.Promoted, address, base), packed}
	symbol := compactSymbol("callsite", fmt.Sprintf("%s:%08x", site.route, site.packed))
	context.Promoted.mu.Lock()
	context.Promoted.callSites[symbol] = site
	context.Promoted.mu.Unlock()
	return symbol
}

// PromotedRecords writes the call sites and dispatch tables of promoted
// bodies, for output that has no compact helpers to keep them with.
func (catalog *CompactCatalog) PromotedRecords(registry []DispatchRow) (declarations, definitions string) {
	var h, c strings.Builder
	catalog.writeCompactRoutes(&h, &c, nil, registry)
	catalog.writeCompactCallSites(&h, &c, nil)
	catalog.writeCompactDispatches(&h, &c, nil)
	return h.String(), c.String()
}

// TrapsCall reports a direct call whose target is outside the cartridge's
// code domain. The ordinary body warns there and never makes the call.
func (context *Context) TrapsCall(target uint32) bool {
	return invalidLoROMTarget(context, target&0xffffff)
}

// RouteVariant is the body a generated direct call at live widths m and x
// enters: the exact variant, or one proven equivalent to it.
func (context *Context) RouteVariant(address uint32, m, x uint8) ([2]uint8, bool) {
	return context.variantDispatchTarget(address, context.variantsAt(address), [2]uint8{m & 1, x & 1})
}

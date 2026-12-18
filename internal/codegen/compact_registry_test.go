package codegen

import (
	"strings"
	"testing"
)

func TestCompactRoutesBorrowOnlyIdenticalRegistrySlots(t *testing.T) {
	catalog := NewCompactCatalog()
	vector := [4]string{"f00", "", "f10", "f11"}
	route := compactRoute{address: 0x9ce380, slots: vector, missing: [4]string{"", "f01", "", ""}}
	catalog.routes["sr_borrowed"] = route
	route.slots[1] = "f11"
	catalog.routes["sr_private"] = route
	header, source := catalog.SourcesWithRegistry(nil, []DispatchRow{{Address: 0x1ce380, Slots: vector}})
	if !strings.Contains(header, "typedef SrCallRoute SrCompactRoute;") ||
		!strings.Contains(source, "sr_borrowed = {0x9ce380u, g_dispatch_table[0].variant, sr_borrowed_missing}") ||
		!strings.Contains(source, "sr_private = {0x9ce380u, sr_private_slots, NULL}") {
		t.Fatalf("unexpected compact route selection: %s\n%s", header, source)
	}
}

func TestCompactShippingRouteOmitsMissingNames(t *testing.T) {
	for _, shipping := range []bool{false, true} {
		context := NewContext()
		context.Compact = NewCompactCatalog()
		context.StripEntryNames = shipping
		context.ValidVariants[0x9ce380] = map[[2]uint8]struct{}{{1, 1}: {}}

		context.compactCallRoute(0x9ce380, "Missing")
		_, source := context.Compact.Sources(nil)
		if gotName := strings.Contains(source, `"Missing_M0X0"`); gotName == shipping {
			t.Fatalf("shipping=%t: unexpected missing variant name in:\n%s", shipping, source)
		}
		if !strings.Contains(source, "{NULL, NULL, NULL, Missing_M1X1}") ||
			!strings.Contains(source, "{0x9ce380u,") {
			t.Fatalf("shipping=%t: lost missing slots or target PC:\n%s", shipping, source)
		}
	}
}

func TestCompactDirectRouteNeedsAddressAndEverySlot(t *testing.T) {
	catalog := NewCompactCatalog()
	catalog.DirectRoutes = true
	slots := [4]string{"f00", "", "f10", "f11"}
	catalog.routes["exact"] = compactRoute{address: 0x9ce380, slots: slots}
	catalog.routes["alias"] = compactRoute{address: 0xbce380, slots: slots}
	extra := slots
	extra[1] = "f01"
	catalog.routes["extra"] = compactRoute{address: 0x9ce380, slots: extra}
	header, source := catalog.SourcesWithRegistry(nil, []DispatchRow{
		{Address: 0x1ce380, Slots: slots},
		{Address: 0x9ce380, Slots: slots},
		{Address: 0x9ce380, Slots: slots},
	})
	if !strings.Contains(header, "#define exact (g_dispatch_table[1])") ||
		!strings.Contains(header, "sr_call_row(") ||
		!strings.Contains(source, "alias = {0xbce380u, {f00, NULL, f10, f11}}") ||
		!strings.Contains(source, "extra = {0x9ce380u, {f00, f01, f10, f11}}") {
		t.Fatalf("unsafe direct routes: %s\\n%s", header, source)
	}
}

func TestSparseCompactRoutes(t *testing.T) {
	for _, direct := range []bool{true, false} {
		catalog := NewCompactCatalog()
		catalog.DirectRoutes = direct
		catalog.SparseDispatch = true
		slots := [4]string{"f00", "", "f10", "f10"}
		catalog.routes["exact"] = compactRoute{address: 0x123450, slots: slots}
		catalog.routes["alias"] = compactRoute{address: 0x923450, slots: slots}
		header, source := catalog.SourcesWithRegistry(nil, []DispatchRow{{Address: 0x123450, Slots: slots}})
		if strings.Contains(source, ".variant") {
			t.Fatal("borrowed a sparse vector as four dense slots")
		}
		if direct {
			if !strings.Contains(header, "#define exact (g_dispatch_table[0])") || !strings.Contains(source, "alias_slots[] = {f00, f10, f10}") || !strings.Contains(source, "alias = {0x923450u, 0xdu, alias_slots}") {
				t.Fatal("did not preserve direct route and sparse alias")
			}
		} else if !strings.Contains(source, "exact_slots[4] = {f00, NULL, f10, f10}") {
			t.Fatal("regular call requires all four slots")
		}
	}
}

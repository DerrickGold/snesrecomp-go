package script

import (
	"slices"
	"strings"
	"testing"
)

func TestAutomaticScriptSites(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8100, 0xa2, 0x11, 0x90, 0xfc, 0, 0, 0x60)
	f.add(0x8300, 0x20, 0, 0x90, 0x60)
	f.put(0x9011, 0x8300)
	if got := f.p.CallSites(f.image); !slices.Equal(got, []uint16{0x8103}) {
		t.Fatal(got)
	}
	// A bank can have evidence of scripts yet no lowerable handler.
	d, h, err := f.p.Discover(f.image, false)
	if err != nil || len(d.Candidates) != 1 || d.Roots != 0 || h != "" {
		t.Fatalf("expected clean decline: %+v %v", d, err)
	}
	i := f.p.Nodes[0x8103]
	reject := func() {
		t.Helper()
		if len(f.p.CallSites(f.image)) != 0 {
			t.Fatal("accepted unsupported call")
		}
	}
	i.X = 1
	reject()
	i.X = 0
	i.M = 1
	reject()
	i.M = 0
	i.DispatchTerminal = true
	reject()
	i.DispatchTerminal = false
	i.DispatchEntries = []uint32{0x808300}
	reject()
	i.DispatchEntries = nil
	f.p.Entries[0x8103] = []string{"opaque"}
	reject()
	delete(f.p.Entries, 0x8103)
	f.image[0x104] = 1
	reject()
}

func TestAutomaticHintsNeverBypassConditionalEntry(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8100, 0xa2, 0x01, 0x90, 0xfc, 0, 0, 0x60)
	f.add(0x8300, 0xe8, 0xe8, 0x7c, 0, 0)
	f.add(0x8400, 0xe6, 0x35, 0x60)
	f.put(0x9001, 0x8300, 0x8400)
	d, h, err := f.p.Discover(f.image, false)
	if err != nil || len(d.Opaque) != 0 || len(d.Heads) != 2 || strings.Contains(h, "sr_script_resume_next") {
		t.Fatalf("fully decoded path: %+v %v", d, err)
	}
	// The wrapped body is the only evidence for the continuation.
	f.p.Entries[0x8300] = []string{"hle_func_if:Pick:Ready:source"}
	d, h, err = f.p.Discover(f.image, false)
	if err != nil || !slices.Equal(d.Opaque, []string{"8300"}) || !slices.Equal(d.Heads, []string{"8400"}) || !strings.Contains(h, "sr_script_resume_next") || strings.Contains(h, "h8300_8300:") {
		t.Fatalf("opaque root: %+v %v", d, err)
	}
	f.p.Entries[0x8400] = []string{"opaque"}
	d, h, err = f.p.Discover(f.image, false)
	if err != nil || h != "" || d.Roots != 0 {
		t.Fatalf("opaque continuation: %+v %v", d, err)
	}
}

func TestAutomaticBindingsBeyondRoots(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8200, 0xa2, 0, 0x92, 0xfc, 0, 0, 0x60)
	// PHX; LDY 2,X; TYX; JSR (2,X); PLX; INX twice; JMP (4,X).
	f.add(0x8800, 0xda, 0xbc, 2, 0, 0xbb, 0xfc, 2, 0, 0xfa, 0xe8, 0xe8, 0x7c, 4, 0)
	for _, pc := range []uint16{0x8900, 0x8920, 0x8940, 0x8960} {
		f.add(pc, 0x60)
		f.p.Entries[pc] = []string{"hle_func_if:Draw:Ready:source"}
	}
	f.put(0x9102, 0x8900)
	for j := uint16(0); j < 14; j++ {
		dst := 0xa000 + j*8
		switch j {
		case 0:
			dst = 0x8920
		case 1:
			f.add(dst, 0x4c, 0x40, 0x89)
		default:
			f.add(dst, 0xe6, byte(j), 0x60)
		}
		f.put(0x9200+16*j, 0x8800, 0x9100, 0, dst)
	}
	d, render, err := f.p.PlanAutomatic(f.image, false)
	if err != nil || render == nil || len(d.Opaque) != 0 ||
		!slices.Equal(d.BindingCandidates, []uint16{0x8900, 0x8920, 0x8940}) {
		t.Fatalf("expected indexed child, indexed tail and direct tail only: %+v, %v", d, err)
	}
	// Neither reaching the hook nor binding its row admits any new root.
	rows := map[uint16]uint32{}
	for pc := range f.p.Entries {
		rows[pc] = uint32(pc)
	}
	for j, pc := range d.BindingCandidates {
		rows[pc] |= uint32(j+1) << 24
	}
	h, locality := render(rows)
	if locality == nil || !slices.Equal(locality.Public, []uint32{0x808900, 0x808920, 0x808940}) || len(locality.Continuations) == 0 || len(locality.Destinations) > locality.Slots || !slices.IsSorted(locality.Destinations) {
		t.Fatalf("unexpected locality of final public table: %+v", locality)
	}
	for _, reader := range locality.Readers {
		if !strings.Contains(h, reader+"(") {
			t.Fatalf("missing reader %s", reader)
		}
	}
	if strings.Count(h, "static const SrScriptRoute slots[") != 1 ||
		!strings.Contains(h, "sr_script_child_routed(") || !strings.Contains(h, "sr_script_bindings,3u,true}") ||
		strings.Contains(h, "Draw") || strings.Contains(h, "h8900_8900:") || strings.Contains(h, "0x00808960u") {
		t.Fatalf("expected one checked routing table shared across depths: %+v", d)
	}
	delete(rows, 0x8800)
	if incomplete, stale := render(rows); stale != nil || strings.Contains(incomplete, "sr_script_child_routed(") ||
		!strings.Contains(incomplete, "sr_script_child(") {
		t.Fatal("missing wide registry row must retain ordinary nested dispatch")
	}
}

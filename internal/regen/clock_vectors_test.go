package regen

import (
	"reflect"
	"slices"
	"testing"
)

func checkClockVectors(t *testing.T, pcs []uint32, modes []int) *clockVectors {
	t.Helper()
	wantPC, wantModes := slices.Clone(pcs), slices.Clone(modes)
	v := packClockVectors(pcs, modes)
	if v == nil || len(v.tags) != len(pcs) || len(v.ids) == 0 || v.ids[0] != 0 ||
		len(v.ids) > 4096 || len(v.buckets) != 256 {
		t.Fatalf("bad vector layout for %d PCs", len(pcs))
	}
	if !slices.Equal(pcs, wantPC) || !slices.Equal(modes, wantModes) {
		t.Fatal("packing mutated inputs")
	}
	used := make([]bool, len(v.ids))
	for i, pc := range pcs {
		slot := int(v.tags[i])
		if slot >= 128 {
			slot += 128 * int(v.buckets[((pc>>11)^(pc>>15))&255])
		}
		if slot == 0 || slot >= len(v.ids) || v.ids[slot] != modes[i] {
			t.Fatalf("PC %06X maps to slot %d, want original class %d", pc, slot, modes[i])
		}
		used[slot] = true
	}
	for i, id := range v.ids {
		if !used[i] && id != 0 {
			t.Fatalf("unused slot %d contains %d", i, id)
		}
	}
	if !reflect.DeepEqual(v, packClockVectors(pcs, modes)) {
		t.Fatal("packing depends on map iteration order")
	}
	return v
}

func TestPackClockVectorsGlobal(t *testing.T) {
	pcs := []uint32{0, 1, 2, 3, 4, 0xffffff}
	modes := []int{9001, 6, 7, 6, 7, 7}
	v := checkClockVectors(t, pcs, modes)
	if !slices.Equal(v.ids, []int{0, 7, 6, 9001}) {
		t.Fatalf("unexpected frequency order %v", v.ids)
	}
}

func TestPackClockVectorsFull(t *testing.T) {
	// All counts tie. The first 127 PCs must get the direct tags, then
	// each group must fill a separate bucket, including the last tag 255.
	var pcs []uint32
	var modes []int
	add := func(pc uint32) {
		pcs = append(pcs, pc)
		modes = append(modes, (4096-len(pcs))*8191)
	}
	for i := range 127 {
		add(uint32(i))
	}
	for i := range 31 {
		for j := range 128 {
			add(uint32((i+1)<<11 | j))
		}
	}
	v := checkClockVectors(t, pcs, modes)
	if len(v.ids) != 4096 || v.tags[0] != 1 || v.tags[126] != 127 ||
		v.tags[127] != 255 || v.tags[254] != 128 {
		t.Fatal("failed to fill all global and local slots")
	}
	add(0xffffff)
	if packClockVectors(pcs, modes) != nil {
		t.Fatal("accepted 4096 classes in 4095 usable slots")
	}
}

func TestPackClockVectorsShareAndDuplicate(t *testing.T) {
	var pcs []uint32
	var modes []int
	add := func(base, lo, hi int) {
		for id := lo; id <= hi; id++ {
			pcs = append(pcs, uint32(base+id-lo))
			modes = append(modes, id)
		}
	}
	for i := range 3 {
		add(i*128, 1, 127)
	}
	add(1<<11, 128, 197)
	add(2<<11, 198, 267)
	add(3<<11, 128, 197)
	add(4<<11, 128, 132)
	add(4<<11+5, 198, 206)
	v := checkClockVectors(t, pcs, modes)
	// The third group can reuse the first bucket. The final group has
	// more shared classes with the second bucket, so five copies suffice.
	if len(v.ids) != 384 || !slices.Equal(v.buckets[1:5], []uint8{0, 1, 0, 1}) {
		t.Fatal("did not minimize the resulting union")
	}
	if slices.Index(v.ids[256:], 0) != 75 {
		t.Fatal("unexpected number of local slots")
	}
}

func TestPackClockVectorsRetryAndReject(t *testing.T) {
	var pcs []uint32
	var modes []int
	add := func(pc int) {
		pcs = append(pcs, uint32(pc))
		modes = append(modes, len(pcs))
	}
	for i := range 127 {
		add(i)
	}
	// Two groups of 65 disjoint classes never fit in a single bucket.
	// Three groups need a retry after the capacity lower bound of two.
	for i := range 32 {
		for j := range 65 {
			add((i+1)<<11 | j)
		}
		if i == 2 && len(checkClockVectors(t, pcs, modes).ids) != 512 {
			t.Fatal("expected three buckets after retry")
		}
	}
	if packClockVectors(pcs, modes) != nil {
		t.Fatal("accepted 32 disjoint groups requiring 32 buckets")
	}
	// 256 consecutive PCs in one group leave 129 local classes.
	for i := range 256 {
		pcs[i] = uint32(i)
	}
	if packClockVectors(pcs[:256], modes[:256]) != nil {
		t.Fatal("accepted overflowing group")
	}
}

func TestPackClockVectorsInvalid(t *testing.T) {
	for _, tc := range []struct {
		pcs   []uint32
		modes []int
	}{
		{nil, nil},
		{[]uint32{0}, nil},
		{[]uint32{9, 9}, []int{1, 2}},
		{[]uint32{9, 8}, []int{1, 2}},
		{[]uint32{0x1000000}, []int{1}},
		{[]uint32{0}, []int{0}},
		{[]uint32{0}, []int{-1}},
	} {
		if packClockVectors(tc.pcs, tc.modes) != nil {
			t.Fatalf("unexpected success for %+v", tc)
		}
	}
}

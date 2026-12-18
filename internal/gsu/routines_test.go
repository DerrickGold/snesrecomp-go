package gsu

import (
	"bytes"
	"slices"
	"testing"
)

func TestRoutines(t *testing.T) {
	image := make([]byte, 32768)
	// A counted loop around a LINK call, then STOP.
	copy(image, []byte{0xac, 4, 0x2f, 0x1d, 0x94, 0xff, 0x20, 0x80, 0x01, 0x3c, 0x01, 0x00, 0x01})
	// The callee advances R1 and returns through R11.
	copy(image[0x20:], []byte{0xd1, 0xd1, 0x9b, 0x01})
	p, err := Compile(image, []uint32{0x8000}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var before, after bytes.Buffer
	if err := p.Emit(&before); err != nil {
		t.Fatal(err)
	}
	routines := p.Routines()
	if err := p.Emit(&after); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before.Bytes(), after.Bytes()) {
		t.Fatal("the routine report changed the generated program")
	}
	if len(routines) != 2 {
		t.Fatalf("%d routines: %+v", len(routines), routines)
	}
	launch, call := routines[0], routines[1]
	if launch.Entry != 0x8000 || launch.Kind != "launch" || call.Entry != 0x8020 || call.Kind != "call" {
		t.Fatalf("entries %+v", routines)
	}
	// IBT, WITH, TO, LINK, IWT, slot, LOOP, slot, STOP. The loop runs from
	// the head after TO R13 through the LOOP slot.
	if launch.Instructions != 9 || launch.Loops != 1 || launch.LoopInstructions != 5 {
		t.Errorf("launch body %+v", launch)
	}
	if !slices.Equal(launch.Calls, []uint32{0x8020}) {
		t.Errorf("calls %x", launch.Calls)
	}
	// INC, INC, JMP R11 and its slot, also counted on the caller's path.
	if call.Instructions != 4 || call.PathMin != 4 || call.PathMax != 4 {
		t.Errorf("callee %+v", call)
	}
	if launch.PathMin != 13 || launch.PathMax != 13 {
		t.Errorf("launch path %d..%d", launch.PathMin, launch.PathMax)
	}
	for _, r := range routines {
		if r.Native > r.Instructions || r.CyclesPerInstruction <= 0 || r.InclusiveCycles <= 0 {
			t.Errorf("implausible %+v", r)
		}
	}
}

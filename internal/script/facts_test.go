package script

import (
	"strings"
	"testing"
)

func TestScriptIndexProof(t *testing.T) {
	p, image, cfg := linkedScriptFixture(t)
	q, err := p.plan(image, cfg)
	if err != nil {
		t.Fatal(err)
	}
	root := q.layers[0].blocks[0x8800]
	inputs := q.inputs()
	facts := q.prove(root, inputs[0x8800])
	if len(facts[0x8801]) != 2 || len(facts[0x880d]) != 0 {
		t.Fatalf("a stack pull must kill the input fact: %v", facts)
	}
	if s := q.closedJump(root.ops[0x880d].i, facts[0x880d], root.cursors[0x880d], q.layers[0].blocks); s != "" {
		t.Fatal("skipped live PLX check")
	}
	// Planning is not a proof. An obsolete data-bank word must not
	// survive as a constant in the emitted expression.
	root.loads[0x8801][0x9000] ^= 1
	if len(q.prove(root, inputs[0x8800])[0x8801]) != 0 {
		t.Fatal("folded an unverified data-bank word")
	}
	// A register copy survives a temporary change of X. Changing one arm
	// to load an arbitrary pointer must open the tail again.
	copy(image[0x800:], []byte{0x9b, 0xa6, 0x44, 0xbb, 0xe8, 0xe8, 0x7c, 0, 0})
	for _, pc := range []uint16{0x8800, 0x8801, 0x8803, 0x8804, 0x8805, 0x8806} {
		p.Nodes[pc] = q.decode(pc, 0)
	}
	for _, x := range []int{0x1002, 0x1022} {
		copy(image[x:], []byte{0, 0x8a})
	}
	q, err = p.plan(image, cfg)
	if err != nil {
		t.Fatal(err)
	}
	root = q.layers[0].blocks[0x8800]
	inputs = q.inputs()
	facts = q.prove(root, inputs[0x8800])
	indices := facts[0x8806]
	if len(indices) != 2 || !indices[0x9002] || !indices[0x9022] {
		t.Fatalf("unexpected tail facts %v", indices)
	}
	jump := q.closedJump(root.ops[0x8806].i, indices, root.cursors[0x8806], q.layers[0].blocks)
	if strings.Contains(jump, "if(") || !strings.Contains(jump, "goto h8a00_8a00;") {
		t.Fatalf("did not fold shared exit: %s", jump)
	}
	delete(root.cursors[0x8806], 0x9002)
	if q.closedJump(root.ops[0x8806].i, indices, root.cursors[0x8806], q.layers[0].blocks) != "" {
		t.Fatal("linked an unproven incoming edge")
	}
	image[0x803] = 0xea
	p.Nodes[0x8803] = q.decode(0x8803, 0)
	q, err = p.plan(image, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.prove(q.layers[0].blocks[0x8800], q.inputs()[0x8800])[0x8806]) != 0 {
		t.Fatal("assumed a WRAM load was constant")
	}
}

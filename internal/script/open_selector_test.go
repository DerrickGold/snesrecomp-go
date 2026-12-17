package script

import (
	"strings"
	"testing"
)

func TestAutomaticPublicCursorWord(t *testing.T) {
	p, image, cfg := linkedScriptFixture(t)
	cfg.Automatic = true
	p.Entries[0x8a00] = []string{"hle_func_if:Custom:Ready:source"}
	q, err := p.plan(image, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// PLX can be redirected. Only a live X match on a complete, immutable
	// word may skip the read. Include stale and bank-wrapping hints.
	b := q.layers[0].blocks[0x8800]
	slots := b.cursors[0x880d]
	if slots[0x9004] != 0x8a00 {
		t.Fatalf("missing public cursor: %v", slots)
	}
	slots[0x0010], slots[0xffff], slots[0x9014] = 0x8a00, 0x8a00, 0x8a00
	h := q.render()
	for _, want := range []string{
		"if (x==0x9004u) {target=0x8a00u;site=0x80880du;goto slow;}",
		"target=cpu_read16_bank_wrap(cpu,cpu->PB,(uint16)(x+0u));",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, bad := range []string{"h8a00_8a00:", "if (x==0x0010u) {target=", "if (x==0xffffu) {target=", "if (x==0x9014u) {target="} {
		if strings.Contains(h, bad) {
			t.Errorf("bypassed live dispatch: %s", bad)
		}
	}
}

func TestAutomaticOpenSelectorsRetainSiteSets(t *testing.T) {
	p, image, cfg := linkedScriptFixture(t)
	cfg.Automatic = true
	p.Entries[0x8500] = []string{"hle_func_if:Custom:Ready:source"}
	q, err := p.plan(image, cfg)
	if err != nil {
		t.Fatal(err)
	}
	body := q.layers[0].blocks
	for _, pc := range []uint16{0x8200, 0x8300} {
		body[pc] = &block{head: pc, ops: map[uint16]step{
			pc:     {i: &instruction{Address: 0x800000 | uint32(pc), Opcode: 0xea, Mnemonic: foldedAdvance}, code: "x+=2;", next: pc + 1},
			pc + 1: {i: &instruction{Address: 0x800001 + uint32(pc), Opcode: 0x7c, Mnemonic: "JMP"}, next: pc + 4},
		}}
	}
	body[0x8400] = &block{head: 0x8400, ops: map[uint16]step{
		0x8400: {i: &instruction{Address: 0x808400, Opcode: 0x4c, Mnemonic: "JMP", Operand: 0x8500}, next: 0x8403},
	}}
	const terminal = "if(target==0x8400u)goto h8400_8400;\n"
	const first = "if(target==0x8200u)goto h8200_8200;\n"
	const second = "if(target==0x8300u)goto h8300_8300;\n"
	h := q.render()
	if strings.Count(h, "goto sc_open_0;") != 2 || strings.Count(h, "sc_open_0:;\n"+terminal+"goto slow;") != 1 {
		t.Error("short tails must share only their terminal selector")
	}
	if !strings.Contains(h, "sc_open_1:;\n"+first+second+terminal+"goto slow;") {
		t.Error("callback selector must still accept short tails")
	}
	// A site's own large fanout precedes its general open transfers.
	b := body[0x8800]
	for x := uint16(0x9200); x < 0x9222; x += 2 {
		b.cursors[0x880d][x] = 0x8300
	}
	b.edges[0x880d] = map[uint16]bool{0x8300: true}
	if got := q.openSelector(b, 0x880d, 0); got != second+first+second+terminal {
		t.Fatalf("changed site priority: %q", got)
	}
}

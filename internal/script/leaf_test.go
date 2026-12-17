package script

import (
	"strings"
	"testing"
)

func TestNestedLeafGate(t *testing.T) {
	p, image, cfg := linkedScriptFixture(t)
	p.Entries[0x8900] = []string{"hle_func_if:Counter:Admit:source"}
	p.Entries[0x8a00] = []string{"hle_func_if:Opaque:Check:source"}
	cfg.ReturnLeaves = []string{"Counter"}
	cfg.Leaves = []string{"Opaque"}
	src, err := p.Generate(image, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"case 0x8900:return sr_script_leaf_rts(cpu,target,Admit,Counter)==-1 ? -3 : -2;",
		"case 0x8a00:return nested ? -2 : sr_script_hle(cpu,target,jsr,entry_s,Check,Opaque);",
		"if(sr_sc_leaf(cpu,address,entry_s,jsr,1)==-3)return -3;",
		"sr_sc_leaf(cpu,address,entry_s,jsr,0);if(ret!=-2)return ret==-3&&!stable ? -1 : ret;",
	} {
		if strings.Count(src, want) != 1 {
			t.Fatalf("missing or duplicated leaf gate %q", want)
		}
	}
}

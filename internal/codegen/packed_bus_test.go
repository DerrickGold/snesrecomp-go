package codegen

import (
	"strings"
	"testing"
)

// Calls change the bank and memory used by the following operation. Exercise
// both pooled and ordinary handlers including the last byte of mirrored RAM.
func TestSharedPackedBus(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		c := NewCompactCatalog()
		c.PackedSecondaryCalls = true
		c.PackedFastCount = 2
		load := CompactRunOp{key: "A", body: `cpu->A = cpu_read16(cpu, cpu->DB, cpu->X);
cpu->Y = cpu_read8(cpu, cpu->DB, cpu->X);`}
		store := CompactRunOp{key: "B", body: `cpu_write16(cpu, cpu->DB, cpu->X, cpu->A);
cpu_write8(cpu, cpu->DB, cpu->X, cpu->Y);`}
		pair := CompactRunOp{key: "C", pair: &[2]CompactRunOp{load, store}}
		marker := CompactRunOp{key: "D", body: "cpu->D++;"}
		other := CompactRunOp{key: "E", pair: &[2]CompactRunOp{load, store}}
		code := c.CompactRun([]CompactRunOp{pair, pair, other, other, marker}, nil)
		_, src := c.Sources(nil)
		for _, fn := range []string{"read8", "read16", "write8", "write16"} {
			if strings.Count(src, "sr_packed_"+fn+"(cpu,") != 2 || strings.Count(src, "cpu_"+fn+"(cpu,") != 1 {
				t.Fatalf("incorrect %s binding: %s", fn, src)
			}
		}
		if pair.pair[0].body != load.body || pair.pair[1].body != store.body {
			t.Fatal("canonical pair changed")
		}
		fixture := `
#undef SNESRECOMP_FAST_BUS
#define SNESRECOMP_FAST_BUS 2
#define SNESRECOMP_SHARED_BUS 1
#include <stdlib.h>
#include "snesrecomp/game/cpu.h"
static int events;
uint16 sr_bus_read16_fallback(CpuState *c,uint8 b,uint16 a) {
 if((events++%4)!=0||b!=0x80||a!=0x1fff)abort();
 c->DB=0x7e; return 0x9876;
}
uint8 (cpu_read8)(CpuState *c,uint8 b,uint16 a) {
 if((events++%4)!=1||b!=0x7e||a!=0x1fff)abort();
 c->X=0xffff;return 0xa5;
}
void (cpu_write16)(CpuState *c,uint8 b,uint16 a,uint16 v) {
 if((events++%4)!=2||b!=0x7e||a!=0xffff||v!=0x9876)abort();
 c->DB=0x40;
}
void (cpu_write8)(CpuState *c,uint8 b,uint16 a,uint8 v) {
 if((events++%4)!=3||b!=0x40||a!=0xffff||v!=0xa5)abort();
 c->DB=0x80;c->X=0x1fff;
}
#include "compact_v2.c"
int main(void) {
 static uint8 ram[8192];
 CpuState s={0}, *cpu=&s;
 cpu->ram=ram;cpu->DB=0x80;cpu->X=0x1ffe;
 ram[0x1ffe]=0x23;ram[0x1fff]=0x81;
 ` + code + `
 if(events || cpu->D!=1 || cpu->A!=0x8123 || cpu->Y!=0x23)abort();
 cpu->X++;
 ` + code + `
 return events!=16 || cpu->D!=2;
}`
		compileLocality(t, c, fixture, threaded)
		compileLocality(t, c, strings.Replace(fixture, "#define SNESRECOMP_SHARED_BUS 1", "", 1), threaded)
	}
}

func TestPackedBusIgnoresDistinctAccessContracts(t *testing.T) {
	ops := map[string]CompactRunOp{
		"one":  {body: "cpu_read16(cpu, 0, cpu->X);"},
		"at":   {body: "cpu_read16_at(cpu, 0, cpu->X, site);"},
		"wrap": {body: "cpu_read16_bank_wrap(cpu, 0, cpu->X);"},
		"dp":   {body: "cpu_read16_dp(cpu, cpu->X);"},
		"cold": {body: "cpu_read16(cpu, 0, cpu->Y);"},
	}
	var src strings.Builder
	if writeSharedPackedBus(&src, []string{"one", "at", "wrap", "dp"}, ops) != nil || src.Len() != 0 {
		t.Fatal("special bus ops or a cold handler incorrectly counted as a repeated ordinary read")
	}
}

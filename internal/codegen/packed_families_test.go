package codegen

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestPackedAddressFamilyExecution(t *testing.T) {
	for _, threaded := range []bool{true, false} {
		c := NewCompactCatalog()
		c.PackedFamilies = true
		c.PackedLiterals = true
		c.PackedSecondaryCalls = true
		c.PackedFastCount = 2
		v := ir.Value{ID: 1}
		x, y := ir.X, ir.Y
		var calls strings.Builder
		for _, w := range []int{1, 2} {
			for _, kind := range []ir.SegKind{ir.AbsoluteBank, ir.Direct} {
				for _, idx := range []*ir.Reg{nil, &x, &y} {
					seg := ir.SegRef{Kind: kind, Offset: 0xfe, Index: idx}
					var ops []CompactRunOp
					for _, raw := range [][]ir.Op{
						{ir.Read{Seg: seg, Width: w, Out: v}, ir.WriteReg{Reg: ir.A, Width: w, Src: v}},
						{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: seg, Width: w, Src: v}},
					} {
						op, ok := c.BuildCompactRunOp(raw)
						if !ok {
							t.Fatal(raw)
						}
						ops = append(ops, op)
					}
					mode := 0
					if kind == ir.AbsoluteBank {
						mode = 4
					}
					if idx == &x {
						mode++
					} else if idx == &y {
						mode += 2
					}
					fmt.Fprintf(&calls, "mode=%d; width=%d; %s\n", mode, w, c.CompactRun(ops, nil))
				}
			}
		}
		a, b := c.Sources(nil)
		if !strings.Contains(a, "PACKED_FAMILIES 20\n") || strings.Count(b, "sr_packed_address(") != 5 {
			t.Fatalf("unmerged address variants: %s", a)
		}
		compileLocality(t, c, `
#include <stdlib.h>
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"
static unsigned mode,width,n;
static void check(CpuState *c,uint8 bank,uint16 addr,unsigned size) {
  uint32 index=mode&1?c->X:mode&2?c->Y:0;
  uint32 expected=mode&4 ? (((uint32)c->DB<<16)+254+index)&0xffffff : (c->D+254+index)&65535;
  if (size!=width || (((unsigned)bank<<16)|addr)!=expected)abort();
  ++n;
}
uint8 cpu_read8(CpuState *c,uint8 b,uint16 a) {check(c,b,a,1); c->X^=0xffff;return 0x63;}
uint16 cpu_read16(CpuState *c,uint8 b,uint16 a) {check(c,b,a,2); c->DB^=0x7f;return 0x82af;}
void cpu_write8(CpuState *c,uint8 b,uint16 a,uint8 v){check(c,b,a,1);if(v!=0x63)abort();}
void cpu_write16(CpuState *c,uint8 b,uint16 a,uint16 v){check(c,b,a,2);if(v!=0x82af)abort();}
#include "compact_v2.c"
int main(void){
 CpuState state={0}, *cpu=&state;
 cpu->D=0xfffe;cpu->DB=0xff;cpu->X=0xfffd;cpu->Y=0xff04;
 `+calls.String()+`
 return n!=24;
}
`, threaded)
		// An explicit placement plan still protects the first N/2 templates
		// before grouping. Here the specialized variant has one static use.
		c.Placement = &PackedPlacement{}
		c.Sources(nil)
		if r := c.PackedExecutor(); r == nil || r.AutoSplit || !r.SecondaryCalls ||
			r.PrimaryHandlers != 2 || !slices.Equal(r.HandlerUses, []int{6, 6, 6, 5, 1}) {
			t.Fatalf("lost explicit placement policy: %+v", r)
		}
	}
}

package regen

import (
	"fmt"
	"strings"
	"testing"
)

func TestClockContinuationCollisions(t *testing.T) {
	// Two identical folded hashes in different groups must be displaced.
	// One of the continuations is missing, so it needs an actual zero slot.
	rows := []clockBlock{
		{clockKey: clockKey{0, 0}, End: 1},
		{clockKey: clockKey{0x0fff, 0}, End: 0x1011},
	}
	tags := map[uint32]uint8{1: 9}
	off, next := clockContinuations(rows, tags)
	if len(off) != 1024 || len(next) != 4096 {
		t.Fatal("missing continuation tables")
	}
	for _, r := range rows {
		q := r.End
		i := int((q^(q>>8))&4095) ^ off[q&1023]
		if next[i] != int(tags[q]) {
			t.Errorf("target %x has tag %d, want %d", q, next[i], tags[q])
		}
	}
	// Same group and same folded hash. Sharing is exact only if the tags
	// are identical. A missing target is not a wildcard.
	rows = append(rows, clockBlock{clockKey: clockKey{0x100000, 0}, End: 0x100001})
	if _, next := clockContinuations(rows, tags); next != nil {
		t.Fatal("accepted an alias with a missing continuation")
	}
	tags[0x100001] = 9
	if _, next := clockContinuations(rows, tags); next == nil {
		t.Fatal("declined a valid shared slot")
	}
}

func TestClockTrySpan(t *testing.T) {
	rows := vectorClockRows()
	// 0(1) -> 1(2) -> 2(1) -> 3(2) -> transfer. 4 continues
	// into an absent width and 11 into an absent PC.
	rows[3].Stop, rows[3].Taken, rows[3].ExitMX = false, 0, 1
	rows[4].Stop = false
	rows[8].Stop, rows[8].ExitMX = false, 3
	rows[22].Stop = false
	rows = append(rows, clockBlock{clockKey: clockKey{0xffffff, 1}, End: 0x1000000, Ops: 1, Base: 8, IORebate: 8})
	tags := make(map[uint32]uint8)
	h, err := buildClockHeader("test", rows, tags)
	if err != nil || !strings.Contains(h, "#define SR_CLOCK_CONTINUATIONS 1") {
		t.Fatalf("expected continuation index: %v", err)
	}
	var c strings.Builder
	c.WriteString("(void)cache;\nstatic const uint32_t tokens[]={")
	for _, pc := range []uint32{0, 1, 2, 3, 4, 11, 0xffffff} {
		fmt.Fprintf(&c, "0x%08xu,", pc|uint32(tags[pc])<<24)
	}
	c.WriteString(`};
	for (unsigned i=0;i<sizeof(tokens)/sizeof(*tokens);i++) {
		uint32_t tok=tokens[i], pc=tok&0xffffffu;
		assert(!sr_clock_try_span(tok,0,1,0,0,0));
		for (unsigned mx=0;mx<=4;mx++) for (unsigned db=0;db<256;db+=64)
		for (unsigned dp=0;dp<=1;dp++) for (unsigned n=0;n<6;n++) {
			unsigned target=pc+n;
			bool valid=sr_clock_estimate(pc,target,mx,dp,db,&cost,&ops);
			uint32_t fast=12345;
			assert(!sr_clock_try_span(pc,target,mx,dp,db,&fast) && fast==12345);
			bool ok=sr_clock_try_span(tok,target,mx,dp,db,&fast);
#if defined(SR_CLOCK_DIRECT_COSTS) && SR_CLOCK_DIRECT_COSTS
			assert(ok==valid);
#else
			assert(ok==(valid && ops==1));
#endif
			assert(fast==(ok?cost:12345));
		}
	}
	`)
	checkClockC(t, h, c.String())
}

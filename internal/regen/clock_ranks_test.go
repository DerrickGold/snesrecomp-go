package regen

import (
	"fmt"
	"strings"
	"testing"
)

func clockTags(rows []clockBlock) map[uint32]uint8 {
	tags := make(map[uint32]uint8)
	if _, err := buildClockHeader("fixture", rows, tags); err != nil {
		panic(err)
	}
	return tags
}

func clockHeader(source string, rows []clockBlock) (string, error) {
	return buildClockHeader(source, rows, make(map[uint32]uint8))
}

func TestClockRankCapacityAndChains(t *testing.T) {
	var rows []clockBlock
	for b := uint32(0); b < 256; b++ {
		pc := b << 16
		for mx := uint8(0); mx < 4; mx++ {
			rows = append(rows, clockBlock{clockKey: clockKey{pc, mx}, End: pc + 1, Ops: 1, Base: 12 + uint32(mx) + b%101, Stop: true})
		}
		// Make rank order and ascending PC order disagree. Each bank
		// contributes one start to both bucket zero and bucket one.
		rows = append(rows, clockBlock{clockKey: clockKey{pc + 64, 3}, End: pc + 66, Ops: 1, Base: 20, Stop: true})
	}
	tags := clockTags(rows)
	for b := uint32(0); b < 256; b++ {
		if tags[b<<16] != uint8(b+1) || tags[b<<16|64] != uint8(b+1) {
			t.Fatalf("rank for bank %d", b)
		}
	}
	if len(tags) != 510 {
		t.Fatal("extra starts should have no hint", len(tags))
	}
	h, err := clockHeader("overflow", rows)
	if err != nil {
		t.Fatal(err)
	}
	checkClockC(t, h, `
    (void)cache;
    for(unsigned b=0;b<256;++b) {
        uint32_t pc=b<<16, token=pc|((b+1u)<<24);
        for(unsigned m=0;m<4;++m) {
            assert(sr_clock_estimate_token(token,0,m,0,0,&cost,&ops));
            assert(cost==12+m+b%101 && ops==1);
            assert(sr_clock_estimate(pc,0,m,0,0,&cost,&ops));
            assert(cost==12+m+b%101 && ops==1);
        }
        assert(sr_clock_estimate_token(token+64,0,3,0,0,&cost,&ops));
        assert(cost==20 && ops==1);
    }`)
	rows = []clockBlock{
		{clockKey: clockKey{0x123f, 2}, End: 0x1241, Ops: 1, Base: 22, DirectPage: 6, ExitMX: 1},
		{clockKey: clockKey{0x1241, 1}, End: 0x1244, Ops: 2, Base: 44, IORebate: 2, Taken: 6, Stop: true},
	}
	h, err = clockHeader("chain", rows)
	if err != nil {
		t.Fatal(err)
	}
	checkClockC(t, h, `
    (void)cache;
    assert(sr_clock_estimate_token(0x0100123f,0x1241,2,1,0,&cost,&ops) && cost==28 && ops==1);
    assert(sr_clock_estimate_token(0x0100123f,0x1244,2,1,0,&cost,&ops) && cost==70 && ops==3);
    assert(sr_clock_estimate_token(0x0100123f,0x3344,2,0,0x40,&cost,&ops) && cost==72 && ops==3);
    assert(!sr_clock_estimate_token(0x0200123f,0x1244,2,1,0,&cost,&ops));
    assert(!sr_clock_estimate_token(0x0100123f,0x1244,3,1,0,&cost,&ops));
    assert(cost==72 && ops==3);
    assert(!sr_clock_try_single(0x0100123f,0x1244,2,1,0,&cost) && cost==72);
    assert(!sr_clock_try_single(0x0000123f,0x1241,2,1,0,&cost) && cost==72);
    assert(!sr_clock_try_single(0x0100123f,0x1241,3,1,0,&cost) && cost==72);
    assert(!sr_clock_try_single(0x0100123f,0x1241,2,1,0,0));
    assert(sr_clock_try_single(0x0100123f,0x1241,2,1,0,&cost) && cost==28);
    assert(sr_clock_try_single(0x01001241,0x1244,1,0,0,&cost) && cost==42);
    assert(sr_clock_try_single(0x01001241,0x3344,1,0,0,&cost) && cost==48);`)
}

// Nonuniform buckets with a cluster of many starts in the same mask.
// Compare the grid to ordinary, cached and hinted dense lookup, including
// a continuation changing bucket and width, holes and a tag of 255.
func TestDirectClockRanks(t *testing.T) {
	var rows []clockBlock
	for i := uint32(0); i < 255; i++ {
		pc := (i/16)*32 + i%16
		rows = append(rows, clockBlock{clockKey: clockKey{pc, 1}, End: pc + 1, Ops: 1, Base: 12 + i%100, Stop: true})
		if i%16 == 15 && i < 208 {
			rows[len(rows)-1].Stop = false
			rows[len(rows)-1].ExitMX = 2
			for k := uint32(1); k <= 16; k++ {
				rows = append(rows, clockBlock{clockKey: clockKey{pc + k, 2}, End: pc + k + 1, Ops: 1, Base: 28, Stop: true, DirectPage: 6, IORebate: 2})
			}
		}
	}
	tags := clockTags(rows)
	h, err := clockHeader("dense", rows)
	if err != nil || !strings.Contains(h, "#define SR_CLOCK_GRID_MASK 1u") || tags[494] != 255 || tags[16] != 1 {
		t.Fatalf("did not construct the two-bucket clock index %v %v %v", err, tags[494], tags[16])
	}
	checkClockC(t, h, `
        for (unsigned i=0;i<255;i++) {
            unsigned p=(i/16)*32+i%16, token=((i+1u)<<24)|p;
            check(p,p+1,1,0,0,12+i%100,1);
            assert(sr_clock_estimate_token(token,p+1,1,0,0,&cost,&ops));
            assert(cost==12+i%100 && ops==1);
            assert(sr_clock_try_single(token,p+1,1,0,0,&cost) && cost==12+i%100);
            if(i%16==15 && i<208) {
                assert(!sr_clock_try_single(token,0,1,1,0,&cost) && cost==12+i%100);
                check(p,0,1,1,0,44+i%100,2);
                assert(sr_clock_estimate_token(token,0,1,1,0,&cost,&ops));
                assert(cost==44+i%100 && ops==2);
            }
        }
        assert(!sr_clock_estimate_token(0xd1000010u,0,2,0,0,&cost,&ops));
        assert(!sr_clock_estimate_token(0x01000010u,0,1,0,0,&cost,&ops));
        assert(sr_clock_estimate_token(0x01000010u,0,2,0,0,&cost,&ops) && cost==26 && ops==1);
    `)
	// One more start makes the low bucket too large, even though the
	// total number of entries would fit. No truncation is permitted.
	rows = append(rows, clockBlock{clockKey: clockKey{495, 1}, End: 496, Ops: 1, Base: 12, Stop: true})
	if clockRanks(rows).grid {
		t.Fatal("overflowing bucket incorrectly accepted")
	}
}

// Eight PC groups each reuse 127 global classes and need 60 local
// classes. Each pair of groups fits in one tail bucket. Check every
// hinted row and every unhinted equivalent, including a change of width.
func vectorClockRows() []clockBlock {
	var rows []clockBlock
	for b := uint32(0); b < 8; b++ {
		for i := uint32(0); i < 192; i++ {
			pc := b*2048 + i/12*16 + i%12
			id := i
			if i >= 187 {
				id = i - 187
			} else if i >= 127 {
				id += b * 60
			}
			rows = append(rows,
				clockBlock{clockKey: clockKey{pc, 1}, End: pc + 1, Ops: 1, Base: 10 + id%100, Stop: id != 0, ExitMX: 2, DirectPage: 6, IORebate: 2},
				clockBlock{clockKey: clockKey{pc, 2}, End: pc + 1, Ops: 1, Base: 20 + id/100, Stop: true, Taken: 6})
		}
	}
	return rows
}

func TestVectorTokenLookup(t *testing.T) {
	rows := vectorClockRows()
	tags := make(map[uint32]uint8)
	h, err := buildClockHeader("vectors", rows, tags)
	if err != nil || !strings.Contains(h, "#define SR_CLOCK_VECTORS 1") || len(tags) != 1536 {
		t.Fatalf("missing vector table: %v, %d tags", err, len(tags))
	}
	plain, err := buildClockHeader("no-hints", rows, nil)
	if err != nil || strings.Contains(plain, "#define SR_CLOCK_VECTORS 1") {
		t.Fatal("changed the table without requesting hints")
	}
	var c strings.Builder
	c.WriteString("static const uint8_t tags[] = {")
	for i := 0; i < len(rows); i += 2 {
		fmt.Fprintf(&c, "%d,", tags[rows[i].PC])
	}
	c.WriteString(`};
	for (unsigned b=0;b<8;b++) for(unsigned i=0;i<192;i++) {
		unsigned pc=b*2048+i/12*16+i%12;
		unsigned id=i>=187?i-187:i>=127?i+b*60:i;
		uint32_t tag=tags[b*192+i], token=(tag<<24)|pc;
		assert(tag && ((tag>=128)==(id>=127)));
		check(pc,pc+1,1,1,0,14+id%100,1);
		assert(sr_clock_try_single(token,pc+1,1,1,0,&cost) && cost==14+id%100);
		assert(sr_clock_try_span(token,pc+1,1,1,0,&cost) && cost==14+id%100);
		assert(sr_clock_estimate_token(token,pc+1,1,0,64,&cost,&ops) && cost==10+id%100 && ops==1);
		check(pc,0,2,0,0,26+id/100,1);
		assert(sr_clock_try_span(token,0,2,0,0,&cost) && cost==26+id/100);
		assert(sr_clock_estimate_token(token,0,2,0,0,&cost,&ops) && cost==26+id/100 && ops==1);
		assert(!sr_clock_estimate_token(token,0,3,0,0,&cost,&ops));
		if(!id) {
			assert(!sr_clock_try_single(token,0,1,1,0,&cost));
			check(pc,0,1,1,0,40,2);
			assert(sr_clock_estimate_token(token,0,1,1,0,&cost,&ops) && cost==40 && ops==2);
		}
	}
	`)
	checkClockC(t, h, c.String())
}

package regen

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestClockWrappedFetchGeneration(t *testing.T) {
	// 41 LDA immediates, the last with its operand at $7e:0000.
	// The following RTL needs its own checkpoint. The 656-clock price
	// also exercises the wide path for an untagged checkpoint.
	for _, packed := range []bool{false, true} {
		opts := promotedOptions(t, map[uint32][]byte{
			0x8000: {0x22, 0xaf, 0xff, 0x7e, 0x60}, // JSL $7e:ffaf / RTS
			0x8100: append(bytes.Repeat([]byte{0xa9, 0x15}, 40), 0xa9),
			0x8200: {0x42, 0x6b},
		}, "func Start 8000 entry_mx:1,1\n")
		if err := os.WriteFile(filepath.Join(opts.ConfigDir, "bank7e.cfg"), []byte("bank = 7e\nfunc Wrap ffaf entry_mx:1,1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		opts.Relocations = []rom.Relocation{
			{Source: 0x8100, Destination: 0x7effaf, Length: 81},
			{Source: 0x8200, Destination: 0x7e0000, Length: 2},
		}
		opts.PromotedReport = ""
		opts.ClockHeader = filepath.Join(t.TempDir(), "clock.h")
		opts.ClockHints, opts.ClockCoarse, opts.ClockGuards, opts.ClockWide = true, true, true, true
		opts.CompactCode = packed
		if packed {
			opts.Optimization.Overrides = []string{"packed-runs"}
		}
		if _, err := Run(opts); err != nil {
			t.Fatalf("packed=%v: %v", packed, err)
		}
		h, err := os.ReadFile(opts.ClockHeader)
		if err != nil {
			t.Fatal(err)
		}
		checkClockC(t, string(h), `
			check(0x7effaf,0x7e0001,3,0,0,656,41);
			check(0x7e0001,0,3,0,0,44,1);
			assert(sr_clock_wide_cost(0x7effaf,0x7e0001,3,0,0,&cost) && cost == 656);
			assert(!sr_clock_wide_cost(0x7effaf,0x7f0001,3,0,0,&cost));
		`)
	}
}

func TestClockWrappedFetchProof(t *testing.T) {
	// A row exists at the misleading linear end in the next bank.
	// Neither the raw block census nor coarse pricing may include it.
	key := decoder.DecodeKey{PC: 0x7effff, M: 1, X: 1}
	other := decoder.DecodeKey{PC: 0x7f0001, M: 1, X: 1}
	i := &cpu65816.Instruction{Address: key.PC, Opcode: 0xa9, Length: 2, M: 1, X: 1}
	g := &decoder.Graph{Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{
		key:   {Key: key, Instruction: i},
		other: {Key: other, Instruction: &cpu65816.Instruction{Address: other.PC, Opcode: 0x60, Length: 1, M: 1, X: 1}},
	}}
	results := map[byte][]*emitter.FunctionResult{0x7e: {{Graph: g, CFG: &cfg.Graph{Order: []decoder.DecodeKey{key}}}}}
	if _, err := clockBlocks(results); err == nil {
		t.Fatal("accepted unproven wrapped operand")
	}
	i.WrappedFetch = true
	rows, err := clockBlocks(results)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || rows[0].PC != key.PC || !rows[0].WrappedFetch || rows[0].Ops != 1 || rows[0].End != other.PC {
		t.Fatalf("wrong extent: %+v", rows)
	}
	tags := map[uint32]uint8{}
	coarseClockTags(rows, nil, tags)
	if tags[key.PC] != 4 {
		t.Fatalf("priced across banks: %v", tags)
	}
	i.Length = 1
	if _, err := clockBlocks(results); err == nil {
		t.Fatal("accepted spurious wrap proof")
	}
	for _, bad := range []clockBlock{
		{clockKey: clockKey{0xffffff, 0}, End: 0x1000000, Ops: 1, Base: 16, WrappedFetch: true},
		{clockKey: clockKey{0xffffff, 0}, End: 0x1000001, Ops: 2, Base: 32, WrappedFetch: true},
		{clockKey: clockKey{0xfffffe, 0}, End: 0x1000003, Ops: 1, Base: 16, WrappedFetch: true},
		{clockKey: clockKey{0xfffffe, 0}, End: 0x1000004, Ops: 2, Base: 32, WrappedFetch: true},
	} {
		if _, err := clockHeader("bad", []clockBlock{bad}); err == nil {
			t.Fatalf("accepted malformed timing row: %+v", bad)
		}
	}
}

func TestClockBranchAtBankWrap(t *testing.T) {
	// Exercise both ways to cross the bank limit. A branch at $fffe
	// wraps only its successor, a branch at $ffff also wraps its operand.
	rows := vectorClockRows()
	rows = append(rows,
		clockBlock{clockKey: clockKey{0xc4ffde, 0}, End: 0xc50000, Ops: 33, Base: 600, Stop: true, Taken: 6},
		clockBlock{clockKey: clockKey{0xffffdf, 0}, End: 0x1000001, Ops: 33, Base: 600, Stop: true, Taken: 6, WrappedFetch: true},
	)
	tags := map[uint32]uint8{}
	h, err := buildClockHeader("branch at bank wrap", rows, tags)
	if err != nil || !strings.Contains(h, "#define SR_CLOCK_VECTORS 1") {
		t.Fatalf("expected vector timing: %v", err)
	}
	h = wideClockHeader(h, map[uint32]uint32{0xc4ffde: 600, 0xffffdf: 600}, rows)
	var checks strings.Builder
	for _, tc := range []struct{ pc, fall uint32 }{{0xc4ffde, 0xc40000}, {0xffffdf, 0xff0001}} {
		token := tc.pc | uint32(tags[tc.pc])<<24
		for _, next := range []uint32{tc.fall, tc.fall + 2, tc.fall + 0x10000} {
			cost := 600
			if next != tc.fall {
				cost += 6
			}
			fmt.Fprintf(&checks, `
				check(%[1]d,%[2]d,0,0,0,%[3]d,33);
				assert(sr_clock_try_span(%[4]du,%[2]d,0,0,0,&cost) && cost==%[3]d);
				assert(sr_clock_wide_cost(%[1]d,%[2]d,0,0,0,&cost) && cost==%[3]d);
			`, tc.pc, next, cost, token)
		}
	}
	checkClockC(t, h, checks.String())
}

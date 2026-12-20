package regen

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// The observer sees PC and M/X but cannot distinguish PHP contexts or
// the owning function. Split every overlapping decode at the union of
// leaders, so a shorter execution can stop without paying for the suffix.
type clockKey struct {
	PC uint32 `json:"pc"`
	MX uint8  `json:"mx"`
}

func clockAt(k decoder.DecodeKey) clockKey { return clockKey{k.PC, k.M<<1 | k.X} }

// Keep the exclusive end linear for lengths and iteration, including
// operands fetched at the bottom of the program bank. A row always stops
// at the first wrap. Only comparisons with live PCs restore the bank.
func clockFallthrough(k clockKey, i *cpu65816.Instruction) clockKey {
	k.PC += uint32(i.Length)
	switch i.Opcode {
	case 0xc2:
		k.MX &^= uint8(i.Operand>>4) & 3 // REP
	case 0xe2:
		k.MX |= uint8(i.Operand>>4) & 3 // SEP
	}
	return k
}

type clockBlock struct {
	clockKey
	End          uint32 `json:"end"`
	ExitMX       uint8  `json:"exit_mx"`
	Ops          uint32 `json:"ops"`
	Base         uint32 `json:"base"`
	DirectPage   uint32 `json:"direct_page"`
	IORebate     uint32 `json:"io_rebate"`
	Taken        uint32 `json:"taken"`
	Stop         bool   `json:"stop"`
	Alternate    bool   `json:"alternate,omitempty"`
	Uncertain    bool   `json:"uncertain"`
	WrappedFetch bool   `json:"wrapped_fetch,omitempty"`
	safety       ir.ClockSafety
	device       bool // cpu65816.NeedsExactClock for an instruction (--clock-coarse only)
}

func (r clockBlock) wrapsBank() bool { return r.End>>16 != r.PC>>16 }

func (r clockBlock) fallthroughPC() uint32 { return r.PC&0xff0000 | r.End&0xffff }

func (r clockBlock) validExtent() bool {
	if r.PC > 0xffffff || r.End <= r.PC {
		return false
	}
	limit := (r.PC | 0xffff) + 1
	if r.End <= limit {
		return !r.WrappedFetch
	}
	// Only the final instruction can fetch up to three wrapped operands.
	// All opcode bytes still belong to the original bank.
	return r.WrappedFetch && r.End <= limit+3 && r.Ops <= limit-r.PC &&
		(r.End-r.PC+3)/4 <= r.Ops
}

type clockReport struct {
	Version int          `json:"version"`
	Source  string       `json:"semantic_source_sha256"`
	Blocks  []clockBlock `json:"blocks"`
}

func clockBlocks(results map[byte][]*emitter.FunctionResult) ([]clockBlock, error) {
	return clockBlocksWithProofs(results, false)
}

func clockBlocksWithProofs(results map[byte][]*emitter.FunctionResult, guards bool) ([]clockBlock, error) {
	starts := map[uint32]bool{}
	ops := map[clockKey]*cpu65816.Instruction{}
	for _, bank := range results {
		for _, r := range bank {
			if r == nil || r.Graph == nil || r.CFG == nil || r.DecodeBudgetStub || r.GarbageBRK != nil {
				continue
			}
			for _, k := range r.CFG.Order {
				starts[k.PC] = true
			}
			for dk, d := range r.Graph.Instructions {
				if d == nil || d.Instruction == nil {
					continue
				}
				k, i := clockAt(dk), d.Instruction
				crosses := (k.PC&0xffff)+uint32(i.Length) > 0x10000
				if i.Length == 0 || i.Length > 4 || k.PC > 0xffffff || dk.M > 1 || dk.X > 1 ||
					crosses != i.WrappedFetch || crosses && i.Address != k.PC {
					return nil, fmt.Errorf("invalid clock estimate input for $%06X M%d X%d", dk.PC, dk.M, dk.X)
				}
				if prev := ops[k]; prev != nil && (prev.Length != i.Length || prev.Opcode != i.Opcode || prev.Operand != i.Operand) {
					return nil, fmt.Errorf("conflicting clock estimates for $%06X M%d X%d", dk.PC, dk.M, dk.X)
				}
				ops[k] = i
			}
		}
	}
	// Iterate in ascending PC order. An instruction after a transfer, an
	// unconnected decode or a different width still needs its own row.
	keys := make([]clockKey, 0, len(ops))
	incoming := map[clockKey]bool{}
	for k, i := range ops {
		keys = append(keys, k)
		end := clockFallthrough(k, i)
		if end.PC>>16 != k.PC>>16 {
			starts[k.PC&0xff0000|end.PC&0xffff] = true
			continue
		}
		if incoming[end] {
			starts[end.PC] = true
		}
		incoming[end] = true
	}
	less := func(a, b clockKey) int {
		if a.PC != b.PC {
			return int(a.PC) - int(b.PC)
		}
		return int(a.MX) - int(b.MX)
	}
	slices.SortFunc(keys, less)
	emitted := map[clockKey]bool{}
	rows := make([]clockBlock, 0, len(starts))
	for _, root := range keys {
		if emitted[root] {
			continue
		}
		proof := ir.NewClockProof()
		row := clockBlock{clockKey: root, End: root.PC, ExitMX: root.MX}
		for {
			k := clockKey{row.End, row.ExitMX}
			i := ops[k]
			if i == nil || emitted[k] {
				break
			}
			emitted[k] = true
			row.add(i, guards, &proof)
			if row.Stop || row.wrapsBank() || starts[row.End] {
				break
			}
		}
		rows = append(rows, row)
	}

	// An entry can share code across widths or return from an opaque
	// call with different flags. Price only byte-identical instruction
	// boundaries. This does not infer executability or authorize dispatch.
	for _, row := range rows {
		for mx := uint8(0); mx < 4; mx++ {
			root := clockKey{row.PC, mx}
			if emitted[root] {
				continue
			}
			proof := ir.NewClockProof()
			alt := clockBlock{clockKey: root, End: row.PC, ExitMX: mx, Alternate: true}
			for k := row.clockKey; k.PC < row.End; {
				i := ops[k]
				if !i.MatchesWidth(alt.ExitMX>>1, alt.ExitMX&1) {
					break
				}
				alt.add(i, guards, &proof)
				k = clockFallthrough(k, i)
			}
			if alt.End == row.End {
				emitted[root] = true
				rows = append(rows, alt)
			}
		}
	}
	slices.SortFunc(rows, func(a, b clockBlock) int { return less(a.clockKey, b.clockKey) })
	return rows, nil
}

func (row *clockBlock) add(i *cpu65816.Instruction, guards bool, proof *ir.ClockProof) {
	k := clockKey{row.End, row.ExitMX}
	c := cpu65816.EstimateClocks(i, k.MX>>1, k.MX&1)
	row.Ops++
	row.Base += c.Base
	row.DirectPage += c.DirectPage
	row.IORebate += c.IORebate
	row.Taken = c.Taken
	row.Stop = c.Stop
	row.WrappedFetch = i.WrappedFetch
	row.Uncertain = row.Uncertain || c.Uncertain
	possible := cpu65816.NeedsExactClock(i, k.MX>>1, k.MX&1)
	if guards && k.MX&1 != 0 && !possible {
		possible = cpu65816.NeedsExactClockLiveIndex(i, k.MX>>1, k.MX&1)
	}
	row.device = row.device || possible
	if !guards {
		row.safety.Exact = row.device
	} else if !row.safety.Exact {
		// Alternate rows use their own live widths, never those of the
		// instruction instance borrowed from a different decode.
		in := *i
		in.M, in.X = k.MX>>1, k.MX&1
		id := 0
		ops := lowering.Lower(&in, func() ir.Value { id++; return ir.Value{ID: id} })
		proof.Observe(ops, in.M, in.X, possible)
		row.safety = proof.ClockSafety
	}
	end := clockFallthrough(k, i)
	row.End, row.ExitMX = end.PC, end.MX
}

func writeClockReport(path, source string, results map[byte][]*emitter.FunctionResult) error {
	blocks, err := clockBlocks(results)
	if err != nil {
		return err
	}
	data, err := json.Marshal(clockReport{1, source, blocks})
	if err != nil {
		return err
	}
	_, err = writeIfChanged(path, string(data)+"\n")
	return err
}

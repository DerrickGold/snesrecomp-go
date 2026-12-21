package regen

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// IndexedJump describes one decoded context, never an additional CFG edge.
// A ROM word, a plausible prefix and an observed execution are different
// kinds of evidence. Do not feed this list into code generation.
type IndexedJump struct {
	Owner     uint32     `json:"owner"`
	Site      uint32     `json:"site"`
	M         uint8      `json:"m"`
	X         uint8      `json:"x"`
	Operation string     `json:"operation"`
	Table     uint32     `json:"table"`
	Bound     string     `json:"decoder_bound,omitempty"`
	Open      bool       `json:"open"`
	Inputs    []string   `json:"inputs,omitempty"`
	Min       uint32     `json:"min"`
	Max       uint32     `json:"max"`
	Stride    uint32     `json:"stride"`
	Residue   uint32     `json:"residue"`
	Stop      string     `json:"stop"`
	Slots     []JumpSlot `json:"slots,omitempty"`
}
type JumpSlot struct {
	Offset       *int     `json:"rom_offset,omitempty"`
	SourceOffset int      `json:"source_offset"`
	Source       uint32   `json:"source"`
	Target       uint32   `json:"target"`
	Listed       bool     `json:"listed"`
	Decoded      bool     `json:"decoded_same_width"`
	Prefix       []string `json:"prefix,omitempty"`
	Stop         string   `json:"stop"`
}

func (repo *repository) jumpReport(results map[byte][]*emitter.FunctionResult, graphs []*decoder.Graph) []IndexedJump {
	var out []IndexedJump
	decoded := map[ir.HandlerKey]bool{}
	for _, g := range graphs {
		for k := range g.Instructions {
			decoded[ir.HandlerKey{Address: k.PC, M: k.M, X: k.X}] = true
		}
	}
	for _, bank := range repo.banks {
		for _, r := range results[bank.ID] {
			if r == nil || r.CFG == nil {
				continue
			}
			for _, key := range r.CFG.Order {
				block := r.CFG.Blocks[key]
				for i, d := range block.Instructions {
					op := d.Instruction
					if op.Opcode != 0x7c && op.Opcode != 0xfc {
						continue
					}
					site := d.Key
					j := IndexedJump{Owner: r.CFG.Entry.PC, Site: site.PC, M: site.M, X: site.X, Operation: op.Mnemonic, Table: site.PC&0xff0000 | op.Operand&0xffff, Bound: op.DispatchBound, Open: op.DispatchOpen || len(op.DispatchEntries) == 0}
					repo.inspectIndexedJump(&j, block.Instructions[max(i-12, 0):i], op.DispatchEntries, decoded)
					out = append(out, j)
				}
			}
		}
	}
	return out
}

func (repo *repository) inspectIndexedJump(j *IndexedJump, inputs []*decoder.DecodedInstruction, entries []uint32, decoded map[ir.HandlerKey]bool) {
	var body [][]ir.Op
	id := 0
	for _, prev := range inputs {
		if prev.Key.M != j.M || prev.Key.X != j.X {
			body = nil
			j.Inputs = nil
			continue
		}
		j.Inputs = append(j.Inputs, prev.Instruction.Mnemonic)
		body = append(body, lowering.Lower(prev.Instruction, func() ir.Value { id++; return ir.Value{ID: id} }))
	}
	v := ir.SelectorBounds(body, j.M, j.X)
	j.Min, j.Max, j.Stride, j.Residue = v.Min, v.Max, 1<<v.Bits, v.Rem
	if v.Known() {
		j.Stride, j.Residue = 0, 0
	}
	// Avoid speculative byte-by-byte scans for an unconstrained index.
	j.Stop = "range"
	if !j.Open {
		j.Stop = "closed"
	} else if !v.Known() && j.Stride == 1 && v.Max-v.Min >= 32 {
		j.Stop = "unknown-stride"
	} else {
		for offset := v.Min; offset <= v.Max; offset++ {
			if !v.Contains(offset) {
				continue
			}
			if len(j.Slots) == 32 {
				j.Stop = "budget"
				break
			}
			if (j.Table&0xffff)+offset >= 0xffff {
				j.Stop = "bank-end"
				break
			}
			src := j.Table + offset
			b := byte(src >> 16)
			at, err := repo.code.Offset(repo.image, b, uint16(src))
			if err != nil || !repo.code.Contiguous(repo.image, b, uint16(src), at, 2) {
				j.Stop = "dynamic-source"
				break
			}
			bytes := repo.image[at : at+2]
			target := decoder.Address24(b, uint16(bytes[0])|uint16(bytes[1])<<8)
			slot := JumpSlot{Source: src, Target: target, Listed: slices.Contains(entries, target), Decoded: decoded[ir.HandlerKey{Address: target, M: j.M, X: j.X}]}
			slot.SourceOffset = at
			if off, err := repo.code.Offset(repo.image, b, uint16(target)); err == nil && off >= 0 && off < len(repo.image) {
				slot.Offset = &off
			}
			slot.Prefix, slot.Stop = decoder.DestinationPrefix(repo.code, repo.image, repo.allDataRegions, target, j.M, j.X)
			j.Slots = append(j.Slots, slot)
		}
	}
}

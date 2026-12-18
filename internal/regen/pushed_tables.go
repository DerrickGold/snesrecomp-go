package regen

import (
	"cmp"
	"encoding/binary"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// pushedTable describes an open prefix of targets in selector order. Entry
// identifies the graph setting up the pointer and Site the consuming RTS/RTL.
// The same dispatcher may be called with different bases. Stream requires
// evidence that the selector was just copied from indexed ROM at ReadPC.
type pushedTable struct {
	Base, Site, Entry uint32
	Transfer, Helper  uint32 // Source and destination of a direct long tail jump, zero otherwise.
	M, X              uint8  // Live widths at Transfer, not necessarily those at Site.
	Pointer           uint16
	Stride            int
	Stream            bool
	ReadPC            uint32
	Targets           []decoder.Variant
}

func discoverPushedTables(repo *repository, graphs []*decoder.Graph) []pushedTable {
	entries := make(map[decoder.DecodeKey]*decoder.Graph, len(graphs))
	for _, g := range graphs {
		entries[g.Entry] = g
	}
	var tables []pushedTable
	for _, g := range graphs {
		for _, k := range g.Order {
			i := g.Instructions[k].Instruction
			if !(i.Opcode == 0xa9 && k.M == 0 || i.Opcode == 0xbf && k.M == 1) {
				continue
			}
			p := pushedPath{repo, g, k}
			if t, ok := p.table(entries); ok {
				tables = append(tables, t)
			}
		}
	}
	// A stream match also has a shorter non-stream match at LDA #base.
	// Prefer the stronger witness and strip duplicates across graph variants.
	same := func(a, b pushedTable) int {
		return cmp.Or(cmp.Compare(a.Base, b.Base), cmp.Compare(a.Site, b.Site),
			cmp.Compare(a.Entry, b.Entry), cmp.Compare(a.Transfer, b.Transfer),
			cmp.Compare(a.M, b.M), cmp.Compare(a.X, b.X), cmp.Compare(a.Targets[0].M, b.Targets[0].M),
			cmp.Compare(a.Targets[0].X, b.Targets[0].X))
	}
	slices.SortFunc(tables, func(a, b pushedTable) int {
		return cmp.Or(same(a, b), cmp.Compare(b.ReadPC, a.ReadPC))
	})
	return slices.CompactFunc(tables, func(a, b pushedTable) bool { return same(a, b) == 0 })
}

// Follow only uniquely decoded fallthroughs. Do not read across a sibling,
// branch, width mismatch, data region or authored override to fill in a match.
type pushedPath struct {
	r *repository
	g *decoder.Graph
	k decoder.DecodeKey
}

func (p *pushedPath) peek() *cpu65816.Instruction {
	d := p.g.Instructions[p.k]
	if d == nil {
		return nil
	}
	i := d.Instruction
	if p.r.autorouteWindowBlocked(byte(p.k.PC>>16), uint16(p.k.PC), int(i.Length), p.r.nativeReturnBarriers) {
		return nil
	}
	return i
}

func (p *pushedPath) take(op byte) *cpu65816.Instruction {
	i := p.peek()
	if i == nil || i.Opcode != op {
		return nil
	}
	s := p.g.Instructions[p.k].Successors
	if len(s) != 1 || s[0].PC != p.k.PC+uint32(i.Length) {
		return nil
	}
	p.k = s[0]
	return i
}

// A single direct transfer may separate pointer setup from the actual
// dispatcher. Join on the live width at that edge, never just an address.
func (p *pushedPath) enter(entries map[decoder.DecodeKey]*decoder.Graph) bool {
	i := p.peek()
	if i == nil || len(i.DispatchEntries) != 0 {
		return false
	}
	var pc uint32
	switch i.Opcode {
	case 0x20, 0x4c: // JSR / JMP absolute
		pc = p.k.PC&0xff0000 | i.Operand
	case 0x22, 0x5c: // JSL / JML
		pc = i.Operand
	default:
		return true
	}
	if i.Opcode == 0x4c {
		next := p.k
		next.PC = pc
		if p.g.Instructions[next] != nil {
			p.k = next
			return true
		}
	}
	p.k = decoder.DecodeKey{PC: pc, M: p.k.M, X: p.k.X}
	p.g = entries[p.k]
	return p.g != nil
}

func (p pushedPath) table(entries map[decoder.DecodeKey]*decoder.Graph) (pushedTable, bool) {
	var none pushedTable
	t := pushedTable{Entry: p.g.Entry.PC}
	var selector *cpu65816.Instruction
	if read := p.take(0xbf); read != nil { // LDA long,X / [PLX] / STA abs,X
		if !p.r.code.Contains(p.r.image, byte(read.Operand>>16), uint16(read.Operand)) ||
			p.r.code.Relocated(read.Operand) {
			return none, false
		}
		p.take(0xfa)
		selector = p.take(0x9d)
		if selector == nil || p.take(0xc2) == nil {
			return none, false
		}
		t.Stream, t.ReadPC = true, read.Address
	}

	// LDA #word / STA dp / SEP / LDA #bank / STA dp+2.
	if p.k.M != 0 {
		return none, false
	}
	word := p.take(0xa9)
	if word == nil {
		return none, false
	}
	dp := p.take(0x85)
	if dp == nil || p.take(0xe2) == nil || p.k.M != 1 {
		return none, false
	}
	bank := p.take(0xa9)
	if bank == nil {
		return none, false
	}
	if dst := p.take(0x85); dst == nil || dst.Operand != dp.Operand+2 {
		return none, false
	}
	if j := p.peek(); j != nil && j.Opcode == 0x5c {
		t.Transfer, t.Helper, t.M, t.X = p.k.PC, j.Operand, p.k.M, p.k.X
	}
	if !p.enter(entries) {
		return none, false
	}
	t.Base = decoder.Address24(byte(bank.Operand), uint16(word.Operand))
	t.Pointer = uint16(dp.Operand)

	// A byte selector, zero extended into A, is scaled by a power of two
	// and used as a 16-bit byte offset in Y. The mask also bounds the walk.
	p.take(0x8c) // optional STY scratch
	load := p.peek()
	if load == nil || load.Mnemonic != "LDA" || load.Mode == cpu65816.IMM ||
		selector != nil && (load.Mode != selector.Mode || load.Operand != selector.Operand) ||
		p.take(load.Opcode) == nil || p.take(0xc2) == nil || p.k.M != 0 {
		return none, false
	}
	mask := p.take(0x29)
	if mask == nil || mask.Operand > 255 || mask.Operand == 0 || mask.Operand&(mask.Operand+1) != 0 {
		return none, false
	}
	t.Stride = 1
	for p.take(0x0a) != nil { // ASL A
		t.Stride *= 2
		if t.Stride > 256 {
			return none, false
		}
	}
	if t.Stride < 2 || p.k.X != 0 || p.take(0xa8) == nil { // TAY
		return none, false
	}

	// RTL pushes a bank byte followed by a word. RTS consumes just the
	// word and retains the execution bank. DEC A cancels the return +1.
	long := p.take(0xe2) != nil
	if long {
		if t.Stride < 3 || p.k.M != 1 || p.k.X != 0 {
			return none, false
		}
		b := p.take(0xb7) // LDA [dp],Y
		if b == nil || b.Operand != dp.Operand || p.take(0x48) == nil ||
			p.take(0xc8) == nil || p.take(0xc2) == nil || p.k.M != 0 {
			return none, false
		}
	}
	address := p.take(0xb7)
	if address == nil || address.Operand != dp.Operand {
		return none, false
	}
	decrement := p.take(0x3a) != nil
	if p.take(0x48) == nil {
		return none, false
	}
	p.take(0xe2)
	p.take(0xac) // optional LDY scratch
	ret := p.peek()
	if ret == nil || long && ret.Opcode != 0x6b || !long && ret.Opcode != 0x60 {
		return none, false
	}
	t.Site = p.k.PC
	t.Targets = p.r.pushedRecords(t, p.k, long, decrement, int(mask.Operand)+1)
	return t, len(t.Targets) > 0
}

// This is target discovery, not a proof that every possible selector is
// covered. Bound the prefix by declared table data, known code, and valid
// mapped targets. Keep the real stack transfer for every selector.
func (repo *repository) pushedRecords(t pushedTable, ret decoder.DecodeKey, long, decrement bool, count int) []decoder.Variant {
	end := min(t.Base+uint32(t.Stride*count), repo.romRecordLimit(t.Base))
	var targets []decoder.Variant
	stride := uint32(t.Stride)
	for pc := t.Base; pc+stride <= end; pc += stride {
		record := repo.romRecordAt(pc, stride)
		if record == nil {
			break
		}
		dest := byte(ret.PC >> 16)
		if long {
			dest, record = record[0], record[1:]
		}
		addr := binary.LittleEndian.Uint16(record)
		if !decrement {
			addr++
		}
		target := decoder.Address24(dest, addr)
		canonical := canonicalBank(repo.byBank, dest)
		if !repo.code.Contains(repo.image, dest, addr) || repo.byBank[canonical] == nil ||
			repo.inDataRegion(canonical, addr) || repo.inDataRegion(dest, addr) ||
			target >= t.Base && target < pc+stride {
			break
		}
		if target >= t.Base {
			end = min(end, target)
		}
		targets = append(targets, decoder.Variant{Address: target, M: ret.M, X: ret.X})
	}
	return targets
}

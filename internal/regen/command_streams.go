package regen

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"maps"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// Command-byte streams differ from direct-threaded ones. The opcode names
// a handler which owns the cursor, and some handlers use the next byte as
// executable code. All results are open entry hints. No indirect edge is
// replaced or assumed to have an exhaustive set of targets.
type commandStream struct {
	repo     *repository
	dispatch uint32
	base     uint16
	indexed  bool              // cursor is X on dispatch and Y on handler entry
	bank     byte              // fixed only for long-indexed fetches
	slot     uint32            // absolute bank variable or direct-page cursor field
	banks    map[byte][]uint16 // stream bank -> observed initial offsets
	saved    map[uint32]bool   // X stored immediately before calling this interpreter
	handlers map[byte]pushedPath
}

func commandOps(p *pushedPath, ops ...byte) []*cpu65816.Instruction {
	var result []*cpu65816.Instruction
	for _, op := range ops {
		i := p.take(op)
		if i == nil {
			return nil
		}
		result = append(result, i)
	}
	return result
}

// Recover a banked interpreter from its data-bank load, its byte selector
// and the saved cursor. A byte offset into a word table selects even codes.
func indexedCommands(p pushedPath, entries map[decoder.DecodeKey]*decoder.Graph) *commandStream {
	if p.k.X != 0 {
		return nil
	}
	entry := p.k.PC
	p.take(0xe2)
	if p.k.M != 1 {
		return nil
	}
	a := commandOps(&p, 0xad, 0x48, 0xab, 0xc2, 0xbd, 0x29, 0x9b, 0xaa)
	if a == nil || a[4].M != 0 || a[5].Operand != 255 {
		return nil
	}
	jump := p.peek()
	if jump == nil {
		// indirect_dispatch itself is a native-return barrier. Here the
		// declaration *supplies* the ordered table. Permit just its site,
		// preserving every other barrier, including a hook at the same PC.
		b, pc := byte(p.k.PC>>16), uint16(p.k.PC)
		bank := p.r.byBank[b]
		d := p.g.Instructions[p.k]
		if bank == nil || bank.Config == nil || d == nil {
			return nil
		}
		declared := false
		for _, dir := range bank.Config.IndirectDispatch {
			if dir.SitePC == pc && dir.IndexReg == "X" {
				declared = true
				break
			}
		}
		if !declared {
			return nil
		}
		barriers := slices.Clone(p.r.nativeReturnBarriers)
		n := slices.Index(barriers, [2]uint32{p.k.PC, p.k.PC})
		if n < 0 || p.r.autorouteWindowBlocked(b, pc, int(d.Instruction.Length), slices.Delete(barriers, n, n+1)) {
			return nil
		}
		jump = d.Instruction
	}
	if jump.Opcode != 0x7c || jump.X != 0 || len(jump.DispatchEntries) == 0 || len(jump.DispatchTableBase) > 1 || len(jump.DispatchTableBase) == 1 && uint32(jump.DispatchTableBase[0]) != jump.Operand {
		return nil
	}
	c := &commandStream{repo: p.r, dispatch: entry, base: uint16(a[4].Operand), indexed: true, slot: a[0].Operand, banks: map[byte][]uint16{}, handlers: map[byte]pushedPath{}}
	for j, off := range jump.DispatchEntries {
		if j >= 128 {
			break
		}
		if off == 0 || off > 65535 && off>>16 != p.k.PC>>16 {
			continue
		}
		k := decoder.DecodeKey{PC: p.k.PC&0xff0000 | uint32(uint16(off)), M: p.k.M, X: p.k.X}
		g := entries[k]
		if g == nil {
			g = p.g
		}
		if g.Instructions[k] != nil {
			c.handlers[byte(2*j)] = pushedPath{p.r, g, k}
		}
	}
	return c
}

func fieldCommands(p pushedPath, t pushedTable, entries map[decoder.DecodeKey]*decoder.Graph) *commandStream {
	if !t.Stream || p.k.X != 0 || p.k.M != 1 {
		return nil
	}
	entry := p.k.PC
	// LDY field,X / PHX / TYX / LDA stream,X / PLX
	a := commandOps(&p, 0xb4, 0xda, 0xbb, 0xbf, 0xfa)
	if a == nil || a[3].Address != t.ReadPC {
		return nil
	}
	c := &commandStream{repo: p.r, dispatch: entry, base: uint16(a[3].Operand), slot: a[0].Operand, bank: byte(a[3].Operand >> 16),
		banks: map[byte][]uint16{byte(a[3].Operand >> 16): nil}, handlers: map[byte]pushedPath{}}
	for j, v := range t.Targets {
		k := decoder.DecodeKey{PC: v.Address, M: v.M, X: v.X}
		if g := entries[k]; g != nil && j < 256 {
			c.handlers[byte(j)] = pushedPath{p.r, g, k}
		}
	}
	return c
}

// Identify the actual stacked transfer, including a return into this
// interpreter. RTL increments the stacked address, entering the byte just
// after the command. The M/X at that RTL is the snippet's entry contract.
func (c *commandStream) inline(p pushedPath) (decoder.DecodeKey, bool) {
	var no decoder.DecodeKey
	if c.indexed {
		// TYX / TXA / CLC / ADC #base / TAX. Set DB, then push the
		// dispatcher continuation, the stream bank, and the computed address.
		a := commandOps(&p, 0xbb, 0x8a, 0x18, 0x69, 0xaa, 0xe2, 0xa9, 0x48, 0xab, 0xa9, 0x48, 0xa0, 0x5a, 0xad, 0x48, 0xda)
		if a == nil || a[3].M != 0 || a[3].Operand != uint32(c.base) || a[4].X != 0 ||
			a[9].M != 1 || a[11].X != 0 || a[13].Operand != c.slot || a[15].X != 0 {
			return no, false
		}
		resume := a[9].Operand<<16 | uint32(uint16(a[11].Operand+1))
		if resume != c.dispatch {
			return no, false
		}
		p.take(0xae) // optional LDX restores the active object
	} else {
		// Save X, DB and P, push the local continuation and stream bank,
		// then push the 16-bit field plus the stream base.
		a := commandOps(&p, 0xda, 0x8b, 0x08, 0xa9, 0x48, 0xf4, 0xa9, 0x48, 0xc2, 0xb5, 0x18, 0x69, 0x48, 0xe2)
		if a == nil || a[3].M != 1 || a[6].M != 1 || a[9].M != 0 || a[9].Operand != c.slot ||
			a[11].Operand != uint32(c.base) || a[3].Operand != p.k.PC>>16 {
			return no, false
		}
		if _, ok := c.banks[byte(a[6].Operand)]; !ok {
			return no, false
		}
		if i := p.peek(); i != nil && i.Opcode == 0xa9 {
			if p.k.M != 1 || commandOps(&p, 0xa9, 0x48, 0xab) == nil {
				return no, false
			}
		}
		if a[5].Operand != uint32(uint16(p.k.PC)) {
			return no, false
		}
	}
	i := p.peek()
	return p.k, i != nil && i.Opcode == 0x6b && p.k.X == 0
}

func (c *commandStream) calledBy(p pushedPath, entries map[decoder.DecodeKey]*decoder.Graph) bool {
	call := p.peek()
	if call == nil || call.Opcode != 0x22 {
		return false
	}
	if call.Operand == c.dispatch {
		return true
	}
	// Allow a wrapper that saves status and DB before calling the interpreter.
	if !p.enter(entries) {
		return false
	}
	p.take(0x08)
	p.take(0xe2)
	p.take(0x8b)
	j := p.peek()
	return j != nil && j.Opcode == 0x20 && j.Address&0xff0000|j.Operand == c.dispatch
}

// Script bank sources must write the very variable that supplied DB.
// In addition to a literal bank/index pair, recognize a ROM bank byte
// adjacent to the word passed in X. For indexed records, five increments,
// for example, mean a stride of five, independent of the table contents.
func (c *commandStream) source(p pushedPath, entries map[decoder.DecodeKey]*decoder.Graph) {
	i := p.peek()
	if i == nil || p.k.X != 0 {
		return
	}
	if !c.indexed {
		if i.Opcode == 0xa9 && p.k.M == 0 && p.take(0xa9) != nil {
			if s := p.take(0x95); s != nil && s.Operand == c.slot {
				bank := c.bank
				c.banks[bank] = append(c.banks[bank], uint16(i.Operand))
			}
		}
		return
	}
	if i.Opcode == 0x8e {
		if i.Operand != c.slot && i.Operand+1 != c.slot && p.take(0x8e) != nil && c.calledBy(p, entries) {
			if c.saved == nil {
				c.saved = map[uint32]bool{}
			}
			c.saved[i.Operand] = true
		}
		return
	}
	if p.k.M != 1 {
		return
	}
	add := func(b byte, off uint16) bool {
		if uint32(c.base)+uint32(off) > 65535 || c.repo.code.Relocated(decoder.Address24(b, c.base+off)) || !c.repo.code.Contains(c.repo.image, b, c.base+off) {
			return false
		}
		if _, ok := c.handlers[c.byteAt(b, c.base+off)]; !ok {
			return false
		}
		c.banks[b] = append(c.banks[b], off)
		return true
	}
	switch i.Opcode {
	case 0xa9:
		a := commandOps(&p, 0xa9, 0xa2, 0x8d, 0x8e)
		if a != nil && a[2].Operand == c.slot {
			add(byte(i.Operand), uint16(a[1].Operand))
		}
	case 0xaf, 0xbf:
		a := commandOps(&p, i.Opcode, 0x8d, 0xc2)
		if a == nil || a[1].Operand != c.slot || p.k.M != 0 {
			return
		}
		if p.take(0xad) != nil && p.take(0x48) == nil {
			return
		}
		word := p.take(i.Opcode)
		if word == nil || word.Operand+2 != i.Operand {
			return
		}
		stride := 0
		if i.Opcode == 0xaf {
			if p.take(0xaa) == nil {
				return
			}
		} else {
			if commandOps(&p, 0x48, 0xbf, 0x8d) == nil {
				return
			}
			for p.take(0xe8) != nil {
				stride++
			}
			if stride < 3 || commandOps(&p, 0x8e, 0xfa) == nil {
				return
			}
		}
		if !c.calledBy(p, entries) {
			return
		}
		end := c.repo.romRecordLimit(word.Operand)
		for n := 0; n < 256; n++ {
			pc := word.Operand + uint32(n*stride)
			if pc+3 > end {
				break
			}
			record := c.repo.romRecordAt(pc, 3)
			if record == nil || !add(record[2], binary.LittleEndian.Uint16(record)) || stride == 0 {
				break
			}
		}
	}
}

func (c *commandStream) byteAt(bank byte, pc uint16) byte {
	offset, err := c.repo.code.Offset(c.repo.image, bank, pc)
	if err != nil || offset >= len(c.repo.image) {
		return 0
	}
	return c.repo.image[offset]
}

// Distinguish a handler installing a 24-bit callback from an ordinary
// operand reader. Both subroutines must load from this stream at matching
// offsets, using the same cursor as the fetch, and preserve the object index.
func (c *commandStream) callback(p pushedPath, entries map[decoder.DecodeKey]*decoder.Graph, fields []decoder.RTLCallbackField) commandOperand {
	var no commandOperand
	if c.indexed {
		return no
	}
	p.take(0xc2)
	if p.k.M != 0 {
		return no
	}
	read := func() *cpu65816.Instruction {
		helper := p
		if p.take(0x20) == nil || !helper.enter(entries) {
			return nil
		}
		a := commandOps(&helper, 0xda, 0x5a, 0xb4, 0xbb, 0xbf, 0x7a, 0xfa)
		if a == nil || a[2].Operand != c.slot || helper.peek() == nil || helper.peek().Opcode != 0x60 {
			return nil
		}
		return a[4]
	}
	lo := read()
	word := p.take(0x95)
	if lo == nil || word == nil || word.M != 0 || p.take(0xe2) == nil || p.k.M != 1 {
		return no
	}
	hi := read()
	bank := p.take(0x95)
	if hi == nil || bank == nil || bank.M != 1 || word.Operand+2 != bank.Operand || lo.Operand+2 != hi.Operand {
		return no
	}
	offset := lo.Operand - decoder.Address24(c.bank, c.base)
	if offset == 0 || offset > 255 {
		return no
	}
	for _, f := range fields {
		if !f.Long && f.Base == word.Operand {
			return commandOperand{offset: offset, field: f.Base, kind: "stream-callback"}
		}
	}
	return no
}

// A stream can contain the same byte inside an operand. A speculative
// callback therefore also needs a decoded prologue that initializes
// this cursor or another known callback field with a literal word.
func (c *commandStream) initializes(pc uint32, rtl decoder.DecodeKey, fields []decoder.RTLCallbackField) bool {
	k := decoder.DecodeKey{PC: pc, M: rtl.M, X: rtl.X}
	b := byte(pc >> 16)
	var word bool
	for range 12 {
		at, err := c.repo.code.Offset(c.repo.image, b, uint16(k.PC))
		if err != nil {
			return false
		}
		i, err := cpu65816.DecodeMapped(c.repo.image, c.repo.code, at, uint16(k.PC), b, k.M, k.X)
		if err != nil || i == nil || !c.repo.code.Contiguous(c.repo.image, b, uint16(k.PC), at, int(i.Length)) ||
			c.repo.autorouteWindowBlocked(b, uint16(k.PC), int(i.Length), c.repo.nativeReturnBarriers) {
			return false
		}
		switch i.Opcode {
		case 0x95:
			if word && k.M == 0 && k.X == 0 {
				if i.Operand == c.slot {
					return true
				}
				for _, f := range fields {
					if !f.Long && i.Operand == f.Base {
						return true
					}
				}
			}
		case 0xa9, 0xb5, 0xc2, 0xe2:
		default:
			return false
		}
		word = i.Opcode == 0xa9 && k.M == 0
		k = decoder.PostState(i, k)
		k.PC += uint32(i.Length)
		if k.PC>>16 != uint32(b) {
			return false
		}
	}
	return false
}

// Restricted snippet verifier. A rooted command may return to another
// stream location. A candidate between roots must also point back at its
// own end. Every exit must explicitly set the 16-bit resume register. An
// arbitrary RTL byte inside an operand or another snippet is not evidence.
func (c *commandStream) snippet(bank byte, pc uint16, rtl decoder.DecodeKey) ([]uint16, []uint16, bool) {
	g, err := decoder.DecodeFunction(c.repo.image, bank, pc, rtl.M, rtl.X, decoder.Options{
		Code: c.repo.code, DataRegions: c.repo.allDataRegions, MaxInstructions: 128})
	if err != nil || len(g.Order) == 0 {
		return nil, nil, false
	}
	load := byte(0xa9)
	if c.indexed {
		load = 0xa2
	}
	var resumes, covered []uint16
	ends := map[uint16]bool{}
	for _, k := range g.Order {
		d := g.Instructions[k]
		i := d.Instruction
		pos := uint16(k.PC)
		if pos < pc || int(pos)+int(i.Length) > 65535 || c.repo.autorouteWindowBlocked(bank, pos, int(i.Length), c.repo.nativeReturnBarriers) {
			return nil, nil, false
		}
		for n := range i.Length {
			covered = append(covered, pos+uint16(n))
		}
		switch i.Mnemonic {
		case "RTL":
			if pos == pc {
				return nil, nil, false
			}
			ends[pos+1] = true
			continue
		case "BRK", "WDM", "COP", "PLP", "XCE", "TXS", "TCS":
			return nil, nil, false
		}
		if len(d.Successors) == 0 || len(i.DispatchEntries) != 0 || i.Mode == cpu65816.INDIRX || i.Mode == cpu65816.INDIR {
			return nil, nil, false
		}
		for _, s := range d.Successors {
			dest := g.Instructions[s]
			if dest == nil {
				return nil, nil, false
			}
			if dest.Instruction.Opcode != 0x6b {
				continue
			}
			if i.Opcode != load || i.Length != 3 || i.Operand+uint32(c.base) > 65535 {
				return nil, nil, false
			}
			resumes = append(resumes, c.base+uint16(i.Operand))
		}
	}
	for _, next := range resumes {
		if slices.Contains(covered, next) {
			return nil, nil, false
		}
	}
	return resumes, covered, slices.ContainsFunc(resumes, func(v uint16) bool { return ends[v] })
}

// Learn fixed advances along unique decoded paths. An unknown call,
// branch, partial cursor update or computed exit ends this proof.
func (c *commandStream) advance(p pushedPath) int {
	n := 0
	for range 64 {
		if p.k.PC == c.dispatch {
			return n
		}
		i := p.peek()
		if i == nil || i.X != 0 {
			return 0
		}
		if i.Opcode == 0x4c {
			if p.k.PC&0xff0000|i.Operand == c.dispatch {
				return n
			}
			if !p.enter(nil) {
				return 0
			}
			continue
		}
		if i.Mode == cpu65816.DPX && (i.Operand == c.slot || i.Operand+1 == c.slot || i.Operand == c.slot+1) {
			if i.Operand != c.slot || i.M != 0 {
				return 0
			}
			if p.take(0xf6) != nil {
				n++
				continue
			}
			a := commandOps(&p, 0xb5, 0x18, 0x69, 0x95) // load cursor, CLC, ADC #size, store
			if a == nil || a[3].Operand != c.slot {
				return 0
			}
			n += int(a[2].Operand)
			continue
		}
		switch i.Mnemonic {
		case "LDA", "ORA", "AND", "EOR", "ADC", "SBC", "CLC", "SEC", "CMP", "SEP", "REP", "NOP":
		case "STA", "STZ":
			if i.Mode != cpu65816.DPX {
				return 0
			}
		default:
			return 0
		}
		if p.take(i.Opcode) == nil {
			return 0
		}
	}
	return 0
}

// Follow known command boundaries before accepting any independent inline
// witness from a gap. Only a paired stream word and bank loaded by a handler
// and passed back to this same dispatcher can introduce another script bank.
func (c *commandStream) scan(entries map[decoder.DecodeKey]*decoder.Graph, fields []decoder.RTLCallbackField) ([]indirectRoot, []string) {
	inline := map[byte]decoder.DecodeKey{}
	effects := map[byte]commandEffects{}
	for op, p := range c.handlers {
		if rtl, ok := c.inline(p); ok {
			inline[op] = rtl
		} else if c.indexed {
			fx := c.indexedEffects(op, p, entries, fields)
			if fx.far && fx.step == 0 {
				fx.step = c.nestedAdvance(p, fx.jump)
			}
			effects[op] = fx
		} else {
			effects[op] = commandEffects{operand: c.callback(p, entries, fields), step: uint32(c.advance(p))}
		}
	}
	var result []indirectRoot
	var notes []string
	var work []uint32
	banks := slices.Sorted(maps.Keys(c.banks))
	for _, b := range banks {
		for _, off := range c.banks[b] {
			if uint32(c.base)+uint32(off) <= 65535 {
				work = append(work, decoder.Address24(b, c.base+off))
			}
		}
	}
	seen := map[uint32]bool{}
	covered := map[uint32]bool{}
	failed := map[[2]byte]bool{}
	visit := func(pc uint32, rooted bool) {
		bank, pos := byte(pc>>16), uint16(pc)
		if covered[pc] || seen[pc] || c.repo.code.Relocated(pc) || !c.repo.code.Contains(c.repo.image, bank, pos) {
			return
		}
		op := c.byteAt(bank, pos)
		fx := effects[op]
		if rtl, ok := inline[op]; ok && pos != 65535 {
			exits, body, local := c.snippet(bank, pos+1, rtl)
			if len(exits) != 0 && (local || rooted) {
				kind := "inline-offset"
				if c.indexed {
					kind = "inline-index"
				}
				result = append(result, indirectRoot{decoder.Variant{Address: pc + 1, M: rtl.M, X: rtl.X}, rtl.PC, pc, kind})
				for _, off := range exits {
					work = append(work, decoder.Address24(bank, off))
				}
				for _, b := range body {
					covered[decoder.Address24(bank, b)] = true
				}
				seen[pc] = true
				return
			}
		}
		if v := fx.operand; v.offset != 0 && (rooted || v.kind == "stream-callback") && uint32(pos)+v.offset+2 <= 65535 {
			if record := c.repo.romRecordAt(pc+v.offset, 3); record != nil {
				word := binary.LittleEndian.Uint16(record)
				if v.adjust {
					word++
				}
				target := decoder.Address24(record[2], word)
				emit := func(rtl decoder.DecodeKey) {
					if v.kind == "stream-callback" && !c.initializes(target, rtl, fields) {
						return
					}
					result = append(result, indirectRoot{decoder.Variant{Address: target, M: rtl.M, X: rtl.X}, rtl.PC, pc, v.kind})
				}
				if v.kind == "stream-call" {
					emit(v.rtl)
				} else {
					for _, f := range fields {
						if !f.Long && f.Base == v.field {
							emit(f.RTL)
						}
					}
				}
			}
		}
		if !rooted {
			return
		}
		seen[pc] = true
		if fx.step > 0 && uint32(pos)+fx.step <= 65535 {
			work = append(work, pc+fx.step)
		}
		if fx.jump > 0 && uint32(pos)+fx.jump+2 <= 65535 {
			size := uint32(2)
			if fx.far {
				size++
			}
			if r := c.repo.romRecordAt(pc+fx.jump, size); r != nil {
				b, off := bank, binary.LittleEndian.Uint16(r)
				if fx.far {
					b = r[2]
				}
				if uint32(c.base)+uint32(off) <= 65535 {
					at := decoder.Address24(b, c.base+off)
					if _, ok := c.handlers[c.byteAt(b, c.base+off)]; ok && !c.repo.code.Relocated(at) && c.repo.code.Contains(c.repo.image, b, c.base+off) {
						if !slices.Contains(banks, b) {
							banks = append(banks, b)
						}
						work = append(work, at)
						return
					}
				}
			}
		} else if !fx.partial && fx.step > 0 && uint32(pos)+fx.step <= 65535 {
			return
		}
		key := [2]byte{bank, op}
		if !failed[key] {
			why := "unknown advance or exit"
			if fx.partial && fx.step > 0 {
				why = "known advance on one path, unresolved call on another"
			}
			notes = append(notes, fmt.Sprintf("dispatch $%06X command $%02X at $%06X: %s", c.dispatch, op, pc, why))
			failed[key] = true
		}
	}
	// A bank is inspected only after a genuine source or a rooted transfer.
	// Drain every newly witnessed continuation before scanning further.
	drain := func() {
		for len(work) != 0 {
			n := len(work) - 1
			pc := work[n]
			work = work[:n]
			visit(pc, true)
		}
	}
	drain()
	for j := 0; j < len(banks); j++ {
		b := banks[j]
		for i := uint32(c.base); i < 65536; i++ {
			visit(decoder.Address24(b, uint16(i)), false)
			drain()
		}
	}
	return result, notes
}

func discoverCommandStreams(repo *repository, graphs []*decoder.Graph, tables []pushedTable) ([]indirectRoot, []string) {
	// Discovery workers finish in arbitrary order. Prefer the same witness
	// when several graph entries share a decoder path.
	graphs = slices.Clone(graphs)
	slices.SortFunc(graphs, func(a, b *decoder.Graph) int {
		return cmp.Or(cmp.Compare(a.Entry.PC, b.Entry.PC), cmp.Compare(a.Entry.M, b.Entry.M), cmp.Compare(a.Entry.X, b.Entry.X))
	})
	entries := make(map[decoder.DecodeKey]*decoder.Graph, len(graphs))
	options := decoder.Options{Code: repo.code, DataRegions: repo.allDataRegions, NativeReturnBarriers: repo.nativeReturnBarriers}
	var fields []decoder.RTLCallbackField
	var sources []pushedPath
	for _, g := range graphs {
		entries[g.Entry] = g
		fields = append(fields, decoder.RTLCallbackFields(g, options)...)
		for _, k := range g.Order {
			switch g.Instructions[k].Instruction.Opcode {
			case 0xa9, 0xaf, 0xbf, 0x8e:
				sources = append(sources, pushedPath{repo, g, k})
			}
		}
	}
	slices.SortFunc(fields, func(a, b decoder.RTLCallbackField) int { return cmp.Compare(a.RTL.PC, b.RTL.PC) })
	var result []indirectRoot
	var notes []string
	seen := map[decoder.Variant]bool{}
	for _, g := range graphs {
		for _, k := range g.Order {
			key := decoder.Variant{Address: k.PC, M: k.M, X: k.X}
			if k.X != 0 || seen[key] {
				continue
			}
			var c *commandStream
			p := pushedPath{repo, g, k}
			switch g.Instructions[k].Instruction.Opcode {
			case 0xe2, 0xad:
				c = indexedCommands(p, entries)
			case 0xb4:
				for _, t := range tables {
					if t.Stream && t.Entry == g.Entry.PC {
						if c = fieldCommands(p, t, entries); c != nil {
							break
						}
					}
				}
			}
			if c == nil || len(c.handlers) == 0 {
				continue
			}
			seen[key] = true
			for _, src := range sources {
				c.source(src, entries)
			}
			for b, off := range c.banks {
				slices.Sort(off)
				c.banks[b] = slices.Compact(off)
			}
			roots, unknown := c.scan(entries, fields)
			result = append(result, roots...)
			notes = append(notes, unknown...)
		}
	}
	slices.SortFunc(result, func(a, b indirectRoot) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Site, b.Site), cmp.Compare(a.Target.Address, b.Target.Address), cmp.Compare(a.Target.M, b.Target.M), cmp.Compare(a.Target.X, b.Target.X), cmp.Compare(a.Kind, b.Kind))
	})
	slices.Sort(notes)
	return slices.Compact(result), slices.Compact(notes)
}

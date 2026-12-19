package decoder

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
)

// A threshold selector chooses a record by comparing a value with successive
// unsigned words. Both fields are relative to the same incoming script X.
// They are only evidence for extra roots, never a bound on runtime dispatch.
type thresholdSelector struct {
	ladder, records uint32
	body            thresholdSpan
}

// thresholdAt works back from an open JMP (0,X) to the load defining X,
// then through its index calculation to the loop that advanced Y. Keep
// the ordinary index trace intact, including its fallback candidates.
func (t *indexTracer) thresholdAt(site DecodeKey) *thresholdSelector {
	jump := t.g.Instructions[site].Instruction
	if site.M != 0 || site.X != 0 || jump.Opcode != 0x7c || jump.Operand != 0 || len(jump.DispatchEntries) != 0 {
		return nil
	}
	at := site
	previous := func(op byte) *cpu65816.Instruction {
		pred := t.pred[at]
		if len(pred) != 1 {
			return nil // ambiguous reaching definition
		}
		d := t.g.Instructions[pred[0]]
		i := d.Instruction
		if i == nil || i.Opcode != op || (op != 0x90 && len(d.Successors) != 1) {
			return nil
		}
		next := pred[0]
		next.PC += uint32(i.Length)
		if next != at {
			return nil
		}
		at = pred[0]
		return i
	}

	load := previous(0xbe)                    // LDX abs,Y
	if load == nil || previous(0xa8) == nil { // TAY
		return nil
	}
	add := previous(0x65)                                             // ADC dp
	if add == nil || previous(0x98) == nil || previous(0x90) == nil { // TYA, BCC
		return nil
	}
	branch := t.g.Instructions[at]
	if previous(0xc8) == nil || previous(0xc8) == nil { // INY twice
		return nil
	}
	cmp := previous(0xd1) // CMP (dp),Y
	if cmp == nil || len(t.pred[at]) != 2 || len(branch.Successors) != 2 || !slices.Contains(branch.Successors, at) {
		return nil
	}
	// Both increments preserve carry. The fallthrough from BCC reaches
	// ADC with C=1 and Y already advanced past the matching word.
	first := 2 + 1 + load.Operand
	if add.Operand+2 > cmp.Operand && cmp.Operand+2 > add.Operand {
		return nil // overlapping scratch words
	}

	// Bind both direct-page reads to the same incoming script X. The
	// straight-line prefix can perform independent setup in either order.
	key := t.g.Entry
	var field *cpu65816.Instruction
	var base, pointer, zero, value bool
	for key != at {
		d := t.g.Instructions[key]
		if d == nil || d.Instruction == nil {
			return nil
		}
		i := d.Instruction
		next := key
		next.PC += uint32(i.Length)
		if len(d.Successors) != 1 || d.Successors[0] != next {
			return nil
		}
		switch {
		case i.Opcode == 0x86 && i.Operand == add.Operand && !base: // STX dp
			base = true
		case i.Opcode == 0xbd && field == nil: // LDA abs,X
			field = i
		case i.Opcode == 0x85 && i.Operand == cmp.Operand && field != nil && !pointer: // STA dp
			pointer = true
		case i.Opcode == 0xa0 && i.Operand == 0 && !zero: // LDY #0
			zero = true
		case i.Mnemonic == "LDA" && pointer && !value:
			value = true
		default:
			return nil
		}
		key = next
	}
	if !base || !pointer || !zero || !value || field.Operand < 2 || field.Operand+2 > first {
		return nil
	}
	start := t.g.Entry.PC & 0xffff
	end := (site.PC & 0xffff) + uint32(jump.Length)
	if end > 1<<16 || start >= end {
		return nil
	}
	return &thresholdSelector{field.Operand, first, thresholdSpan{start, end}}
}

// Bank-local half-open spans. Keep the end wide so $10000 cannot wrap.
type thresholdSpan struct{ start, end uint32 }

func (a thresholdSpan) overlaps(b thresholdSpan) bool {
	return a.start < b.end && b.start < a.end
}

// A complete ladder may be declared data. Never straddle a region boundary.
func (w *scriptWalker) thresholdData(bank byte, span thresholdSpan, ladder bool) bool {
	for _, r := range w.regions {
		region := thresholdSpan{uint32(r.Start), uint32(r.End)}
		if r.Bank == bank && span.overlaps(region) && (!ladder || span.start < region.start || span.end > region.end) {
			return false
		}
	}
	return true
}

func (w *scriptWalker) thresholdCount(bank byte, ladder uint32) int {
	last := uint32(1 << 16)
	for i := range scriptWalkListLimit {
		word, ok := w.word(bank, ladder+2*uint32(i))
		if !ok || uint32(word) >= last {
			return 0
		}
		if word == 0 {
			return i + 1
		}
		last = uint32(word)
	}
	return 0
}

// Validate the entire table before publishing any evidence. Repeated record
// pointers are legal. Partially overlapping words and data as code are not.
func (w *scriptWalker) thresholdTargets(bank byte, pos uint16, s *thresholdSelector) {
	start := uint32(pos)
	ptr, ok := w.word(bank, start+s.ladder)
	if !ok {
		return
	}
	count := w.thresholdCount(bank, uint32(ptr))
	if count == 0 {
		return
	}
	size := 2 * uint32(count)
	first := start + s.records
	script := thresholdSpan{start, first + size}
	ladder := thresholdSpan{uint32(ptr), uint32(ptr) + size}
	if script.end > 1<<16 || script.overlaps(ladder) || s.body.overlaps(script) || s.body.overlaps(ladder) ||
		!w.thresholdData(bank, script, false) || !w.thresholdData(bank, ladder, true) {
		return
	}
	var records [scriptWalkListLimit]thresholdSpan
	var targets [scriptWalkListLimit]uint16
	for i := range count {
		r, ok := w.word(bank, first+2*uint32(i))
		if !ok {
			return
		}
		record := thresholdSpan{uint32(r), uint32(r) + 2}
		if record.overlaps(script) || record.overlaps(ladder) || record.overlaps(s.body) || !w.thresholdData(bank, record, false) {
			return
		}
		for _, other := range records[:i] {
			if record != other && record.overlaps(other) {
				return
			}
		}
		pc, ok := w.word(bank, record.start)
		if !ok || !w.code(bank, pc) || targetIsPadding(w.image, bank, pc) {
			return
		}
		records[i], targets[i] = record, pc
	}
	for _, pc := range targets[:count] {
		entry := thresholdSpan{uint32(pc), uint32(pc) + 1}
		if entry.overlaps(script) || entry.overlaps(ladder) {
			return
		}
		for _, record := range records[:count] {
			if entry.overlaps(record) {
				return
			}
		}
		if w.handler(bank, pc, 0, 0) == nil {
			return
		}
	}
	for _, pc := range targets[:count] {
		w.targets[Address24(bank, pc)] = true
	}
}

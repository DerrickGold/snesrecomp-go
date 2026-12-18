package regen

import (
	"cmp"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// These are candidate roots only. The same numeric offset can designate
// different storage across graphs because D, DB and object indices are live.
// Never use this join to bypass a dispatch or establish dead code.
func discoverCallbackRecords(repo *repository, graphs []*decoder.Graph) []indirectRoot {
	o := decoder.Options{Code: repo.code, DataRegions: repo.allDataRegions, NativeReturnBarriers: repo.nativeReturnBarriers}
	fields := map[decoder.RTLCallbackField]bool{}
	literals := map[decoder.CallbackLiteral]bool{}
	copies := map[decoder.CallbackCopy]bool{}
	var selectors []decoder.RTLSelectorFact
	for _, g := range graphs {
		for _, f := range decoder.RTLCallbackFields(g, o) {
			fields[f] = true
		}
		for _, f := range decoder.RTLCallbackCopies(g, o) {
			copies[f] = true
		}
		for _, f := range decoder.RTLCallbackLiterals(g, o) {
			literals[f] = true
		}
		selectors = append(selectors, decoder.RTLSelectorFacts(g, o, true)...)
	}
	roots := map[indirectRoot]bool{}
	add := func(site decoder.DecodeKey, target, source uint32, kind string) {
		bank, pc := byte(target>>16), uint16(target)
		if pc == 0 || !repo.code.Contains(repo.image, bank, pc) || repo.autorouteWindowBlocked(bank, pc, 1, o.NativeReturnBarriers) {
			return
		}
		v := decoder.Variant{Address: target, M: site.M, X: site.X}
		roots[indirectRoot{Target: v, Site: site.PC, Source: source, Kind: kind}] = true
	}
	staged := map[uint32][]decoder.CallbackLiteral{}
	for l := range literals {
		if l.Store == 0x8d {
			staged[l.Field] = append(staged[l.Field], l)
			continue
		}
		for field := range fields {
			if callbackLayout(field, l.Store, l.Field) {
				add(field.RTL, l.Target, l.Source, "literal-field")
			}
		}
	}
	for c := range copies {
		for field := range fields {
			if !callbackLayout(field, c.Store, c.Field) {
				continue
			}
			if c.Stride == 0 {
				for _, l := range staged[c.Source] {
					add(field.RTL, l.Target, l.Source, "staged-field")
				}
				continue
			}
			repo.callbackPrefix(c.Source, c.Stride, c.Count, false, func(target, source uint32) {
				add(field.RTL, target, source, "record-field")
			})
		}
	}
	for _, r := range decoder.RTLSelectorRanges(selectors) {
		repo.callbackPrefix(r.Base, 6, uint32(r.Last)/2+1, true, func(target, source uint32) {
			add(r.RTL, target, source, "record-selector")
		})
	}
	out := make([]indirectRoot, 0, len(roots))
	for r := range roots {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b indirectRoot) int {
		return cmp.Or(cmp.Compare(a.Site, b.Site), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Target.Address, b.Target.Address), cmp.Compare(a.Target.M, b.Target.M), cmp.Compare(a.Target.X, b.Target.X), cmp.Compare(a.Kind, b.Kind))
	})
	return out
}

func callbackLayout(f decoder.RTLCallbackField, store byte, base uint32) bool {
	switch store {
	case 0x95: // STA dp,X
		return !f.Long && f.Base == base
	case 0x9f: // STA long,X
		return f.Long && f.Base == base
	case 0x99, 0x9d: // STA abs,Y or abs,X
		return uint32(uint16(f.Base)) == base && (!f.Long || f.Base>>16 == 0x7e || f.Base>>16 == 0x7f)
	}
	return false
}

// Both callback and pushed-return records must remain in the bank and
// inside a declared table, if present. Code and hook contracts end a scan.
func (repo *repository) romRecordLimit(base uint32) uint32 {
	end := base&0xff0000 + 0x10000
	bank := byte(base >> 16)
	for _, region := range repo.allDataRegions {
		if region.Bank == bank && region.Start <= uint16(base) && uint16(base) < region.End {
			end = min(end, decoder.Address24(bank, region.End))
		}
	}
	for _, span := range repo.nativeReturnBarriers {
		if span[1] >= base {
			end = min(end, span[0])
		}
	}
	return end
}

// Require a complete record in ROM, including selector padding. A code
// relocation describes where instructions execute, not a fixed data source.
func (repo *repository) romRecordAt(pc, stride uint32) []byte {
	bank := byte(pc >> 16)
	offset, err := repo.code.Offset(repo.image, bank, uint16(pc))
	if err != nil || !repo.code.Contiguous(repo.image, bank, uint16(pc), offset, int(stride)) || repo.code.Relocated(pc) {
		return nil
	}
	for i := range stride {
		if _, entry := repo.names[pc+i]; entry {
			return nil
		}
	}
	return repo.image[offset : offset+int(stride)]
}

// callbackPrefix reads an open record prefix. The selector arithmetic limits
// inspection, it is not a bound on runtime targets. Stop at invalid pointers,
// bank or mapping boundaries, barriers, and the first intervening code.
// Only the even-selector protocol allows a leading null slot.
func (repo *repository) callbackPrefix(base, stride, count uint32, allowNull bool, add func(uint32, uint32)) {
	end := repo.romRecordLimit(base)
	for i := uint32(0); i < count; i++ {
		pc := base + i*stride
		if pc+3 > end {
			break
		}
		// Only the address triple is read. The last record may lack
		// padding. Do not continue through intervening code, however.
		if i > 0 && repo.romRecordAt(pc-stride, stride) == nil {
			break
		}
		b := repo.romRecordAt(pc, 3)
		if b == nil {
			break
		}
		target := decoder.Address24(b[2], uint16(b[0])|uint16(b[1])<<8)
		if target == 0 && i == 0 && allowNull {
			continue
		}
		if uint16(target) == 0 || !repo.code.Contains(repo.image, b[2], uint16(target)) || repo.inDataRegion(b[2], uint16(target)) {
			break
		}
		if target >= base {
			if target < pc+3 {
				break
			}
			end = min(end, target)
		}
		add(target, pc)
	}
}

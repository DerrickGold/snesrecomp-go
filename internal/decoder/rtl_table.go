package decoder

import "github.com/DerrickGold/snesrecomp-go/internal/rom"

// PackedRTLTargets returns open decode roots for loops over (bank, lo, hi)
// triples. It never rewrites the RTL, assumes a closed set of selectors or
// claims a handler is actually reached. X may start after a null separator.
func PackedRTLTargets(image rom.Image, graph *Graph, options Options) []Variant {
	var roots []Variant
	seen := make(map[Variant]bool)
	add := func(v Variant) {
		if !seen[v] {
			seen[v] = true
			roots = append(roots, v)
		}
	}
	for _, key := range graph.Order {
		if key.M != 0 || key.X != 0 || graph.Instructions[key].Instruction.Opcode != 0xbf {
			continue
		}
		table, rtl, ok := packedRTLLoop(image, graph, key, options)
		if !ok {
			continue
		}
		// Bound speculation even when an index has no statically known upper
		// bound. Stop before handlers, mapping holes or declared data targets.
		end := min((table&0xff0000)+0x10000, table+256*3)
		// A declared data region can bound the table itself. Never read
		// across its end or through an authored code/hook override.
		for _, region := range options.DataRegions {
			if region.Bank == byte(table>>16) && uint16(table) >= region.Start && uint16(table) < region.End {
				end = min(end, Address24(region.Bank, region.End))
			}
		}
		for _, span := range options.NativeReturnBarriers {
			if span[1] >= table {
				end = min(end, span[0])
			}
		}
		if table>>16 == key.PC>>16 {
			for start := range options.SiblingEntryPCs {
				if start >= uint16(table) {
					end = min(end, Address24(byte(table>>16), start))
				}
			}
		}
		for pc := table; pc+3 <= end; pc += 3 {
			bank, at := byte(pc>>16), uint16(pc)
			offset, err := options.Code.Offset(image, bank, at)
			if err != nil || !options.Code.Contiguous(image, bank, at, offset, 3) {
				break
			}
			v := image[offset : offset+3]
			target := Address24(v[0], uint16(v[1])|uint16(v[2])<<8)
			if target == 0 {
				continue
			}
			if (target >= table && target < pc+3) ||
				!options.Code.Contains(image, v[0], uint16(target)) ||
				inDataRegion(options.DataRegions, v[0], uint16(target)) {
				break
			}
			if target >= table && target < end {
				end = target
			}
			if !nativeReturnBlocked(target, target, options) {
				add(Variant{Address: target, M: rtl.M, X: rtl.X})
			}
		}
		// The continuation uses the callee's live status, even if the table
		// prefix is empty or populated at run time.
		for m := uint8(0); m < 2; m++ {
			for x := uint8(0); x < 2; x++ {
				add(Variant{Address: rtl.PC + 1, M: m, X: x})
			}
		}
	}
	return roots
}

// rtlSequence matches a contiguous decoded fallthrough path. BEQ is the
// only internal branch admitted by these contracts. Other entries can join
// that path because the results are candidates, never unconditional edges.
func rtlSequence(graph *Graph, head DecodeKey, options Options, ops []byte, args []uint32) (DecodeKey, bool) {
	key := head
	for i, op := range ops {
		d := graph.Instructions[key]
		if d == nil || d.Instruction.Opcode != op {
			return DecodeKey{}, false
		}
		args[i] = d.Instruction.Operand
		next := key.PC + uint32(d.Instruction.Length)
		if (next-1)>>16 != head.PC>>16 {
			return DecodeKey{}, false
		}
		if i+1 == len(ops) {
			return key, !nativeReturnBlocked(head.PC, next-1, options)
		}
		n := 1
		if op == 0xf0 {
			n = 2
		}
		if len(d.Successors) != n || d.Successors[0].PC != next {
			return DecodeKey{}, false
		}
		key = d.Successors[0]
	}
	return DecodeKey{}, false
}

// Follow the decoded fallthrough, including the two width changes around
// the synthetic return frame. The two temporary words must not overlap.
func packedRTLLoop(image rom.Image, graph *Graph, head DecodeKey, options Options) (uint32, DecodeKey, bool) {
	ops := [...]byte{
		0xbf, 0x85, 0xbf, 0x85, 0x05, 0xf0, // LDA.l table,X / STA dp / LDA.l table+1,X / STA dp / ORA dp / BEQ
		0xda, 0xe2, 0xa9, 0x48, 0xc2, 0xa9, 0x48, // PHX / SEP / LDA #bank / PHA / REP / LDA #return-1 / PHA
		0xe2, 0xa5, 0x48, 0xa6, 0xca, 0xda, 0x6b, // SEP / LDA dp / PHA / LDX dp / DEX / PHX / RTL
	}
	var args [len(ops)]uint32
	key, ok := rtlSequence(graph, head, options, ops[:], args[:])
	if !ok {
		return 0, DecodeKey{}, false
	}
	table, bankDP, addrDP := args[0], args[1], args[3]
	if args[2] != table+1 || (bankDP < addrDP+2 && addrDP < bankDP+2) ||
		args[4] != bankDP || args[14] != bankDP || args[16] != addrDP {
		return 0, DecodeKey{}, false
	}
	rtl := key.PC
	if args[7] != 0x20 || args[10] != 0x20 || args[13] != 0x20 ||
		args[8] != rtl>>16 || args[11] != uint32(uint16(rtl)) || key.M != 1 || key.X != 0 {
		return 0, DecodeKey{}, false
	}
	// The post-RTL continuation is normally absent from the graph. Check
	// REP #$20 / PLX / INX x3 / BRA head, followed by the null exit RTL.
	pc := rtl + 1
	for _, op := range [...]byte{0xc2, 0xfa, 0xe8, 0xe8, 0xe8, 0x80, 0x6b} {
		if pc>>16 != head.PC>>16 {
			return 0, DecodeKey{}, false
		}
		ins := decodeCandidate(options.Code, image, byte(pc>>16), uint16(pc), 0, 0)
		if ins == nil || ins.Opcode != op || (op == 0xc2 && ins.Operand != 0x20) ||
			(op == 0x80 && uint16(ins.Operand) != uint16(head.PC)) ||
			(op == 0x6b && uint16(args[5]) != uint16(pc)) {
			return 0, DecodeKey{}, false
		}
		pc += uint32(ins.Length)
	}
	return table, key, !nativeReturnBlocked(head.PC, pc-1, options)
}

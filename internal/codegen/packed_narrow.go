package codegen

// Shared address forms need three selector bits. Store the low offset byte
// first. Bits 3..6 of the selector hold the next nibble for offsets below
// 4096. Bit 7 means a full high byte follows. Neither form reads ahead.
func appendAddress(dst []byte, offset, form uint32) []byte {
	if offset < 4096 {
		return append(dst, byte(offset), byte(form|(offset>>8)<<3))
	}
	return append(dst, byte(offset), byte(form|128), byte(offset>>8))
}

const packedAddressReader = `
static NOINLINE uint32 sr_packed_address(CpuState *cpu, const uint8 *p, uint8 mode) {
    uint32 high = (mode & 128u) ? p[2] : (mode >> 3);
    uint32 n = p[0] | (high << 8);
    if (mode & 1u) n += cpu->X;
    if (mode & 2u) n += cpu->Y;
    if (mode & 4u) return ((uint32)cpu->DB << 16) + n;
    return (uint16)(cpu->D + n);
}
`

// Keep operand elision and byte-width offsets when tagging cannot save space.
// Fused instructions have independently specialized argument slots.
func hasFixedAddress(op CompactRunOp, widths []int) bool {
	if op.pair != nil {
		return hasFixedAddress(op.pair[0], widths) || hasFixedAddress(op.pair[1], widths[len(op.pair[0].args):])
	}
	i := op.addressMode
	return i != 0 && widths[i-1]+widths[i] <= 2
}

// Use the same layout for branch range analysis and the final record.
func appendRunInstruction(dst []byte, operation CompactRunOp, id uint32, widths []int, escapeBytes int) []byte {
	if id < 255 {
		dst = append(dst, byte(id))
	} else if escapeBytes == 1 {
		dst = append(dst, 255, byte(id-255))
	} else {
		dst = append(dst, 255, byte(id), byte(id>>8))
	}

	if operation.pair == nil {
		dst = appendRunStep(dst, operation, widths)
	} else {
		for _, step := range operation.pair {
			dst = appendRunStep(dst, step, widths)
			widths = widths[len(step.args):]
		}
	}
	return dst
}

func appendRunStep(dst []byte, op CompactRunOp, widths []int) []byte {
	if hasFixedAddress(op, widths) {
		op.addressMode = 0
	}
	for slot := 0; slot < len(op.args); slot++ {
		if slot+1 == op.addressMode {
			dst = appendAddress(dst, op.args[slot].value, op.args[slot+1].value)
			slot++
			continue
		}
		for j := 0; j < widths[slot]; j++ {
			dst = append(dst, byte(op.args[slot].value>>uint(8*j)))
		}
	}
	return dst
}

// Select the displacement width once per handler. Initially every branch
// costs two bytes. Removing bytes between a source and destination can
// only reduce the magnitude of their separation. Native span prefixes and
// all extension bytes are already present in this upper bound.
func narrowBranches(names []string, runs map[string]compactRun, ids map[string]uint32, widths map[string][]int, spans spanTable, escapeBytes int) {
	wide := map[string]bool{}
	for i, name := range names {
		ops := runs[name].ops
		if !linkedRun(ops) {
			continue
		}
		starts := make([]int, len(ops)+1)
		var buf []byte
		for j, op := range ops {
			starts[j] = len(buf)
			buf = spans.prefix(buf, i, j)
			buf = appendRunInstruction(buf, op, ids[op.key], widths[op.key], escapeBytes)
		}
		starts[len(ops)] = len(buf)
		for j, op := range ops {
			if op.relative {
				diff := starts[op.args[0].value] - starts[j+1]
				if diff < -128 || diff > 127 {
					wide[op.key] = true
				}
			}
		}
	}
	for _, name := range names {
		for _, op := range runs[name].ops {
			if op.relative && !wide[op.key] {
				widths[op.key][0] = 1
			}
		}
	}
}

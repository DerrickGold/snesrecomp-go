package emitter

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Recognition uses typed operations inside one decoded CFG block. Each fused
// transaction owns complete instructions, so no temporary escapes its scope.
func lowerDSP1Projection(instructions []instructionIR) []instructionIR {
	result := make([]instructionIR, 0, len(instructions))
	for i := 0; i < len(instructions); {
		if operation, count := projectionTransaction(instructions[i:]); count > 0 {
			entry := instructions[i]
			entry.ops = []ir.Op{operation}
			result = append(result, entry)
			i += count
			continue
		}
		entry := instructions[i]
		ops := append([]ir.Op(nil), entry.ops...)
		for j, operation := range ops {
			if read, ok := operation.(ir.Read); ok && read.Seg.Kind == ir.AbsoluteBank &&
				(read.Seg.Offset == 0x6000 || read.Seg.Offset == 0x7000) && read.Seg.Index == nil &&
				read.Seg.AddressParameter == nil && read.SitePC == 0 && read.SiteParameter == nil &&
				(read.Width == 1 || read.Width == 2) {
				ops[j] = ir.DSP1ProjectionRead{Read: read}
			}
		}
		entry.ops = ops
		result = append(result, entry)
		i++
	}
	return result
}

func projectionTransaction(instructions []instructionIR) (ir.DSP1Projection, int) {
	var ops []ir.Op
	ports := 0
	for i, instruction := range instructions {
		decoded := instruction.decoded.Instruction
		if len(decoded.DispatchEntries) != 0 || decoded.DispatchOpen || decoded.DispatchKind != "" || decoded.NativeReturnTable != nil {
			break
		}
		for _, operation := range instruction.ops {
			if write, ok := operation.(ir.Write); ok && ir.DSP1DataPort(write.Seg) {
				width := 2
				if ports == 0 {
					width = 1
				}
				if write.Width != width {
					return ir.DSP1Projection{}, 0
				}
				ports++
			} else if !ir.ProjectionPayloadSafe(operation) {
				return ir.DSP1Projection{}, 0
			}
			ops = append(ops, operation)
		}
		// Start on the command store's instruction, after its value is ready.
		if i == 0 && ports != 1 {
			break
		}
		if ports == 4 {
			return ir.DSP1Projection{Ops: ops}, i + 1
		}
		if ports > 4 {
			break
		}
	}
	return ir.DSP1Projection{}, 0
}

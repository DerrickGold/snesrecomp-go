package codegen

import (
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func emitDSP1ProjectionRead(op ir.DSP1ProjectionRead) ([]string, error) {
	if !ir.IsDSP1ProjectionRead(op.Read) {
		return nil, fmt.Errorf("invalid DSP-1 projection read: %+v", op.Read)
	}
	bank, _, err := addressExpression(op.Seg)
	if err != nil {
		return nil, err
	}
	return []string{fmt.Sprintf("uint%d %s = sr_dsp1_project06_read(cpu, %s, 0x%04xu, %du);", op.Width*8, valueName(op.Out), bank, op.Seg.Offset, op.Width)}, nil
}

func emitDSP1Projection(context *Context, op ir.DSP1Projection) ([]string, error) {
	return emitProjection(context, op, false)
}

func emitProjection(context *Context, op ir.DSP1Projection, shareNZ bool) ([]string, error) {
	lines := []string{"{", "struct Dsp1 *_projection_device = NULL;", "uint16 _projection_x = 0, _projection_y = 0;"}
	port := 0
	for i := 0; i < len(op.Ops); i++ {
		if shareNZ {
			if call, n := compactNZ(op.Ops[i:]); n != 0 {
				lines = append(lines, call)
				i += n - 1
				continue
			}
		}
		operation := op.Ops[i]
		write, isWrite := operation.(ir.Write)
		if !isWrite || !ir.DSP1DataPort(write.Seg) {
			body, err := EmitOperation(context, operation)
			if err != nil {
				return nil, err
			}
			lines = append(lines, body...)
			continue
		}
		value := valueName(write.Src)
		fallback, err := EmitOperation(context, write)
		if err != nil {
			return nil, err
		}
		switch port {
		case 0:
			lines = append(lines, fmt.Sprintf("_projection_device = sr_dsp1_project06_begin(cpu, (uint8)%s);", value))
		case 1:
			lines = append(lines, fmt.Sprintf("if (_projection_device) _projection_x = %s;", value))
		case 2:
			lines = append(lines, fmt.Sprintf("if (_projection_device) _projection_y = %s;", value))
		case 3:
			lines = append(lines, fmt.Sprintf("if (_projection_device) sr_dsp1_project06_submit(_projection_device, _projection_x, _projection_y, %s);", value))
		}
		lines = append(lines, "if (!_projection_device) {")
		lines = append(lines, fallback...)
		lines = append(lines, "}")
		port++
	}
	return append(lines, "}"), nil
}

// The guarded path has no observable memory operations between input words.
// Keep this in the second template pass so packed IDs and operands stay stable.
func emitGuardedProjection(op ir.DSP1Projection) ([]string, error) {
	slow, err := emitProjection(&Context{}, op, true)
	if err != nil || len(op.Ops) < 2 {
		return slow, err
	}
	load, ok := op.Ops[0].(ir.ReadReg)
	cmd, store := op.Ops[1].(ir.Write)
	if !ok || load.Reg != ir.A || !store || !ir.DSP1DataPort(cmd.Seg) || cmd.Width != 1 || cmd.Src != load.Out {
		return slow, nil
	}
	payload, ok := ir.GuardedProjection(op.Ops[2:])
	if !ok {
		return slow, nil
	}
	// Use the same accumulator read as the bus path. The helper
	// validates D, X, observers, cart mapping and firmware state.
	command, err := EmitOperation(&Context{}, load)
	if err != nil {
		return nil, err
	}
	lines := []string{"#if SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING", "{"}
	lines = append(lines, command...)
	lines = append(lines, fmt.Sprintf("struct Dsp1 *_projection_device = sr_dsp1_project06_begin(cpu, (uint8)%s);", valueName(load.Out)),
		"if (_projection_device) {", "uint16 _projection_x, _projection_y;")
	port := 0
	for _, step := range payload {
		if w, ok := step.(ir.Write); ok && ir.DSP1DataPort(w.Seg) {
			dst := []string{"_projection_x = %s;", "_projection_y = %s;", "sr_dsp1_project06_submit(_projection_device, _projection_x, _projection_y, %s);"}[port]
			lines = append(lines, fmt.Sprintf(dst, valueName(w.Src)))
			port++
			continue
		}
		body, e := EmitOperation(&Context{}, step)
		if e != nil {
			return nil, e
		}
		lines = append(lines, body...)
	}
	lines = append(lines, "} else {")
	for i := 1; i < len(op.Ops); i++ {
		if call, n := compactNZ(op.Ops[i:]); n != 0 {
			lines = append(lines, call)
			i += n - 1
			continue
		}
		body, e := EmitOperation(&Context{}, op.Ops[i])
		if e != nil {
			return nil, e
		}
		lines = append(lines, body...)
	}
	lines = append(lines, "}", "}", "#else")
	lines = append(lines, slow...)
	return append(lines, "#endif"), nil
}

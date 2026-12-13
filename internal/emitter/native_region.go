package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Look at a prefix of complete instructions in a single basic block. Keep
// entry checks, return ownership, dispatch sites and scheduler boundaries
// in the enclosing native function. Use a bounded, register-sized ABI.
func nativeRegion(ctx *codegen.Context, code []instructionIR) (string, int) {
	template, n := regionTemplate(code, ctx.Compact != nil && ctx.Compact.Semantic.Proofs)
	if n != 0 {
		ctx.CurrentSite = code[0].decoded.Instruction.Address & 0xffffff
		if call, ok := ctx.CompactRegion(template, n); ok {
			return call, n
		}
	}
	return "", 0
}

func nativeRegionTemplate(code []instructionIR) (ir.Template, int) {
	return regionTemplate(code, false)
}

func regionTemplate(code []instructionIR, proofs bool) (ir.Template, int) {
	bind := ir.BindTemplate
	if proofs {
		bind = ir.BindProofTemplate
	}
	const minLength, maxLength = 4, 12
	if len(code) < minLength {
		return ir.Template{}, 0
	}
	var ops []ir.Op
	var end [maxLength]int
	n := 0
scan:
	for _, item := range code[:min(len(code), maxLength)] {
		if dispatchBoundary(item) || len(item.ops) == 0 {
			break
		}
		for _, raw := range item.ops {
			switch op := raw.(type) {
			case ir.Read:
				if op.SitePC != 0 || op.SiteParameter != nil {
					break scan
				}
			case ir.ReadReg:
				if !ir.IsGeneralRegister(op.Reg) {
					break scan
				}
			case ir.WriteReg:
				if !ir.IsGeneralRegister(op.Reg) {
					break scan
				}
			case ir.Transfer, ir.IncReg, ir.Alu, ir.Shift, ir.ShiftRun:
				if _, ok := ir.LocalRegisterEffect(raw); !ok {
					break scan
				}
			case ir.BitTest:
				if !proofs {
					break scan
				}
			case ir.SetFlag:
				if op.Flag != ir.C {
					break scan
				}
			case ir.Write, ir.ConstI, ir.SetNZ:
			default:
				break scan
			}
		}
		ops = append(ops, item.ops...)
		end[n] = len(ops)
		n++
	}
	// Longest representable prefix only. Do not record every suffix of
	// every length as a separate candidate.
	for ; n >= minLength; n-- {
		template, ok := bind(ops[:end[n-1]])
		if !ok || len(template.Bindings) > 3 {
			continue
		}
		return template, n
	}
	return ir.Template{}, 0
}

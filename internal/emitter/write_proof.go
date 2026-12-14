package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func decision(ins instructionIR, pack bool, pass, reason string) codegen.Decision {
	d := ins.decoded.Instruction
	lowering := "native"
	if pack {
		lowering = "packed"
	}
	return codegen.Decision{PC: d.Address, M: d.M, X: d.X, Pass: pass, Lowering: lowering, Outcome: reason}
}

func noteGuard(ctx *codegen.Context, code []instructionIR, pack bool, pass, name string, owner uint32) {
	if ctx.Compact.Effectiveness == nil {
		return
	}
	d := decision(code[0], pack, pass, "selected")
	d.GroupPC, d.Helper, d.Instructions = owner, name, len(code)
	ctx.Compact.Effectiveness.Record(d)
	// Account for the store itself even when the span begins at its load.
	for _, ins := range code {
		if kind, _ := ir.RegisterCandidate(ins.ops); kind != "" {
			store := decision(ins, pack, kind, "covered_by_"+pass)
			store.GroupPC = owner
			ctx.Compact.Effectiveness.Record(store)
		}
	}
}

// Take an independent census before lowering can consume an instruction.
// The report never feeds back into pass selection or replay decisions.
func registerCandidates(c *codegen.CompactCatalog, code []instructionIR, pack, eligible, reachable, shuttle bool, o FunctionOptions) {
	for _, ins := range code {
		kind, why := ir.RegisterCandidate(ins.ops)
		if kind == "" {
			continue
		}
		pc := uint16(ins.decoded.Instruction.Address)
		_, hook := o.Decode.HLEEntryPCs[pc]
		if why == "" {
			switch {
			case dispatchBoundary(ins) || hook || o.HLEDispatch[pc] != "" || o.Decode.HLEDispatch[pc] != "":
				why = "dispatch_or_hook"
			case !eligible || shuttle:
				why = "ineligible_entry"
			case kind == "DMA_STORE" && !c.Semantic.InterruptDMA || kind == "REGISTER_STORE" && !c.Semantic.InterruptRegisters && !c.Semantic.InterruptDMA:
				why = "pass_disabled"
			case !reachable:
				why = "outside_interrupt_graph"
			default:
				why = "no_eligible_span"
			}
		}
		c.Effectiveness.Record(decision(ins, pack, kind, why))
	}
}

func spanBoundary(code []instructionIR, o FunctionOptions) bool {
	for _, ins := range code {
		pc := uint16(ins.decoded.Instruction.Address)
		_, hook := o.Decode.HLEEntryPCs[pc]
		if dispatchBoundary(ins) || hook || o.HLEDispatch[pc] != "" || o.Decode.HLEDispatch[pc] != "" {
			return true
		}
	}
	return false
}

// Extend only across consecutive selected spans. Keep the pre-existing
// precedence of table writes, and stop at every unclaimed instruction.
func compactProvenWrites(ctx *codegen.Context, code []instructionIR, first ir.WriteSpan, programs, pack bool, o FunctionOptions) ([]string, int) {
	spans := []ir.WriteSpan{first}
	n := first.Count()
	if n == 0 || spanBoundary(code[:n], o) {
		return nil, 0
	}
	proof, ok := ir.ProveWrites(spans)
	if !ok {
		return nil, 0
	}
	for n < len(code) && n < 64 {
		stop := len(code)
		var next ir.WriteSpan
		var table ir.PPUWriteRun
		if ctx.Compact.Semantic.PPUWrites {
			stop, table = nextPPUWrites(code, n)
		}
		if stop == n {
			next.PPU = table
		} else if programs {
			at, plan := nextRegisterProgram(code[:stop], n, ctx.Compact.Semantic, o)
			if at != n {
				break
			}
			next.Program = plan
		}
		end := n + next.Count()
		if n == end || end > 64 || spanBoundary(code[n:end], o) {
			break
		}
		extended, valid := ir.ProveWrites(append(spans, next))
		if !valid {
			if ctx.Compact.Effectiveness != nil {
				ctx.Compact.Effectiveness.Record(decision(code[n], pack, "SHARED_PROOF", "state_or_range_changed"))
			}
			break
		}
		proof = extended
		spans = append(spans, next)
		n = end
	}
	helper := ctx.Compact.ProvenWriteHelper(spans, proof)
	lines := guardedWrites(ctx, helper, code[:n], pack)
	if lines == nil {
		return nil, 0
	}
	owner := code[0].decoded.Instruction.Address
	pos := 0
	for _, span := range spans {
		end := pos + span.Count()
		ctx.Compact.NoteSemantic(span.Kind(), code[pos].decoded.Instruction.Address)
		noteGuard(ctx, code[pos:end], pack, span.Kind(), helper, owner)
		pos = end
	}
	if len(spans) > 1 {
		ctx.Compact.NoteSemantic("SHARED_WRITE_GUARD", owner)
	}
	if proof.SourceChecks > len(proof.Bounds) {
		ctx.Compact.NoteSemantic("SHARED_SOURCE_BOUNDS", owner)
	}
	if ctx.Compact.Effectiveness != nil {
		d := decision(code[0], pack, "WRITE_PROOF", "selected")
		d.GroupPC, d.Helper, d.Instructions = owner, helper, n
		d.GuardsSaved = len(spans) - 1
		d.Bounds = len(proof.Bounds)
		d.SourceChecks = proof.SourceChecks
		ctx.Compact.Effectiveness.Record(d)
	}
	return lines, n
}

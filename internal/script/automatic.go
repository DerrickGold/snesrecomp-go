package script

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Discovery describes the *emitted* selection rather than every ROM word
// that resembled a pointer. No candidate licenses a hook substitution.
type Discovery struct {
	// Compiler input kept separate from the display-only hex strings.
	BindingCandidates []uint16 `json:"-"`

	Bank       string   `json:"bank"`
	Sites      []string `json:"sites"`
	Candidates []string `json:"candidate_heads"`
	Heads      []string `json:"compiled_heads"`
	Bindings   []string `json:"public_binding_candidates,omitempty"`
	Opaque     []string `json:"public_hook_heads"`
	Nested     []string `json:"nested_heads"`
	Roots      int      `json:"admitted_roots"`
	DSP1       bool     `json:"dsp1_projection_ir"`
}

func addresses(xs []uint16) []string {
	out := make([]string, 0, len(xs))
	for _, pc := range xs {
		out = append(out, fmt.Sprintf("%04X", pc))
	}
	return out
}

// CallSites matches lowered calls on the final wide graph. Open calls are
// safe candidates: none of their observed targets are assumed exhaustive.
func (p *Program) CallSites(image rom.Image) []uint16 {
	if p.Bank&0x40 != 0 {
		return nil
	}
	q := planner{Program: p, image: image}
	sites := map[uint16]bool{}
	for pc, i := range p.Nodes {
		if i == nil || i.M != 0 || i.X != 0 || pc < 0x8000 || i.Address != uint32(p.Bank)<<16|uint32(pc) ||
			i.Opcode != 0xfc || i.Length != 3 || i.DispatchKind != "" || i.DispatchTerminal || i.DispatchReturn != nil ||
			i.NativeReturnTable != nil || len(i.DispatchEntries) != 0 || len(p.Entries[pc]) != 0 {
			continue
		}
		d := q.decode(pc, 0)
		if d == nil || d.Opcode != i.Opcode || d.Mode != i.Mode || d.Mnemonic != i.Mnemonic || d.Operand != i.Operand {
			continue
		}
		for _, op := range lowering.Lower(i, nil) {
			if c, ok := op.(ir.Call); ok && c.Indirect && !c.Long && c.Target == nil &&
				c.SourcePC != nil && *c.SourcePC == i.Address && c.TableBase != nil && *c.TableBase == 0 && c.EntryM == 0 && c.EntryX == 0 {
				sites[pc] = true
			}
		}
	}
	return keys(sites)
}

// Discover compiles just one bank. The port supplies no head list or
// permission to enter, skip or retry a C hook.
func (p *Program) Discover(image rom.Image, dsp bool) (Discovery, string, error) {
	d, render, err := p.PlanAutomatic(image, dsp)
	if render == nil {
		return d, "", err
	}
	header, _ := render(nil)
	return d, header, err
}

// RouteTable describes the code and data shared by the root and child
// fast paths after binding against final dispatch rows. Emitted readers
// can still be inlined or discarded by the target compiler. These facts
// carry no execution counts and must not authorize a rewrite.
type RouteTable struct {
	Readers       []string `json:"readers"`
	Slots         int      `json:"table_slots"`
	Destinations  []uint32 `json:"destinations"`
	Continuations []uint32 `json:"continuations,omitempty"`
	Public        []uint32 `json:"public_bindings,omitempty"`
}

// PlanAutomatic freezes the graph before code generation. Bind optional
// row hints only at final emission, after all internal tails and missing
// variants have joined the dispatch table.
func (p *Program) PlanAutomatic(image rom.Image, dsp bool) (Discovery, func(map[uint16]uint32) (string, *RouteTable), error) {
	sites := p.CallSites(image)
	d := Discovery{Bank: fmt.Sprintf("%02X", p.Bank), Sites: addresses(sites), DSP1: dsp}
	if len(sites) == 0 {
		return d, nil, nil
	}
	heads := p.DiscoverHeads(image, sites)
	d.Candidates = addresses(heads)
	if len(heads) == 0 {
		return d, nil, nil
	}
	q, err := p.plan(image, Config{Automatic: true, Sites: sites, Heads: heads, DSP1: dsp})
	if err != nil {
		return d, nil, err
	}
	if len(q.roots) == 0 || len(q.layers[0].blocks) == 0 {
		return d, nil, nil
	}
	d.Heads = addresses(keys(q.layers[0].blocks))
	d.Nested = addresses(keys(q.layers[1].blocks))
	hooks := map[uint16]bool{}
	for _, pc := range q.roots {
		if q.leaf(pc) {
			hooks[pc] = true
		}
	}
	hookKeys := keys(hooks)
	d.Opaque = addresses(hookKeys)
	if len(d.Heads) >= minRejoinHeads {
		d.BindingCandidates = keys(q.publicBindings())
		d.Bindings = addresses(d.BindingCandidates)
	}
	d.Roots = len(q.roots)
	return d, func(rows map[uint16]uint32) (string, *RouteTable) {
		snapshot := *q
		program := *q.Program
		program.WideRows = rows
		snapshot.Program = &program
		return snapshot.renderWithRoutes()
	}, nil
}

// Keep the generated adapter linkable even on images with no viable region.
const DeclineHeader = `/* No admissible indexed script. Use the original dispatcher. */
#include "snesrecomp/game/script.h"
typedef struct { CpuState *owner; uint16 stack; } SrScriptBatch;
int sr_try_script_call(CpuState *cpu,uint16 s,uint32 jsr){
    (void)cpu; (void)s; (void)jsr; return -2;
}
static inline int sr_try_script_batch(CpuState *cpu,uint16 s,uint32 jsr,SrScriptBatch *b){
    b->owner=0;
    return sr_try_script_call(cpu,s,jsr);
}
`

// publicBindings is a list of possible public dispatches, not a claim
// about their effects. The walk visits immutable indirect destinations
// at both depths. A leaf blocks body generation and is left in failures.
// A direct jump to a leaf terminates a block before enqueueing the leaf,
// and a decoded dispatch may have entries even with an unknown cursor.
// None of these successors grants admission at a new script root.
func (p *planner) publicBindings() map[uint16]bool {
	seen := make(map[uint16]bool)
	add := func(pc uint16) {
		if pc >= 0x8000 && p.leaf(pc) {
			seen[pc] = true
		}
	}
	for _, pc := range p.roots {
		add(pc)
	}
	for pc := range p.failures {
		add(pc)
	}
	for _, layer := range p.layers {
		for _, b := range layer.blocks {
			for _, st := range b.ops {
				i := st.i
				switch i.Opcode {
				case 0x4c:
					add(uint16(i.Operand))
				case 0xfc, 0x7c:
					for _, pc := range i.DispatchEntries {
						if pc>>16 == uint32(p.Bank) {
							add(uint16(pc))
						}
					}
				}
			}
		}
	}
	return seen
}

// With no conditional public entries the normal return dispatcher
// drains unknown transfers. This keeps the same closed-edge cursor
// proofs and operand folding as a fully decoded manual plan.
func (p *planner) publicHandoff() bool {
	if p.Automatic {
		for pc := range p.Entries {
			if p.leaf(pc) {
				return true
			}
		}
	}
	return false
}

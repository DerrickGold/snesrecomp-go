package regen

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/script"
)

const scriptCallsReport = "script_calls.json"

type discoveryReport struct {
	Mode     string             `json:"mode"`
	Selected string             `json:"selected_bank,omitempty"`
	Sites    []string           `json:"selected_sites"`
	Roots    int                `json:"admitted_roots"`
	Banks    []script.Discovery `json:"banks"`
}

// Build the adapter, report and codegen allowlist from one post-prune
// selection. Sites in the per-bank census are only candidates.
type automaticScriptPlan struct {
	report string
	bank   byte
	render func(map[uint16]uint32) (string, *script.RouteTable)
	sites  map[uint32]bool
	public map[uint32]bool
}

// The generated adapter currently owns one PB. Prefer the bank covering
// most distinct indexed sites, breaking ties by handler coverage then bank.
// Avoid cloning the full graph for banks without a single eligible call.
func (repo *repository) discoverScripts(results map[byte][]*emitter.FunctionResult) (*automaticScriptPlan, error) {
	report := discoveryReport{Mode: "auto", Sites: []string{}, Banks: []script.Discovery{}}
	plan := &automaticScriptPlan{sites: make(map[uint32]bool)}
	var selected *script.Program
	bestSites, bestHeads := 0, 0
	for _, bank := range repo.banks {
		id := bank.ID
		if id&0x40 != 0 {
			continue
		}
		possible := false
		for _, r := range results[id] {
			if r == nil || r.Graph == nil || r.GarbageBRK != nil || r.DecodeBudgetStub {
				continue
			}
			for k, i := range r.Graph.Instructions {
				if k.M == 0 && k.X == 0 && byte(k.PC>>16) == id && i != nil && i.Instruction != nil && i.Instruction.Opcode == 0xfc && i.Instruction.Operand == 0 {
					possible = true
					break
				}
			}
			if possible {
				break
			}
		}
		if !possible {
			continue
		}
		p, err := repo.scriptProgram(bank, results[id])
		if err != nil {
			return nil, err
		}
		d, h, err := p.PlanAutomatic(repo.image, repo.dsp1ProjectionIR)
		if err != nil {
			return nil, fmt.Errorf("automatic scripts bank $%02X: %w", id, err)
		}
		report.Banks = append(report.Banks, d)
		if h == nil || len(d.Sites) < bestSites || len(d.Sites) == bestSites && (len(d.Heads) < bestHeads || len(d.Heads) == bestHeads && d.Bank > report.Selected) {
			continue
		}
		plan.public = make(map[uint32]bool)
		for _, pc := range d.BindingCandidates {
			plan.public[decoder.Address24(id, pc)] = true
		}
		bestSites, bestHeads = len(d.Sites), len(d.Heads)
		selected, plan.bank, plan.render, report.Selected, report.Roots = p, id, h, d.Bank, d.Roots
	}
	if selected != nil {
		for _, pc := range selected.CallSites(repo.image) {
			site := decoder.Address24(selected.Bank, pc)
			plan.sites[site] = true
			report.Sites = append(report.Sites, fmt.Sprintf("%06X", site))
		}
	}
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, err
	}
	plan.report = string(b) + "\n"
	return plan, nil
}

func (plan *automaticScriptPlan) header(rows []codegen.DispatchRow) string {
	header, _ := plan.bind(rows, nil)
	return header
}

// Publish bindings in final registry order. Require both the full address
// and the exact emitted wide symbol. Unbound or aliased slots stay public.
func (plan *automaticScriptPlan) bind(rows []codegen.DispatchRow, results []*emitter.FunctionResult) (string, *script.RouteTable) {
	entries := make(map[uint32]*emitter.ScriptBinding)
	for _, r := range results {
		if r != nil && r.ScriptBinding != nil && plan.public[r.ScriptBinding.PC] {
			entries[r.ScriptBinding.PC] = r.ScriptBinding
		}
	}
	var decls, items strings.Builder
	pairs := make(map[[2]string]string)
	count := 0
	if plan.render == nil {
		return script.DeclineHeader, nil
	}
	wide := make(map[uint16]uint32)
	for index, row := range rows {
		if byte(row.Address>>16) == plan.bank && row.Slots[0] != "" {
			hint := uint32(index)
			if b := entries[row.Address]; b != nil && b.Entry == row.Slots[0] && count < 255 && len(rows) <= 1<<24 {
				count++
				hint |= uint32(count) << 24
				fmt.Fprintf(&decls, "extern RecompReturn %s(CpuState *);\nextern RecompReturn %s(CpuState *, uint32);\n", b.Entry, b.Declined)
				// The runtime supplies the verified live PC. Several entries may
				// share a callback pair without agreeing on their guest address.
				key := [2]string{b.Predicate, b.Body}
				if pairs[key] == "" {
					pairs[key] = fmt.Sprintf("sr_sc_invoke_%06x", row.Address)
					fmt.Fprintf(&decls, `extern bool %s(CpuState *, RecompCompiledEntry);
extern RecompReturn %s(CpuState *, RecompCompiledEntry);
static bool %s(CpuState *cpu, uint32 pc, RecompReturn *result) {
    const RecompCompiledEntry entry = {pc, 0, 0};
    if (!%s(cpu, entry)) return false;
    *result = %s(cpu, entry);
    return true;
}
`, b.Predicate, b.Body, pairs[key], b.Predicate, b.Body)
				}
				fmt.Fprintf(&items, "  {%s, %s, %s, %s, %s},\n", b.Entry, b.Predicate, b.Body, b.Declined, pairs[key])
			}
			wide[uint16(row.Address)] = hint
		}
	}
	header, locality := plan.render(wide)
	if count == 0 {
		return header, locality
	}
	return script.WithBindings(header, decls.String()+"static const SrScriptBinding sr_script_bindings[]={\n"+items.String()+"};\n"), locality
}

// Remove only reports owned by discovery. A user can have an unrelated
// input file named script_calls.json in the output directory.
func isGeneratedDiscovery(path string) bool {
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	var d discoveryReport
	return err == nil && json.Unmarshal(data, &d) == nil && d.Mode == "auto" && d.Banks != nil
}

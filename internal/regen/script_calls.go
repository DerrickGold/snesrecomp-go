package regen

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
	"github.com/DerrickGold/snesrecomp-go/internal/script"
)

const scriptCallsHeader = "script_calls.h"

type scriptCallSpec struct {
	auto bool
	bank byte
	cfg  script.Config
	plan *automaticScriptPlan
}

var scriptHookName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

// A port explicitly names the owner bank and the indexed call sites and
// heads to specialize. Hooks are opaque unless listed in the contract.
func loadScriptCalls(path string) (*scriptCallSpec, error) {
	if path == "auto" {
		return &scriptCallSpec{auto: true}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var spec scriptCallSpec
	cfg := &spec.cfg
	haveBank := false
	scanner := bufio.NewScanner(f)
	for line := 1; scanner.Scan(); line++ {
		content, _, _ := strings.Cut(scanner.Text(), "#")
		fields := strings.Fields(content)
		if len(fields) == 0 {
			continue
		}
		fail := func(reason string) error { return fmt.Errorf("%s:%d: %s", path, line, reason) }
		key := fields[0]
		if key == "dsp1" {
			if cfg.DSP1 || len(fields) != 1 {
				return nil, fail("expected a single dsp1 directive without arguments")
			}
			cfg.DSP1 = true
			continue
		}
		if len(fields) == 1 {
			return nil, fail("missing value for " + key)
		}
		for _, arg := range fields[1:] {
			switch key {
			case "bank", "sites", "heads":
				width := 16
				if key == "bank" {
					if haveBank || len(fields) != 2 {
						return nil, fail("expected exactly one bank")
					}
					width = 8
				}
				v, err := strconv.ParseUint(strings.TrimPrefix(arg, "$"), 16, width)
				if err != nil {
					return nil, fail("invalid hexadecimal " + key + " value " + arg)
				}
				if key == "bank" {
					spec.bank, haveBank = byte(v), true
					continue
				}
				list := &cfg.Sites
				if key == "heads" {
					list = &cfg.Heads
				}
				if slices.Contains(*list, uint16(v)) {
					return nil, fail("duplicate " + key + " value " + arg)
				}
				*list = append(*list, uint16(v))
			case "transparent", "leaves", "return-leaves":
				if !scriptHookName.MatchString(arg) {
					return nil, fail("invalid hook name " + arg)
				}
				if slices.Contains(cfg.Transparent, arg) || slices.Contains(cfg.Leaves, arg) || slices.Contains(cfg.ReturnLeaves, arg) {
					return nil, fail("duplicate or conflicting hook " + arg)
				}
				if key == "transparent" {
					cfg.Transparent = append(cfg.Transparent, arg)
				} else if key == "return-leaves" {
					cfg.ReturnLeaves = append(cfg.ReturnLeaves, arg)
				} else {
					cfg.Leaves = append(cfg.Leaves, arg)
				}
			default:
				return nil, fail("unknown directive " + key)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if !haveBank || len(cfg.Sites) == 0 || len(cfg.Heads) == 0 {
		return nil, fmt.Errorf("%s: bank, sites and heads are required", path)
	}
	return &spec, nil
}

// Use the same final entries and aligned emission results as ComposeBank
// and dispatchRows. A decoded interior label, alias or unresolved stub does
// not authorize a new public handler.
func (repo *repository) scriptProgram(bank *bankState, results []*emitter.FunctionResult) (*script.Program, error) {
	cfg := bank.Config
	if len(results) != len(cfg.Entries) {
		return nil, fmt.Errorf("bank $%02X: script graph and entry counts differ", bank.ID)
	}
	prog := script.New(bank.ID)
	for i, e := range cfg.Entries {
		result := results[i]
		if e.EntryMX.M != 0 || e.EntryMX.X != 0 || result == nil || result.Graph == nil || result.GarbageBRK != nil || result.DecodeBudgetStub {
			continue
		}
		prog.Add(e.Start, result.Graph, entryHLEObligations(cfg, e.Start))
	}

	// A walk may enter the middle of another graph. Protect authored
	// substitutions there as well as at the public roots. Conditional
	// hooks alone are individually checked by the script planner.
	block := func(pc uint16) { prog.Entries[pc] = []string{"opaque"}; delete(prog.Nodes, pc) }
	// Both handler layers re-lower instructions without carrying a read
	// site. Leave site-sensitive operations to the regular emitter, even
	// inside a handler or an inlined child. Apply this after merging all
	// graphs so an overlapping entry cannot repopulate a blocked node.
	if repo.rdnmiReadSites {
		for pc, inst := range prog.Nodes {
			if inst == nil || (inst.Mode != cpu65816.ABS && inst.Mode != cpu65816.LONG) {
				continue
			}
			id := 0
			ops := lowering.Lower(inst, func() ir.Value { id++; return ir.Value{ID: id} })
			if repo.directWRAM {
				ir.ResolveLongWRAM(ops)
			}
			ir.AnnotateRdnmiReads(ops, inst.Address)
			for _, op := range ops {
				if r, ok := op.(ir.Read); ok && r.SitePC != 0 {
					block(pc)
					break
				}
			}
		}
	}
	for pc, h := range cfg.HLEFunctionsIf {
		if _, public := prog.Entries[pc]; !public || h.Family != "" || h.StandaloneEntry {
			block(pc)
		}
	}
	for _, b := range repo.banks {
		overrides := *b.Config
		overrides.HLEFunctionsIf = nil
		for _, span := range nativeReturnConfigBarriers(b.ID, &overrides) {
			if byte(span[0]>>16) != bank.ID {
				continue
			}
			for a := span[0]; a <= span[1]; a++ {
				block(uint16(a))
			}
		}
	}
	return prog, nil
}

func (repo *repository) generateScriptCalls(spec *scriptCallSpec, results map[byte][]*emitter.FunctionResult) (string, error) {
	bank := repo.byBank[spec.bank]
	if bank == nil {
		return "", fmt.Errorf("--experimental-script-calls: bank $%02X is not configured", spec.bank)
	}
	prog, err := repo.scriptProgram(bank, results[spec.bank])
	if err != nil {
		return "", err
	}
	header, err := prog.Generate(repo.image, spec.cfg)
	if err != nil {
		return "", fmt.Errorf("--experimental-script-calls: %w", err)
	}
	return header, nil
}

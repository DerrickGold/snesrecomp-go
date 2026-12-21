package regen

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/promote"
)

// planPromoted analyzes the surviving variants together. Width pruning has
// converged, so every unit it sees will have an ordinary body to fall back on.
func (repo *repository) planPromoted(results map[byte][]*emitter.FunctionResult) *promote.Program {
	var units []*promote.Unit
	for _, bank := range repo.banks {
		for _, r := range results[bank.ID] {
			if r != nil && r.PromotedUnit != nil {
				units = append(units, r.PromotedUnit)
				r.PromotedUnit = nil
			}
		}
	}
	vectors := emitter.VectorEntries(repo.image)
	for _, u := range units {
		kind, ok := vectors[u.Key.Address&0xffff]
		u.Vector = ok && u.Key.Address>>16 == uint32(canonicalBank(repo.byBank, 0))
		u.Reset = u.Vector && kind
		_, observed := repo.observedVariants[codegen.Variant{Address: u.Key.Address, M: u.Key.M, X: u.Key.X}]
		u.Host = observed || repo.hostNames[u.Name]
	}
	plan := promote.PlanChoice(units, func(bank byte) byte { return canonicalBank(repo.byBank, bank) }, repo.promoteChoice)
	plan.Checking = repo.promoteCheck
	if repo.promoteChoice.Dispatch {
		plan.PredictDispatch(func(bank byte, addr uint16) (uint16, bool) {
			if addr == 0xffff || !repo.image.IsROM(bank, addr) || !repo.image.IsROM(bank, addr+1) {
				return 0, false
			}
			data, err := repo.image.Slice(bank, addr, 2)
			if err != nil {
				return 0, false
			}
			return uint16(data[0]) | uint16(data[1])<<8, true
		})
	}
	return plan
}

// reportPromoted writes what became of every routine, with the names of its C
// functions for whoever decides where they go.
func (repo *repository) reportPromoted(path string) error {
	entries := repo.promoted.Census()
	for i := range entries {
		e := &entries[i]
		_, dropped := repo.dropped[codegen.Variant{Address: e.PC, M: e.M, X: e.X}]
		e.LeftOut = dropped && e.Piece == 0
	}
	data, err := json.MarshalIndent(entries, "", " ")
	if err == nil {
		_, err = writeIfChanged(path, string(data)+"\n")
	}
	if err != nil {
		return fmt.Errorf("--promoted-report: %w", err)
	}
	return nil
}

// dropUnreached leaves out the variants that the program never enters as far as
// its trace can tell, where it does enter the same routine at other widths. A
// transfer that gets there anyway reports the missing variant. It returns how
// many variants went and how many stay.
func (repo *repository) dropUnreached(results map[byte][]*emitter.FunctionResult) (dropped, kept int) {
	// Where the trace finds no way into a routine at all, it can have missed
	// the pointer to it. Those stay.
	ways := repo.promoted.Ways()
	live := map[uint32]bool{}
	for key, way := range ways {
		live[key.Address] = live[key.Address] || way == promote.Entered
	}
	repo.dropped = map[codegen.Variant]string{}
	for _, bank := range repo.banks {
		entries, bodies := bank.Config.Entries[:0], results[bank.ID][:0]
		for i, entry := range bank.Config.Entries {
			key := codegen.Variant{Address: decoder.Address24(bank.ID, entry.Start), M: entry.EntryMX.M & 1, X: entry.EntryMX.X & 1}
			_, observed := repo.observedVariants[key]
			way, known := ways[ir.HandlerKey{Address: key.Address, M: key.M, X: key.X}]
			host := repo.hostNames[fmt.Sprintf("%s_M%dX%d", repo.nameAt(key.Address), key.M, key.X)]
			if known && way != promote.Entered && live[key.Address] && !observed && !host {
				repo.cumulativePrune[key] = struct{}{}
				repo.dropped[key] = fmt.Sprintf("%s_M%dX%d", repo.nameAt(key.Address), key.M, key.X)
				dropped++
				continue
			}
			entries, bodies = append(entries, entry), append(bodies, results[bank.ID][i])
			kept++
		}
		bank.Config.Entries, results[bank.ID] = entries, bodies
	}
	repo.rebuildValidVariants()
	repo.rebuildNames()
	return dropped, kept
}

var variantNameRE = regexp.MustCompile(`\b\w+_M[01]X[01]\b`)

// namedVariants collects the names of variants in C files and folders.
func namedVariants(paths []string) (map[string]bool, error) {
	names := map[string]bool{}
	for _, root := range paths {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			switch filepath.Ext(path) {
			case ".c", ".h", ".cc", ".cpp", ".inc", ".m", ".mm":
			default:
				if path != root {
					return nil
				}
			}
			text, err := os.ReadFile(path)
			for _, name := range variantNameRE.FindAllString(string(text), -1) {
				names[name] = true
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return names, nil
}

// droppedStubs defines the dropped variants that generated code still names,
// such as a jump in a block that never runs. Each reports that it is missing.
func (repo *repository) droppedStubs(generated map[string]string) string {
	if len(repo.dropped) == 0 {
		return ""
	}
	named := map[string]bool{}
	for _, name := range repo.dropped {
		named[name] = false
	}
	for _, source := range generated {
		for _, name := range variantNameRE.FindAllString(source, -1) {
			if used, dropped := named[name]; dropped && !used {
				named[name] = true
			}
		}
	}
	var stubs []string
	for key, name := range repo.dropped {
		if !named[name] {
			continue
		}
		shown := fmt.Sprintf("%q", name)
		if repo.compactShipping {
			shown = "NULL"
		}
		stubs = append(stubs, fmt.Sprintf("RecompReturn %s(CpuState *cpu) { return sr_missing_mx_variant_warn(cpu, 0x%06xu, %d, %d, %s); }\n", name, key.Address, key.M, key.X, shown))
	}
	slices.Sort(stubs)
	return strings.Join(stubs, "")
}

// promotedEntryRE finds an ordinary body that runs a promoted one first.
var promotedEntryRE = regexp.MustCompile(`(?m)^RecompReturn (\w+)\(CpuState \*cpu\) \{\n` +
	`  uint32 _entry_context = sr_function_enter\(cpu, ((?:"[^"]*"|NULL), 0x[0-9A-Fa-f]+u), (\d+)u\);\n` +
	`((?:  (?:uint16 _entry_s|uint8 _hrv|\(void\)_\w+|RecompReturn _pending_skip)[^\n{}]*;[^\n{}]*\n)+)` +
	`  \{ const int _promoted = sr_promoted_run\(cpu, \(uint32\)_entry_s \| \(uint32\)_hrv << 16, &(\w+)\);\n` +
	`    if \(_promoted < 0\) return \(RecompReturn\)\(-1 - _promoted\);\n`)

// splitPromotedEntries gives each ordinary body behind a promoted one its own
// function. What calls the routine then only touches a short entry, and a
// target with little memory can put the rest out of the way.
func splitPromotedEntries(source string) string {
	return promotedEntryRE.ReplaceAllString(source, "SR_PROMOTED_ORDINARY RecompReturn ${1}_ordinary(CpuState *cpu);\n"+
		"RecompReturn ${1}(CpuState *cpu) {\n"+
		"  return SR_PROMOTED_ENTER(cpu, &$5, ${1}_ordinary, $2, ${3}u);\n}\n"+
		"RecompReturn ${1}_ordinary(CpuState *cpu) {\n"+
		"  uint32 _entry_context = g_sr_promoted_resume.context;\n$4"+
		"  { const int _promoted = g_sr_promoted_resume.at; (void)_promoted;\n")
}

// promotedHeader declares what ordinary output shares with its promoted
// bodies. In compact output that is part of the compact header.
const promotedHeader = "promoted_v2.h"

// addPromotedRecords completes ordinary output that has promoted bodies.
func addPromotedRecords(generated map[string]string, repo *repository, declarations string, registry []codegen.DispatchRow) {
	if repo.promoted == nil {
		return
	}
	const marker = "#include \"snesrecomp/game/generated_support.h\"\n"
	records, definitions := repo.promotedRecords.PromotedRecords(registry)
	generated["promoted_records_v2.c"] = "/* Call sites and jump tables of the promoted bodies. */\n#include <stddef.h>\n#include \"snesrecomp/game/trace.h\"\n" + marker + definitions
	for name, content := range generated {
		generated[name] = strings.Replace(content, marker, marker+"#include \""+promotedHeader+"\"\n", 1)
	}
	generated[promotedHeader] = "#ifndef SR_GENERATED_PROMOTED_V2_H\n#define SR_GENERATED_PROMOTED_V2_H\n" +
		"#include \"snesrecomp/game/cpu.h\"\n#include \"snesrecomp/game/trace.h\"\n#include \"snesrecomp/game/generated_support.h\"\n" +
		records + declarations + "#endif\n"
}

// maxPromotedUnit splits large games so their bodies compile in parallel.
const maxPromotedUnit = 1 << 20

func addPromoted(generated map[string]string, repo *repository, results map[byte][]*emitter.FunctionResult) string {
	if repo.promoted == nil {
		return ""
	}
	var declarations, source strings.Builder
	declarations.WriteString("#include \"snesrecomp/game/promoted.h\"\n")
	declarations.WriteString("extern const SrPromotedTable sr_promoted_table;\n")
	software := 0
	if repo.software.BRK {
		software |= 1
	}
	if repo.software.COP {
		software |= 2
	}
	fmt.Fprintf(&declarations, "/* Bit 0 when BRK calls a handler of the game, bit 1 when COP does. */\n#define SR_PROMOTED_SOFTWARE_INTERRUPTS %d\n", software)
	part := 0
	flush := func() {
		if source.Len() == 0 {
			return
		}
		generated[fmt.Sprintf("promoted%02d_v2.c", part)] = "/* Promoted bodies. See snesrecomp/game/promoted.h. */\n" +
			"#include \"snesrecomp/game/cpu.h\"\n#include \"snesrecomp/game/trace.h\"\n#include \"snesrecomp/game/generated_support.h\"\n" +
			"extern uint16_t g_cpu_entry_s[];\n" + source.String()
		part++
		source.Reset()
	}
	add := func(text string) {
		source.WriteString(text)
		if source.Len() > maxPromotedUnit {
			flush()
		}
	}
	for _, bank := range repo.banks {
		for _, r := range results[bank.ID] {
			if r != nil && r.Promoted != nil {
				declarations.WriteString(r.Promoted.Declaration)
				add(r.Promoted.Source)
			}
		}
	}
	shared, pieces := repo.promoted.Pieces()
	declarations.WriteString(shared)
	for _, text := range pieces {
		add(text)
	}
	add(repo.promoted.Table())
	if repo.promoteCheck {
		// The check looks for ways from what the trace enters into what it
		// does not. Bit 31 marks the first, and bit 30 what no program enters.
		var list []uint32
		for key, way := range repo.promoted.Ways() {
			name := key.Address | uint32(key.X<<1|key.M)<<24
			switch way {
			case promote.DeadEnd:
				name |= 1 << 30
			case promote.Entered:
				name |= 1 << 31
			}
			list = append(list, name)
		}
		slices.Sort(list)
		declarations.WriteString("extern const uint32 sr_promoted_entered[];\nextern const unsigned sr_promoted_entered_count;\n")
		var table strings.Builder
		table.WriteString("const uint32 sr_promoted_entered[] = {\n")
		for _, name := range list {
			fmt.Fprintf(&table, "  0x%08xu,\n", name)
		}
		fmt.Fprintf(&table, "  0xffffffffu};\nconst unsigned sr_promoted_entered_count = %d;\n", len(list))
		add(table.String())
	}
	flush()
	return declarations.String()
}

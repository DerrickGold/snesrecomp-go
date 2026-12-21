package regen

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/promote"
)

// ProgramReportVersion changes when a field changes its meaning or goes away.
// New fields keep the number. docs/PROGRAM_REPORT.md describes all of them.
const ProgramReportVersion = 1

// ProgramReport is what --program-report writes: what the recompiler knows
// about a game that can help to arrange its code and data on some platform.
type ProgramReport struct {
	Coverage       ROMCoverage             `json:"coverage"`
	IndexedJumps   []IndexedJump           `json:"indexed_jumps,omitempty"`
	Version        int                     `json:"version"`
	ROM            ReportROM               `json:"rom"`
	Routines       []ReportRoutine         `json:"routines"`
	Helpers        []ReportHelper          `json:"helpers"`
	WorkRAM        []ReportRAM             `json:"work_ram"`
	Hardware       []ReportRAM             `json:"hardware"`
	ROMReads       []ROMReadBase           `json:"rom_reads"`
	PackedExecutor *codegen.PackedExecutor `json:"packed_executor,omitempty"`
}

type ReportROM struct {
	SHA256 string `json:"sha256"`
	Mapper string `json:"mapper"`
	Bytes  int    `json:"bytes"`
	Chip   string `json:"chip,omitempty"`
}

type ReportRoutine struct {
	PC               uint32            `json:"pc"`
	M                uint8             `json:"m"`
	X                uint8             `json:"x"`
	Function         string            `json:"function"`
	Fast             string            `json:"fast,omitempty"`
	Fallback         string            `json:"fallback,omitempty"`
	WhyNotFast       string            `json:"why_not_fast,omitempty"`
	SharedPart       bool              `json:"shared_part,omitempty"`
	Instructions     int               `json:"instructions"`
	FastInstructions int               `json:"fast_instructions,omitempty"`
	Runs             ReportRuns        `json:"runs"`
	Inside           float64           `json:"inside"`
	Weight           float64           `json:"weight"`
	Calls            []ReportCall      `json:"calls"`
	Helpers          []ReportHelperUse `json:"helpers"`
}

type ReportRuns struct {
	Startup   float64 `json:"startup"`
	MainLoop  float64 `json:"main_loop"`
	Interrupt float64 `json:"interrupt"`
	Unknown   float64 `json:"unknown"`
}

type ReportCall struct {
	Routine int     `json:"routine"`
	Times   float64 `json:"times"`
	Jump    bool    `json:"jump,omitempty"`
}

type ReportHelperUse struct {
	Helper int `json:"helper"`
	Places int `json:"places"`
}

type ReportHelper struct {
	Name      string  `json:"name"`
	Generated bool    `json:"generated,omitempty"`
	Uses      float64 `json:"uses"`
}

type ReportRAM struct {
	First   uint32  `json:"first"`
	Bytes   int     `json:"bytes"`
	Reads   float64 `json:"reads"`
	Writes  float64 `json:"writes"`
	Indexed float64 `json:"indexed"`
}

// programReport joins the plan of the program with the C that was written.
func (repo *repository) programReport(results map[byte][]*emitter.FunctionResult) ProgramReport {
	var graphs []*decoder.Graph
	for _, bank := range repo.banks {
		for _, r := range results[bank.ID] {
			if r != nil && r.Graph != nil {
				graphs = append(graphs, r.Graph)
			}
		}
	}
	reads := collectROMReadHints(repo.image, graphs, 0)
	out := ProgramReport{Version: ProgramReportVersion, ROM: ReportROM{reads.SHA256, reads.Mapper, reads.ROMBytes, repo.image.Chip()},
		Routines: []ReportRoutine{}, Helpers: []ReportHelper{}, WorkRAM: []ReportRAM{}, Hardware: []ReportRAM{}, ROMReads: reads.Bases}
	out.IndexedJumps = repo.jumpReport(results, graphs)
	out.Coverage = repo.coverage(graphs)
	if repo.compactCatalog != nil {
		out.PackedExecutor = repo.compactCatalog.PackedExecutor()
	}
	census, usage := repo.programEntries(), repo.program.Usage
	// Variants that were left out have no C. The others move up.
	at, names := make([]int, len(census)), map[string]bool{}
	for i, e := range census {
		if at[i] = -1; e.LeftOut {
			continue
		}
		at[i] = len(out.Routines)
		u := usage.Routines[i]
		r := ReportRoutine{PC: e.PC, M: e.M, X: e.X, Function: e.Function, SharedPart: e.Piece != 0, Instructions: u.Instructions,
			Runs:   ReportRuns{u.Startup, u.Loop, u.Interrupt, u.Pointer},
			Inside: u.Inside, Weight: u.Weight, Calls: []ReportCall{}, Helpers: []ReportHelperUse{}}
		if repo.promoted != nil {
			if r.WhyNotFast = e.Reason; e.Fast != "" {
				r.Fast, r.FastInstructions = e.Fast, e.Covered
				if e.Ordinary != e.Function {
					r.Fallback = e.Ordinary
				}
			}
		}
		for _, name := range []string{r.Function, r.Fast, r.Fallback} {
			names[name] = true
		}
		out.Routines = append(out.Routines, r)
	}
	helper := map[string]int{}
	for i, u := range usage.Routines {
		if at[i] < 0 {
			continue
		}
		r := &out.Routines[at[i]]
		for _, c := range u.Calls {
			if at[c.To] >= 0 {
				r.Calls = append(r.Calls, ReportCall{at[c.To], c.Times, c.Jump})
			}
		}
		body := r.Function
		if r.Fast != "" {
			body = r.Fast
		}
		calls := repo.calledBy[body]
		for _, name := range sortedNames(calls) {
			if names[name] {
				continue
			}
			k, known := helper[name]
			if !known {
				k = len(out.Helpers)
				helper[name] = k
				out.Helpers = append(out.Helpers, ReportHelper{Name: name, Generated: repo.calledBy[name] != nil})
			}
			r.Helpers = append(r.Helpers, ReportHelperUse{k, calls[name]})
			out.Helpers[k].Uses += float64(calls[name]) * u.Inside * (u.Loop + u.Interrupt + u.Pointer)
		}
	}
	for _, line := range usage.RAM {
		out.WorkRAM = append(out.WorkRAM, ReportRAM{line.First, promote.RAMLine, line.Reads, line.Writes, line.Indexed})
	}
	for _, page := range usage.Hardware {
		out.Hardware = append(out.Hardware, ReportRAM{page.First, promote.HardwarePage, page.Reads, page.Writes, page.Indexed})
	}
	return out
}

func sortedNames(m map[string]int) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// programEntries is the census of the program with the variants that have no C.
func (repo *repository) programEntries() []promote.Entry {
	entries := repo.program.Census()
	for i := range entries {
		e := &entries[i]
		_, dropped := repo.dropped[codegen.Variant{Address: e.PC, M: e.M, X: e.X}]
		e.LeftOut = dropped && e.Piece == 0
	}
	return entries
}

func (repo *repository) writeProgramReport(path string, results map[byte][]*emitter.FunctionResult) error {
	data, err := json.MarshalIndent(repo.programReport(results), "", " ")
	if err == nil {
		_, err = writeIfChanged(path, string(data)+"\n")
	}
	if err != nil {
		return fmt.Errorf("--program-report: %w", err)
	}
	return nil
}

// callsByFunction finds, for each function in generated C, what it calls and
// from how many places. Macros in capital letters are not functions.
func callsByFunction(sources map[string]string) map[string]map[string]int {
	out := map[string]map[string]int{}
	for _, source := range sources {
		var calls map[string]int
		for line := range strings.Lines(source) {
			switch {
			case calls == nil:
				// A definition starts in the first column and ends its line.
				if text := strings.TrimRight(line, "\n"); strings.HasSuffix(text, ") {") && text[0] != ' ' && text[0] != '#' && text[0] != '}' {
					if name := nameBefore(text, strings.IndexByte(text, '(')); name != "" {
						calls = map[string]int{}
						out[name] = calls
					}
				}
			case line == "}\n":
				calls = nil
			default:
				if code := strings.TrimSpace(line); strings.HasPrefix(code, "//") || strings.HasPrefix(code, "#") {
					continue
				}
				for i := 0; i < len(line); i++ {
					if line[i] != '(' {
						continue
					}
					switch name := nameBefore(line, i); {
					case name == "", name == "if", name == "while", name == "for", name == "switch", name == "return", name == "sizeof", name == strings.ToUpper(name):
					default:
						calls[name]++
					}
				}
			}
		}
	}
	return out
}

// nameBefore is the identifier that ends in front of text[end].
func nameBefore(text string, end int) string {
	start := end
	for start > 0 && (text[start-1] == '_' || text[start-1] >= '0' && text[start-1] <= '9' || text[start-1]|0x20 >= 'a' && text[start-1]|0x20 <= 'z') {
		start--
	}
	if start < 0 || start >= end || text[start] >= '0' && text[start] <= '9' {
		return ""
	}
	return text[start:end]
}

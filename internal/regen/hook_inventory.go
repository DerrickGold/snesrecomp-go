package regen

import (
	"cmp"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/script"
)

type regenerationCoverage struct {
	codegen.OptimizationReport
	SharedUnits  map[string][]string `json:"shared_bank_references,omitempty"`
	ScriptRoutes *script.RouteTable  `json:"shared_script_routes,omitempty"`
	GameHooks    hookInventory       `json:"game_hooks"`
}

// These are effective declarations from the parsed bank files. "Kept" only
// means the declaration survived filtering. Neither a declaration nor a final
// decode context proves a call, a linked symbol, or a safe fallback.
type hookInventory struct {
	Authored   int        `json:"authored"`
	Kept       []gameHook `json:"kept"`
	Suppressed []gameHook `json:"suppressed"`
}

type gameHook struct {
	Bank            byte          `json:"bank"`
	Kind            string        `json:"kind"`
	PC              *uint32       `json:"pc,omitempty"` // absent only for bank-wide COP
	Function        string        `json:"function,omitempty"`
	Predicate       string        `json:"predicate,omitempty"`
	SourceAware     bool          `json:"source_aware,omitempty"`
	StandaloneEntry bool          `json:"standalone_entry,omitempty"`
	Family          string        `json:"family,omitempty"`
	SPCReturn       string        `json:"spc_return,omitempty"`
	Contexts        []hookContext `json:"contexts"`
}

type hookContext struct {
	PC   uint32 `json:"pc"`
	M    uint8  `json:"m"`
	X    uint8  `json:"x"`
	Kind string `json:"kind"`
}

// Snapshot identities before the optional-hook maps are cleared.
func collectGameHooks(banks []*bankState, suppress bool) hookInventory {
	h := hookInventory{Kept: []gameHook{}, Suppressed: []gameHook{}}
	for _, b := range banks {
		cfg := b.Config
		pc := func(start uint16) *uint32 {
			addr := decoder.Address24(b.ID, start)
			return &addr
		}
		add := func(row gameHook) {
			row.Bank = b.ID
			row.Contexts = []hookContext{}
			h.Authored++
			if suppress && row.Kind == "hle_func_if" {
				h.Suppressed = append(h.Suppressed, row)
			} else {
				h.Kept = append(h.Kept, row)
			}
		}
		for start, hook := range cfg.HLEFunctionsIf {
			add(gameHook{Kind: "hle_func_if", PC: pc(start), Function: hook.Function, Predicate: hook.Predicate,
				SourceAware: hook.SourceAware, StandaloneEntry: hook.StandaloneEntry, Family: hook.Family})
		}
		for start, fn := range cfg.HLEFunctions {
			add(gameHook{Kind: "hle_func", PC: pc(start), Function: fn})
		}
		for site, fn := range cfg.HLEDispatch {
			add(gameHook{Kind: "hle_dispatch", PC: pc(site), Function: fn})
		}
		if cfg.CopDispatch != "" {
			add(gameHook{Kind: "cop_dispatch", Function: cfg.CopDispatch})
		}
		for start := range uint16Set(cfg.HLESPCUpload) {
			add(gameHook{Kind: "hle_spc_upload", PC: pc(start), SPCReturn: cmp.Or(string(cfg.HLESPCUploadReturns[start]), "legacy")})
		}
	}
	for _, rows := range [][]gameHook{h.Kept, h.Suppressed} {
		slices.SortFunc(rows, func(a, b gameHook) int {
			if c := cmp.Or(cmp.Compare(a.Bank, b.Bank), cmp.Compare(a.Kind, b.Kind)); c != 0 || a.PC == nil {
				return c
			}
			return cmp.Compare(*a.PC, *b.PC)
		})
	}
	return h
}

func hookEntryKind(cfg *config.Config, start uint16, r *emitter.FunctionResult) string {
	switch {
	case r.DecodeBudgetStub:
		return "decode_budget_stub"
	case slices.Contains(cfg.HLESPCUpload, start):
		return "spc_upload_stub"
	case cfg.HLEFunctions[start] != "":
		// The emitter replaces the body even if it also decoded the ROM.
		return "unconditional_stub"
	case r.GarbageBRK != nil:
		return "garbage_trap"
	case r.Graph == nil || r.Graph.Instructions[r.Graph.Entry] == nil:
		return "no_graph"
	default:
		return "decoded_entry"
	}
}

func (h *hookInventory) addContexts(banks []*bankState, results map[byte][]*emitter.FunctionResult) {
	entries := map[uint32][]*gameHook{}
	sites := map[uint32]*gameHook{}
	cop := map[byte]*gameHook{}
	all := [][]gameHook{h.Kept, h.Suppressed}
	for _, rows := range all {
		for i := range rows {
			row := &rows[i]
			switch row.Kind {
			case "cop_dispatch":
				cop[row.Bank] = row
			case "hle_dispatch":
				sites[*row.PC] = row
			default:
				entries[*row.PC] = append(entries[*row.PC], row)
			}
		}
	}
	for _, b := range banks {
		scanSites := len(b.Config.HLEDispatch) != 0 || cop[b.ID] != nil
		for i, r := range results[b.ID] {
			if r == nil {
				continue
			}
			entry := b.Config.Entries[i]
			pc := decoder.Address24(b.ID, entry.Start)
			if len(entries[pc]) == 0 && !scanSites {
				continue
			}
			kind := hookEntryKind(b.Config, entry.Start, r)
			for _, row := range entries[pc] {
				row.Contexts = append(row.Contexts, hookContext{pc, entry.EntryMX.M, entry.EntryMX.X, kind})
			}
			if !scanSites || kind != "decoded_entry" {
				continue
			}
			// SEP/REP or restored status can change the actual site widths.
			for key, d := range r.Graph.Instructions {
				if d == nil || d.Instruction == nil || byte(key.PC>>16) != b.ID {
					continue
				}
				ctx := hookContext{key.PC, key.M, key.X, "decoded_site"}
				if row := sites[key.PC]; row != nil {
					row.Contexts = append(row.Contexts, ctx)
				}
				if row := cop[b.ID]; row != nil && d.Instruction.Mnemonic == "COP" {
					row.Contexts = append(row.Contexts, ctx)
				}
			}
		}
	}
	// Distinct callers and PHP histories can reach the same site and width.
	for _, rows := range all {
		for i := range rows {
			cs := rows[i].Contexts
			slices.SortFunc(cs, func(a, b hookContext) int {
				return cmp.Or(cmp.Compare(a.PC, b.PC), cmp.Compare(a.M, b.M), cmp.Compare(a.X, b.X), cmp.Compare(a.Kind, b.Kind))
			})
			rows[i].Contexts = slices.Compact(cs)
		}
	}
}

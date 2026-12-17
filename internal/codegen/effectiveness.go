package codegen

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// The compiler records facts about the final emission only. Runtime data
// belongs to one linked executable and is joined out of process.
type Effectiveness struct {
	mu        sync.Mutex
	decisions map[Decision]struct{}
	emitted   map[string]bool
}

// A span can have several lowering contexts or share a helper with other
// start PCs. Never distribute the helper's execution count among those PCs.
type Decision struct {
	GuardsSaved  int    `json:"guards_saved,omitempty"`
	SourceChecks int    `json:"source_checks,omitempty"`
	Bounds       int    `json:"bounds,omitempty"`
	PC           uint32 `json:"pc"`
	M            uint8  `json:"m"`
	X            uint8  `json:"x"`
	Pass         string `json:"pass"`
	Lowering     string `json:"lowering"`
	Outcome      string `json:"outcome"`
	Helper       string `json:"helper,omitempty"`
	GroupPC      uint32 `json:"group_pc,omitempty"`
	Instructions int    `json:"instructions,omitempty"`
}

type OptimizationReport struct {
	IROps *optimization.IROperationTotals `json:"ir_operations,omitempty"`

	Generated string              `json:"generated_sha256,omitempty"`
	Version   int                 `json:"version"`
	Source    string              `json:"semantic_sha256"`
	Enabled   []string            `json:"enabled"`
	Sites     map[string][]uint32 `json:"sites"`
	Decisions []Decision          `json:"decisions"`
	Helpers   map[string]string   `json:"guarded_helpers"`

	SharedHelperDependencies map[string][]string `json:"shared_helper_dependencies,omitempty"`
}

// Reverse only the direct requirements of surviving compact definitions.
// This is a static locality hint, not a call graph or evidence of execution.
func (c *CompactCatalog) sharedHelperDependencies() map[string][]string {
	emitted := c.Effectiveness.emitted
	refs := make(map[string][]string)
	for name, helper := range c.helpers {
		if !emitted[name] {
			continue
		}
		for _, dep := range helper.requires {
			if _, defined := c.helpers[dep]; defined && emitted[dep] && dep != name {
				refs[dep] = append(refs[dep], name)
			}
		}
	}
	for dep, names := range refs {
		slices.Sort(names)
		names = slices.Compact(names)
		if len(names) < 2 {
			delete(refs, dep)
		} else {
			refs[dep] = names
		}
	}
	return refs
}

func (e *Effectiveness) Record(d Decision) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.decisions == nil {
		e.decisions = make(map[Decision]struct{})
	}
	e.decisions[d] = struct{}{}
}

func (c *CompactCatalog) OptimizationReport(source string, enabled []string) OptimizationReport {
	r := OptimizationReport{Version: 1, Source: source, Sites: map[string][]uint32{}, Helpers: map[string]string{}}
	r.SharedHelperDependencies = c.sharedHelperDependencies()
	r.Enabled = enabled
	// Only expose surviving out-of-line regions with a known nonzero
	// completion convention. Do not attribute a shared helper to one guest PC.
	for _, plans := range c.RegionState {
		for _, p := range plans {
			if p.Helper == "" || !c.Effectiveness.emitted[p.Helper] {
				continue
			}
			pass := "region-state"
			switch {
			case p.Dispatch != nil:
				pass = "algorithm-dispatch"
			case p.Fill != nil:
				pass = "algorithm-fill"
			case p.Scatter != nil || p.Algorithm != nil:
				pass = "algorithm-loops"
			case p.Memory != nil:
				pass = "region-memory"
			case p.Traversal != nil:
				pass = "region-traversal"
			}
			r.Helpers[p.Helper] = pass
		}
	}
	for k, sites := range c.semanticSites {
		for pc := range sites {
			r.Sites[k] = append(r.Sites[k], pc)
		}
		slices.Sort(r.Sites[k])
	}
	type key struct {
		pc             uint32
		m, x           uint8
		pass, lowering string
	}
	id := func(d Decision) key { return key{d.PC, d.M, d.X, d.Pass, d.Lowering} }
	covered := map[key]bool{}
	for d := range c.Effectiveness.decisions {
		if strings.HasPrefix(d.Outcome, "covered_by_") {
			covered[id(d)] = true
		}
	}
	for d := range c.Effectiveness.decisions {
		if covered[id(d)] && !strings.HasPrefix(d.Outcome, "covered_by_") {
			continue
		}

		if d.Helper != "" {
			if c.Effectiveness.emitted != nil && !c.Effectiveness.emitted[d.Helper] {
				d.Outcome = "elided"
			} else {
				family := d.Pass
				if strings.HasPrefix(d.Helper, "sr_compact_proof_") {
					family = "SHARED_PROOF"
				}
				if d.Pass != "WRITE_PROOF" {
					r.Helpers[d.Helper] = family
				}
			}
		}
		r.Decisions = append(r.Decisions, d)
	}
	slices.SortFunc(r.Decisions, func(a, b Decision) int {
		return cmp.Or(cmp.Compare(a.PC, b.PC), cmp.Compare(a.M, b.M), cmp.Compare(a.X, b.X),
			cmp.Compare(a.Pass, b.Pass), cmp.Compare(a.Lowering, b.Lowering), cmp.Compare(a.Outcome, b.Outcome),
			cmp.Compare(a.Helper, b.Helper), cmp.Compare(a.GroupPC, b.GroupPC), cmp.Compare(a.Instructions, b.Instructions),
			cmp.Compare(a.GuardsSaved, b.GuardsSaved), cmp.Compare(a.SourceChecks, b.SourceChecks), cmp.Compare(a.Bounds, b.Bounds))
	})
	r.Decisions = slices.Compact(r.Decisions)
	return r
}

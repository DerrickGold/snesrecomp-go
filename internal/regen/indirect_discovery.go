package regen

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// indirectRoot is evidence for an open dispatch, never a closed-world proof.
type indirectRoot struct {
	Target decoder.Variant
	Site   uint32
	Source uint32
	Kind   string
}

type indirectDiscovery struct {
	tables, records, streams bool
	sources                  [][2]uint32
	candidates               map[indirectRoot]string
	unknown                  map[string]bool
	helpers                  map[codegen.Variant]bool
}

func newIndirectDiscovery(o Options) (*indirectDiscovery, error) {
	if !o.ExperimentalPushedTables && !o.ExperimentalCallbackRecords && !o.ExperimentalCommandStreams {
		if o.IndirectTargetReport != "" || len(o.IndirectSourceRanges) > 0 {
			return nil, fmt.Errorf("indirect target filters and reports require at least one indirect discovery pass")
		}
		return nil, nil
	}
	if o.OnlyBanks != nil {
		return nil, fmt.Errorf("indirect discovery requires all configured banks")
	}
	for _, r := range o.IndirectSourceRanges {
		if r[0] > r[1] || r[1] > 0xffffff {
			return nil, fmt.Errorf("invalid indirect source range")
		}
	}
	return &indirectDiscovery{
		tables:     o.ExperimentalPushedTables,
		records:    o.ExperimentalCallbackRecords,
		streams:    o.ExperimentalCommandStreams,
		sources:    o.IndirectSourceRanges,
		candidates: make(map[indirectRoot]string),
		unknown:    make(map[string]bool),
		helpers:    make(map[codegen.Variant]bool),
	}, nil
}

// Feed new roots through the same demand loop as decoded edges. A downstream
// routine can supply evidence for another family in a later round. Keep the
// union of evidence: splitting an existing function can shorten its graph.
func (d *indirectDiscovery) discover(repo *repository, graphs []*decoder.Graph, demands map[codegen.Variant]variantDemandEvidence) {
	var tables []pushedTable
	if d.tables || d.streams {
		tables = discoverPushedTables(repo, graphs)
	}
	// Command streams require their handler graphs on the next round.
	// The wider table pass also accepts non-stream selectors.
	for _, t := range tables {
		if !d.tables && !t.Stream {
			continue
		}
		kind := "pushed-table"
		if t.Stream {
			kind = "pushed-stream-table"
		}
		for i, target := range t.Targets {
			source := t.Base + uint32(i*t.Stride)
			if t.Helper != 0 && d.selected(source) {
				d.helpers[codegen.Variant{Address: t.Transfer, M: t.M, X: t.X}] = true
			}
			d.add(repo, demands, indirectRoot{target, t.Site, source, kind})
		}
	}
	if d.records {
		for _, r := range discoverCallbackRecords(repo, graphs) {
			d.add(repo, demands, r)
		}
	}
	if d.streams {
		roots, unknown := discoverCommandStreams(repo, graphs, tables)
		for _, r := range roots {
			d.add(repo, demands, r)
		}
		// Only current limitations survive: an undecoded handler in the
		// first round may be available after processing the table roots.
		clear(d.unknown)
		for _, why := range unknown {
			d.unknown[why] = true
		}
	}
}

func (d *indirectDiscovery) selected(pc uint32) bool {
	return len(d.sources) == 0 || slices.ContainsFunc(d.sources, func(r [2]uint32) bool { return pc >= r[0] && pc <= r[1] })
}

func (d *indirectDiscovery) add(repo *repository, demands map[codegen.Variant]variantDemandEvidence, root indirectRoot) {
	if _, seen := d.candidates[root]; seen {
		return
	}
	v := root.Target
	bank, pc := byte(v.Address>>16), uint16(v.Address)
	canonical := canonicalBank(repo.byBank, bank)
	addr := decoder.Address24(canonical, pc)
	switch {
	case !d.selected(root.Source):
		d.candidates[root] = "filtered"
	case repo.byBank[canonical] == nil:
		d.candidates[root] = "unconfigured-bank"
	case !repo.code.Contains(repo.image, bank, pc):
		d.candidates[root] = "unmapped"
	case len(repo.canonical[addr]) != 0:
		d.candidates[root] = "authored"
		if _, ok := repo.canonical[addr][[2]uint8{v.M, v.X}]; !ok {
			d.candidates[root] = "authored-other-width"
		}
	case repo.autorouteWindowBlocked(canonical, pc, 1, repo.nativeReturnBarriers) ||
		(bank != canonical && repo.autorouteWindowBlocked(bank, pc, 1, repo.nativeReturnBarriers)):
		d.candidates[root] = "blocked"
	default:
		d.candidates[root] = "requested"
		k := codegen.Variant{Address: v.Address, M: v.M, X: v.X}
		demands[k] = mergeVariantDemand(demands[k], variantDemandEvidence{})
	}
}

func (d *indirectDiscovery) write(path string, image []byte) error {
	type candidate struct {
		Target string `json:"target"`
		M      uint8  `json:"m"`
		X      uint8  `json:"x"`
		Site   string `json:"site"`
		Source string `json:"source"`
		Kind   string `json:"kind"`
		Status string `json:"status"`
	}
	out := struct {
		Version    int         `json:"version"`
		SHA256     string      `json:"sha256"`
		Candidates []candidate `json:"candidates"`
		Unknown    []string    `json:"unknown"`
	}{1, fmt.Sprintf("%x", sha256.Sum256(image)), []candidate{}, []string{}}
	for r, status := range d.candidates {
		out.Candidates = append(out.Candidates, candidate{
			Target: fmt.Sprintf("%06X", r.Target.Address), M: r.Target.M, X: r.Target.X,
			Site: fmt.Sprintf("%06X", r.Site), Source: fmt.Sprintf("%06X", r.Source),
			Kind: r.Kind, Status: status,
		})
	}
	slices.SortFunc(out.Candidates, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.M, b.M), cmp.Compare(a.X, b.X), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Site, b.Site), cmp.Compare(a.Source, b.Source))
	})
	for s := range d.unknown {
		out.Unknown = append(out.Unknown, s)
	}
	slices.Sort(out.Unknown)
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

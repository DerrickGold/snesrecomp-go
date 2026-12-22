package codegen

import (
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"maps"
	"sort"
	"strings"
)

type semanticPattern struct {
	sites map[uint32]struct{}
	cost  int
}

// Select during the same final-registry pass as recurring macros. A site
// duplicated across multiple decode widths contributes only once per shape.
func (c *CompactCatalog) UsePattern(key string, cost int, pc uint32) bool {
	if c.SemanticLibrary != nil && !c.recountPatterns {
		return c.SemanticLibrary[key]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.patterns == nil {
		c.patterns = make(map[string]*semanticPattern)
	}
	p := c.patterns[key]
	if p == nil {
		p = &semanticPattern{make(map[uint32]struct{}), cost}
		c.patterns[key] = p
	}
	p.sites[pc] = struct{}{}
	return c.SemanticLibrary[key]
}

const patternLimit = 8

// ResolvePatterns re-prices surviving and newly exposed sites using only
// typed IR. The first census cannot see pairs made possible by a selected
// write template. Keep trial counters separate from emission counters.
func (c *CompactCatalog) ResolvePatterns(recount func(*CompactCatalog)) (map[string]bool, int) {
	selected := c.SelectPatterns()
	rounds := 0
	if !c.Semantic.Boundaries || !(c.Semantic.Library || c.Semantic.Profit) {
		return selected, rounds
	}
	for len(selected) > 0 {
		trial := &CompactCatalog{Semantic: c.Semantic, SemanticLibrary: selected, recountPatterns: true}
		recount(trial)
		rounds++
		next := trial.SelectPatterns()
		// Overlapping templates can expose each other in alternating
		// inventories. Bound re-ranking by the size of the library, then
		// only drop unprofitable keys until the survivors are stable.
		if rounds >= patternLimit {
			for key := range next {
				if !selected[key] {
					delete(next, key)
				}
			}
		}
		if maps.Equal(selected, next) {
			break
		}
		selected = next
	}
	return selected, rounds
}

// Rank by distinct sites per unit of estimated handler work. No execution
// counts, game identifiers or target addresses enter the ranking.
func (c *CompactCatalog) SelectPatterns() map[string]bool {
	var keys []string
	for k, p := range c.patterns {
		// A specialized handler and its generic fallback both occupy
		// space. Retain only templates with enough distinct guest sites.
		if c.Semantic.Profit && pricing.Shared(len(p.sites), 1, 0, 2*p.cost) < 0 {
			continue
		}
		if len(p.sites) >= 12 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := c.patterns[keys[i]], c.patterns[keys[j]]
		if d := pricing.Density(uint64(len(a.sites)), uint64(a.cost), uint64(len(b.sites)), uint64(b.cost)); d != 0 {
			return d < 0
		}
		return keys[i] < keys[j]
	})
	selected := make(map[string]bool)
	budget := pricing.Budget(88)
	counts := make(map[string]int)
	for _, k := range keys {
		prefix, _, _ := strings.Cut(k, "/")
		if c.Semantic.Profit && (prefix == "state" || prefix == "write") && counts[prefix] >= 3 {
			continue
		}
		if len(selected) == patternLimit {
			break
		}
		if budget.Reserve(c.patterns[k].cost, false) {
			selected[k] = true
			counts[prefix]++
		}
	}
	return selected
}

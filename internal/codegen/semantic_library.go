package codegen

import (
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
	if c.SemanticLibrary != nil {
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
	return false
}

// Rank by distinct sites per unit of estimated handler work. No execution
// counts, game identifiers or target addresses enter the ranking.
func (c *CompactCatalog) SelectPatterns() map[string]bool {
	var keys []string
	for k, p := range c.patterns {
		// A specialized handler and its generic fallback both occupy
		// space. Retain only templates with enough distinct guest sites.
		if c.Semantic.Profit && len(p.sites) < 2*p.cost {
			continue
		}
		if len(p.sites) >= 12 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := c.patterns[keys[i]], c.patterns[keys[j]]
		if d := len(a.sites)*b.cost - len(b.sites)*a.cost; d != 0 {
			return d > 0
		}
		return keys[i] < keys[j]
	})
	selected := make(map[string]bool)
	budget := 88
	counts := make(map[string]int)
	for _, k := range keys {
		if c.Semantic.Profit {
			prefix, _, _ := strings.Cut(k, "/")
			if (prefix == "state" || prefix == "write") && counts[prefix] >= 3 {
				continue
			}
			counts[prefix]++
		}
		if len(selected) == 8 {
			break
		}
		if cost := c.patterns[k].cost; cost <= budget {
			budget -= cost
			selected[k] = true
		}
	}
	return selected
}

package emitter

import (
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Only replace the proven single transfer and the next block's first
// operation. Leave its branch, native call, return or fallback untouched.
func extendChains(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, paths []ir.PackedPath, protected, blocked, skip []bool, remove map[decoder.DecodeKey]bool) {
	links := f.PrivateLinks(paths, protected)
	if c.ChainOwners == nil {
		c.ObserveChains(f, links)
		return
	}
	for root, k := range order {
		if remove[k] || blocked[root] {
			continue
		}
	join:
		for i := root; ; {
			j, ok := links[i]
			if !ok || blocked[j] || j == root || remove[order[j]] || !c.PrivateContinuation(f.Blocks[i], f.Blocks[j]) {
				break
			}
			tail := order[j]
			a, b := lines[k], lines[tail]
			// The final transfer must be explicit; moving an implicit
			// fall-through would redirect it to the wrong physical block.
			if len(a) < 2 || len(b) < 2 || !compactRegionExit.MatchString("    "+b[len(b)-1]) {
				break
			}
			for _, line := range a[:len(a)-1] {
				if compactRegionAnyGo.MatchString(line) {
					break join
				}
			}
			end := a[len(a)-1]
			want := "goto " + label(tail) + ";"
			if end != want && end != want+" /* implicit fall-through */" && end != want+" /* packed local flow */" {
				break
			}
			if len(a) == 2 {
				if call, ok := c.JoinPackedEntries(a[0], b[0], k.PC, tail.PC, skip != nil && skip[j]); ok {
					lines[k] = append([]string{call}, b[1:]...)
					remove[tail] = true
					c.NoteSemantic("CHAIN_PACKED", tail.PC)
					if skip != nil && skip[j] {
						c.NoteSemantic("ENTRY_INTERIOR", tail.PC)
					}
					i = j
					continue
				}
			}
			n, ok := f.PackedBody(i)
			if !ok || n == 0 || len(f.Blocks[j].Instructions) == 0 || !strings.HasPrefix(a[len(a)-2], "sr_compact_op_") || !strings.HasPrefix(b[0], "sr_compact_op_") {
				break
			}
			call, ok := c.JoinNativeEntries(a[len(a)-2], b[0], f.Blocks[i].Instructions[n-1], f.Blocks[j].Instructions[0], tail.PC, skip != nil && skip[j])
			if !ok {
				break
			}
			lines[k] = append(append(a[:len(a)-2:len(a)-2], call), b[1:]...)
			remove[tail] = true
			c.NoteSemantic("CHAIN_NATIVE", tail.PC)
			if skip != nil && skip[j] {
				c.NoteSemantic("ENTRY_NATIVE", tail.PC)
			}
			i = j
		}
	}
}

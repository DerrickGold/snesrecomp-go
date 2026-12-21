package regen

import "github.com/DerrickGold/snesrecomp-go/internal/decoder"

// CoverageRange is half-open in the copier-header-free file. Width
// variants, mirrored banks and relocated instructions can name the same
// bytes. A speculative table probe never changes a byte's classification.
type CoverageRange struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Kind  string `json:"kind"`
}

type ROMCoverage struct {
	Ranges     []CoverageRange              `json:"ranges"`
	Unmapped   int                          `json:"unmapped_fetch_bytes"`
	Unresolved []decoder.UnresolvedIndirect `json:"unresolved,omitempty"`
}

func (repo *repository) coverage(graphs []*decoder.Graph) ROMCoverage {
	var out ROMCoverage
	marks := make([]byte, len(repo.image))
	// Deduplicate addresses across owners. Longer instruction variants
	// still contribute all their operand bytes, including wrapped reads.
	lengths := make(map[uint32]uint8)
	misses := map[decoder.UnresolvedIndirect]bool{}
	for _, g := range graphs {
		for _, m := range g.UnresolvedIndirects {
			if !misses[m] {
				out.Unresolved = append(out.Unresolved, m)
				misses[m] = true
			}
		}
		for k, d := range g.Instructions {
			if d != nil && d.Instruction != nil {
				lengths[k.PC] = max(lengths[k.PC], d.Instruction.Length)
			}
		}
	}
	for addr, n := range lengths {
		for j := 0; j < int(n); j++ {
			off, err := repo.code.Offset(repo.image, byte(addr>>16), uint16(addr)+uint16(j))
			if err != nil || off < 0 || off >= len(marks) {
				out.Unmapped++
				continue
			}
			marks[off] |= 1
		}
	}
	for _, r := range repo.allDataRegions {
		for pc := int(r.Start); pc < int(r.End); pc++ {
			off, err := repo.code.Offset(repo.image, r.Bank, uint16(pc))
			if err == nil && off >= 0 && off < len(marks) {
				marks[off] |= 2
			}
		}
	}
	kinds := [...]string{"unclassified", "decoded", "data", "overlap"}
	for i := 0; i < len(marks); {
		j := i + 1
		for j < len(marks) && marks[j] == marks[i] {
			j++
		}
		out.Ranges = append(out.Ranges, CoverageRange{i, j, kinds[marks[i]]})
		i = j
	}
	return out
}

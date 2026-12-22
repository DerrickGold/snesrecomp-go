package regen

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// ROMReadHints describes static indexed operands. It cannot establish table
// semantics, hotness or an index bound. Consumers must map the full live read,
// check its width and fall back to normal accesses on every miss.
type ROMReadHints struct {
	Version          int           `json:"version"`
	SHA256           string        `json:"rom_sha256"`
	Mapper           string        `json:"mapper"`
	ROMBytes         int           `json:"rom_bytes"`
	Variants         int           `json:"variants"`
	DecodeIssues     int           `json:"decode_issues"`
	DynamicBankSites int           `json:"dynamic_bank_sites"`
	FixedROMSites    int           `json:"fixed_rom_sites"`
	Bases            []ROMReadBase `json:"physical_bases"`
}

type ROMReadBase struct {
	Offset int           `json:"offset"`
	Sites  []ROMReadSite `json:"sites"`
}

type ROMReadSite struct {
	PC                   uint32 `json:"pc"`
	Base                 uint32 `json:"cpu_base"`
	Index                ir.Reg `json:"index"`
	MaxDecodedReadBytes  int    `json:"max_decoded_read_bytes"`
	MaxDecodedIndexBytes int    `json:"max_decoded_index_bytes"`
}

// The graph set is the last discovery round, before emission, equivalence
// pruning or packing. Do not retain a graph or issue any reads at runtime.
func (out ROMReadHints) write(path string) error {
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(encoded, '\n'), 0644)
}

func collectROMReadHints(image rom.Image, graphs []*decoder.Graph, issues int) ROMReadHints {
	out := ROMReadHints{
		Version: 1, SHA256: fmt.Sprintf("%x", sha256.Sum256(image)),
		Mapper: image.Mapper().String(), ROMBytes: len(image),
		Variants: len(graphs) + issues, DecodeIssues: issues, Bases: []ROMReadBase{},
	}
	bases := map[int]map[uint32]ROMReadSite{}
	dynamic := map[uint32]bool{}
	for _, graph := range graphs {
		for _, d := range graph.Instructions {
			op, ok := indexedRead(d.Instruction)
			if !ok {
				continue
			}
			seg := op.Seg
			if seg.Kind == ir.AbsoluteBank {
				// DB is a runtime register. PB and DB need not match.
				dynamic[d.Key.PC] = true
				continue
			}
			if seg.Kind != ir.Long || seg.Bank == nil {
				continue
			}
			if _, ram := ir.FullWorkRAMBank(*seg.Bank); ram {
				continue
			}
			// Only admit the mapper's unambiguous ROM windows. In particular,
			// don't alias WRAM to a LoROM bank or treat device ports as ROM.
			offset, err := image.Offset(*seg.Bank, uint16(seg.Offset))
			if err != nil || offset < 0 || offset >= len(image) {
				continue
			}
			sites := bases[offset]
			if sites == nil {
				sites = map[uint32]ROMReadSite{}
				bases[offset] = sites
			}
			site := sites[d.Key.PC]
			site.PC = d.Key.PC
			site.Base = uint32(*seg.Bank)<<16 | seg.Offset
			site.Index = *seg.Index
			site.MaxDecodedReadBytes = max(site.MaxDecodedReadBytes, op.Width)
			site.MaxDecodedIndexBytes = max(site.MaxDecodedIndexBytes, ir.IndexWidth(d.Key.X&1))
			sites[d.Key.PC] = site
		}
	}
	out.DynamicBankSites = len(dynamic)
	for offset, sites := range bases {
		base := ROMReadBase{Offset: offset}
		for _, site := range sites {
			base.Sites = append(base.Sites, site)
		}
		sort.Slice(base.Sites, func(i, j int) bool { return base.Sites[i].PC < base.Sites[j].PC })
		out.FixedROMSites += len(sites)
		out.Bases = append(out.Bases, base)
	}
	sort.Slice(out.Bases, func(i, j int) bool { return out.Bases[i].Offset < out.Bases[j].Offset })
	return out
}

// Require one indexed read with no writeback to memory. Pointer reads
// and direct-page operands are deliberately outside the initial census.
func indexedRead(instruction *cpu65816.Instruction) (ir.Read, bool) {
	id := 0
	var read ir.Read
	for _, op := range lowering.Lower(instruction, func() ir.Value { id++; return ir.Value{ID: id} }) {
		switch v := op.(type) {
		case ir.Write:
			return ir.Read{}, false
		case ir.Read:
			if read.Width != 0 {
				return ir.Read{}, false
			}
			read = v
		}
	}
	return read, read.Seg.Index != nil && (read.Width == 1 || read.Width == 2)
}

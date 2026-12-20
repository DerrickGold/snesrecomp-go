package regen

import (
	"encoding/json"

	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regionfx"
)

func (repo *repository) writeEffectReport(path, source string, results map[byte][]*emitter.FunctionResult) error {
	canonical := func(pc uint32) uint32 {
		return uint32(canonicalBank(repo.byBank, byte(pc>>16)))<<16 | pc&0xffff
	}
	var routines []regionfx.Routine
	for _, bank := range repo.banks {
		opt := repo.bankDecodeOptions(bank)
		for i, r := range results[bank.ID] {
			if r == nil {
				continue
			}
			entry := bank.Config.Entries[i]
			k := regionfx.Key{PC: uint32(bank.ID)<<16 | uint32(entry.Start), M: entry.EntryMX.M & 1, X: entry.EntryMX.X & 1}
			routine := r.InspectEffects(k, repo.functionOptions(bank, entry, opt))
			for _, term := range routine.Terms {
				if term.Call != nil {
					term.Call.PC = canonical(term.Call.PC)
				}
			}
			routines = append(routines, routine)
		}
	}
	// Preserve all live interrupt widths. An omitted or shared vector cannot
	// justify a proof based on just the other handler.
	var vectors []regionfx.Key
	for _, v := range config.AppendAutoVectorEntries(repo.image, nil) {
		if v.Name == "I_NMI" || v.Name == "I_IRQ" {
			vectors = append(vectors, regionfx.Key{PC: canonical(uint32(v.Start)), M: v.EntryMX.M, X: v.EntryMX.X})
		}
	}
	report := regionfx.Analyze(routines, vectors)
	report.Source = source
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = writeIfChanged(path, string(data)+"\n")
	return err
}

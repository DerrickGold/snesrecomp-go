package regen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"os"
	"path/filepath"
)

// Stream the final variants in bank order. Avoid duplicating the complete
// IR in memory and leave a previous report intact on write failure.
func (repo *repository) writeIRReport(path string, results map[byte][]*emitter.FunctionResult) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ir-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	for _, bank := range repo.banks {
		for _, r := range results[bank.ID] {
			if r != nil && len(r.IRReport) > 0 {
				if _, err = f.Write(r.IRReport); err != nil {
					f.Close()
					return err
				}
			}
		}
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

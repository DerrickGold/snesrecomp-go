package regen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
)

// A target may supply a set of graph-reachable blocks. Treat it as a
// preference only. A stale PC cannot become a root or a proof.
func readPlacement(path string, fast int) (*codegen.PackedPlacement, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var spec struct {
		NativeUnits  int      `json:"native_units"`
		HandlerSwaps int      `json:"handler_swaps"`
		Preferred    []uint32 `json:"preferred_pcs"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err = d.Decode(&spec); err != nil {
		return nil, err
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("unexpected content after placement policy")
	}
	if spec.NativeUnits < 0 || spec.HandlerSwaps < 0 || spec.HandlerSwaps > fast || spec.NativeUnits == 0 && spec.HandlerSwaps == 0 {
		return nil, fmt.Errorf("expected a positive native budget or handler exchange count within the direct table size")
	}
	p := &codegen.PackedPlacement{NativeUnits: spec.NativeUnits, HandlerSwaps: spec.HandlerSwaps, Preferred: map[uint32]bool{}}
	for _, pc := range spec.Preferred {
		if pc > 0xffffff {
			return nil, fmt.Errorf("preferred PC %#x exceeds 24 bits", pc)
		}
		p.Preferred[pc] = true
	}
	return p, nil
}

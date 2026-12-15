package main

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// annotate uses guarded helper completions only. Samples at an address or
// an entry followed by a fallback cannot prove a fast path was exercised.
func (s *summary) annotate(m optimization.Manifest, r codegen.OptimizationReport) error {
	if m.Version != 1 || m.Source == "" || m.Source != r.Source || m.Generated == "" || m.Generated != r.Generated {
		return fmt.Errorf("manifest requires --report from the same generation (semantic and generated SHA-256)")
	}
	if r.IROps != nil && m.IROps != nil && *r.IROps != *m.IROps {
		return fmt.Errorf("manifest IR operation counts disagree with report")
	}
	if s.IROps == nil {
		s.IROps = m.IROps
	}
	families := map[string]string{
		"shared-proofs": "SHARED_PROOF", "interrupt-dma": "IRQ_DMA", "interrupt-registers": "IRQ_REGISTERS",
		"interrupt-frames": "INTERRUPT_FRAMES", "ppu-writes": "PPU_WRITES", "gathers": "GATHERS",
	}
	missing := map[string]bool{}
	for _, name := range s.Unlinked {
		missing[r.Helpers[name]] = true
	}
	for i := range m.Passes {
		p := &m.Passes[i]
		p.Exercised = nil
		if !p.Enabled || s.Window == nil {
			continue
		}
		name := p.Name
		if key, ok := families[name]; ok {
			name = key
		}
		f := s.Families[name]
		if f == nil || f.Linked == 0 {
			continue
		}
		success := f.Calls.One > 0
		if name == p.Name {
			// Region return values also encode selected continuation exits.
			success = success || f.Calls.Other > 0
		} else if f.Calls.Other != 0 && !success {
			continue
		}
		if success || (f.Calls.Unfinished == 0 && !missing[name]) {
			p.Exercised = &success
		}
	}
	m.Runtime = "unmeasured"
	if s.Window != nil {
		m.Runtime = "successful returns from linked helpers in the profile window (null when unmeasured)"
	}
	s.Manifest = &m
	return nil
}

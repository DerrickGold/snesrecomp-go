package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestIRReport(t *testing.T) {
	o := promotedOptions(t, choiceProgram, choiceConfig)
	o.PromotedReport = ""
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	plain := outputOf(t, o)
	o.IRReport = filepath.Join(t.TempDir(), "ir.jsonl")
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	if outputOf(t, o) != plain {
		t.Fatal("IR reporting changed output")
	}
	data, err := os.ReadFile(o.IRReport)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"Kind":`)) {
		t.Fatal("missing typed operations")
	}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var b struct {
			Name   string
			Before []json.RawMessage
			Block  struct{ PC uint32 }
		}
		if err := json.Unmarshal(line, &b); err != nil || b.Name == "" || b.Block.PC == 0 || len(b.Before) == 0 {
			t.Fatalf("bad IR row: %s", line)
		}
	}
	o.ProgramReport = o.IRReport
	if _, err := Run(o); err == nil {
		t.Fatal("accepted conflicting report paths")
	}
}

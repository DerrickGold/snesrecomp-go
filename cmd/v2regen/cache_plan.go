package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/regen"
)

func cachePlan(args []string) error {
	flags := flag.NewFlagSet("cache-plan", flag.ContinueOnError)
	report := flags.String("regions", "", "v1 region report from discovery")
	records := flags.String("records", "", "JSON array of per-PC packed bytes and candidate markers")
	var limits ir.CacheLimits
	flags.IntVar(&limits.InstructionBytes, "instruction-bytes", 0, "usable instruction cache bytes")
	flags.IntVar(&limits.DataBytes, "data-bytes", 0, "usable data cache bytes")
	flags.IntVar(&limits.LineBytes, "line-bytes", 0, "shared cache line size")
	flags.IntVar(&limits.NativeScale, "native-scale", 0, "estimated native bytes per packed byte")
	flags.IntVar(&limits.Budget, "record-budget", -1, "global promotion limit in packed bytes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *report == "" || *records == "" {
		return fmt.Errorf("cache-plan requires --regions and --records and no positional arguments")
	}
	p, err := regen.NativeCachePlan(*report, *records, limits)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(p)
}

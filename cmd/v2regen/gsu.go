package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/gsu"
	"github.com/DerrickGold/snesrecomp-go/internal/gsu/launch"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
	"github.com/DerrickGold/snesrecomp-go/internal/tooling"
)

// Emit the GSU translation independently of 65816 generation. Explicit
// entries select exactly the program requested, including for test images
// with no cartridge header. Inferred entries retain all their evidence.
func translateGSU(args []string) error {
	flags := flag.NewFlagSet("gsu", flag.ContinueOnError)
	input := flags.String("rom", "", "SNES ROM image (copier header optional)")
	out := flags.String("out", "", "generated C file or - for stdout")
	report := flags.String("report", "", "JSON file for launch evidence and translation coverage, or - for stdout")
	math := flags.Bool("experimental-math", false, "combine exact products and reductions across Super FX scheduling regions")
	branches := flags.Bool("experimental-paired-branches", false, "share credit checks for paired Super FX branch destinations")
	masks := flags.Bool("experimental-mask-loops", false, "fold bounded Super FX mask walks into native pixel loops")
	components := flags.Bool("experimental-loop-components", false, "isolate closed Super FX loop graphs from scalar restart code")
	edgeLocals := flags.Bool("experimental-edge-locals", false, "pass live Super FX register values across native region edges")
	guarded := flags.Bool("experimental-guarded-loops", false, "combine counted Super FX memory loops with conditional exits")
	streams := flags.Bool("experimental-rom-streams", false, "batch sequential ROM latches in proven counted loops (extra native code)")
	layout := flags.Bool("experimental-region-layout", false, "place bounded Super FX groups by graph affinity and link guarded returns")
	cluster := flags.Bool("experimental-page-clusters", false, "group linked Super FX dispatch pages in one C function")
	limit := flags.Int("max-instructions", 65536, "maximum number of statically decoded instructions")
	var entries, hooks []uint32
	flags.Func("entry", "GSU entry BB:AAAA in hex (repeatable, replaces automatic Super FX launch discovery)", func(text string) error {
		pc, err := tooling.ParseProgramAddress(text)
		if err != nil {
			return err
		}
		entries = append(entries, pc)
		return nil
	})
	flags.Func("hook", "offer a compiled GSU region at BB:AAAA to the host (repeatable, does not add a root)", func(text string) error {
		pc, err := tooling.ParseProgramAddress(text)
		if err != nil {
			return err
		}
		hooks = append(hooks, pc)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *input == "" || *out == "" && *report == "" || flags.NArg() != 0 {
		return errors.New("gsu needs --rom IMAGE and at least one of --out FILE.c or --report FILE.json")
	}
	if *limit <= 0 {
		return errors.New("--max-instructions must be positive")
	}
	if err := checkGSUPaths(*input, *out, *report); err != nil {
		return err
	}
	image, err := rom.Load(*input)
	if err != nil {
		return err
	}
	var launches []launch.Candidate
	if len(entries) == 0 {
		if image.Chip() != rom.SuperFX {
			return errors.New("automatic GSU discovery needs a recognized Super FX header with a valid checksum pair, or supply --entry BB:AAAA")
		}
		launches = launch.Discover(image)
		for _, site := range launches {
			entries = append(entries, site.Entry)
		}
		if len(entries) == 0 {
			return errors.New("no candidate GSU launches found, supply --entry BB:AAAA")
		}
		fmt.Fprintf(os.Stderr, "v2regen: gsu: %d candidate launch sites, reachability and completeness unproven\n", len(launches))
	}
	slices.Sort(entries)
	entries = slices.Compact(entries)
	program, err := (gsu.CompileOptions{ClusterPages: *cluster, RegionLayout: *layout, Math: *math}).Compile(image, entries, *limit, hooks...)
	if err != nil {
		return err
	}
	if *streams {
		program.EnableROMStreams()
	}
	if *masks {
		program.EnableMaskLoops()
	}
	if *guarded {
		program.EnableGuardedLoops()
	}
	if *branches {
		program.EnablePairedBranches()
	}
	if *components {
		program.EnableLoopComponents()
	}
	if *edgeLocals {
		program.EnableEdgeLocals()
	}
	if *out != "" {
		if err := writeGSU(*out, program.Emit); err != nil {
			return err
		}
	}
	if *report != "" {
		program.Report.Routines = program.Routines()
		return writeGSU(*report, func(w io.Writer) error {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Version  int                `json:"version"`
				Entries  []uint32           `json:"entries"`
				Launches []launch.Candidate `json:"launches,omitempty"`
				Program  gsu.Report         `json:"program"`
			}{1, entries, launches, program.Report})
		})
	}
	return nil
}

// Reject collisions before writing either output, including aliases to the ROM.
func checkGSUPaths(paths ...string) error {
	seen := map[string]os.FileInfo{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		name, err := filepath.Abs(p)
		if err != nil {
			return err
		}
		info, err := os.Stat(name)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		for other, prior := range seen {
			if name == other || info != nil && prior != nil && os.SameFile(info, prior) {
				return errors.New("--rom, --out and --report must use distinct paths")
			}
		}
		seen[name] = info
	}
	return nil
}

// Publishing by rename keeps failed emission from leaving a partial translation.
func writeGSU(path string, emit func(io.Writer) error) error {
	switch path {
	case "-":
		return emit(os.Stdout)
	case os.DevNull:
		return emit(io.Discard)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".gsu-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = emit(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
)

func hotBlocks(args []string) error {
	return writeHotBlocks(args, os.Stdout)
}

// Select a PC if any window of any run reaches the threshold. Adding the
// rates of separate runs would promote blocks that were cold in every run.
func writeHotBlocks(args []string, out io.Writer) error {
	f := flag.NewFlagSet("hot-blocks", flag.ContinueOnError)
	f.Usage = func() {
		fmt.Fprintln(f.Output(), "Usage: v2regen hot-blocks [options] RUN.hot [...] > compact-hot-pcs.txt")
		f.PrintDefaults()
	}
	rate := f.Float64("rate", 1, "minimum peak executions per guest tick")
	type interval struct{ first, last uint32 }
	var exclude []interval
	f.Func("exclude", "ignore a six-digit hex PC or inclusive FIRST-LAST range (repeatable)", func(s string) error {
		a, b, found := strings.Cut(s, "-")
		if !found {
			b = a
		}
		lo, ok := hotPC(a)
		hi, ok2 := hotPC(b)
		if !ok || !ok2 || hi < lo {
			return fmt.Errorf("expected six-digit PC or ascending FIRST-LAST")
		}
		exclude = append(exclude, interval{lo, hi})
		return nil
	})
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() == 0 {
		return fmt.Errorf("hot-blocks requires one or more .hot profiles")
	}
	if math.IsNaN(*rate) || math.IsInf(*rate, 0) || *rate < 0 {
		return fmt.Errorf("--rate must be finite and non-negative")
	}

	selected := map[uint32]bool{}
	for _, path := range f.Args() {
		if err := readHotBlocks(path, *rate, selected); err != nil {
			return err
		}
	}
	pcs := make([]uint32, 0, len(selected))
	for pc := range selected {
		if !slices.ContainsFunc(exclude, func(x interval) bool { return x.first <= pc && pc <= x.last }) {
			pcs = append(pcs, pc)
		}
	}
	if len(pcs) == 0 {
		return fmt.Errorf("no blocks selected for compact-hot-pcs.txt, check --rate and --exclude")
	}
	slices.Sort(pcs)
	b := bufio.NewWriter(out)
	for _, pc := range pcs {
		if _, err := fmt.Fprintf(b, "%06x\n", pc); err != nil {
			return err
		}
	}
	return b.Flush()
}

func hotPC(s string) (uint32, bool) {
	pc, err := strconv.ParseUint(s, 16, 24)
	return uint32(pc), len(s) == 6 && err == nil
}

func readHotBlocks(path string, threshold float64, selected map[uint32]bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	any := false
	for line := 1; lines.Scan(); line++ {
		text, _, _ := strings.Cut(lines.Text(), "#")
		fields := strings.Fields(text)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			return fmt.Errorf("%s:%d: expected PC PEAK_RATE TOTAL", path, line)
		}
		pc, ok := hotPC(fields[0])
		if !ok {
			return fmt.Errorf("%s:%d: expected six-digit hexadecimal guest PC", path, line)
		}
		total, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil || total == 0 {
			return fmt.Errorf("%s:%d: expected positive total", path, line)
		}
		rate, ok := hotRate(fields[1], total)
		if !ok {
			return fmt.Errorf("%s:%d: invalid peak rate %q", path, line, fields[1])
		}
		any = true
		if rate >= threshold {
			selected[pc] = true
		}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if !any {
		return fmt.Errorf("%s: no observed blocks", path)
	}
	return nil
}

func hotRate(s string, total uint64) (float64, bool) {
	if count, ticks, ok := strings.Cut(s, "/"); ok {
		peak, e1 := strconv.ParseUint(count, 10, 64)
		span, e2 := strconv.ParseUint(ticks, 10, 32)
		if e1 != nil || e2 != nil || peak == 0 || peak > total || span == 0 {
			return 0, false
		}
		return float64(peak) / float64(span), true
	}
	// Older host counters recorded a decimal peak rate.
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && v >= 0 && v <= float64(total)
}

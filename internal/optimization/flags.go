// Package optimization resolves guest code generation policies. These options
// are independent of the compiler used to build the generated C.
package optimization

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
)

type Request struct {
	Level     string
	Profile   string
	Overrides []string
	Manifest  string
}

// PromotionFlags contains the reporting and selection inputs shared by both
// drivers. The pass switches themselves are resolved through Request.
type PromotionFlags struct {
	HostSources                                []string
	PromoteBudget                              *int
	PromoteList, ProgramReport, PromotedReport string
}

func RegisterPromotion(flags *flag.FlagSet) *PromotionFlags {
	opts := &PromotionFlags{}
	flags.Func("host-source", "C file or folder of the port. -fdrop-unreached keeps every variant it names (repeatable)", func(path string) error {
		opts.HostSources = append(opts.HostSources, path)
		return nil
	})
	flags.Func("promote-budget", "most guest instructions that get a fast body from -fpromote-state. The routines that run most by a static estimate go first", func(text string) error {
		n, err := strconv.Atoi(text)
		opts.PromoteBudget = &n
		return err
	})
	flags.StringVar(&opts.PromoteList, "promote-list", "", "file that names routines for -fpromote-state, one on a line: \"+ PC\" always gets a fast body, \"- PC\" never, with MxXx behind it for one variant")
	flags.StringVar(&opts.ProgramReport, "program-report", "", "write what a platform can use to arrange the code and data of the game to JSON, see docs/PROGRAM_REPORT.md")
	flags.StringVar(&opts.PromotedReport, "promoted-report", "", "write what -fpromote-state covers of every routine, and what stops it, to JSON")
	return opts
}

// Register binds the same regeneration switches in both drivers. Use Parse
// for the joined forms (-O2, -fgraph-state and -fno-graph-state).
func Register(fs *flag.FlagSet, r *Request) {
	fs.Usage = func() { printUsage(fs) }
	fs.Func("O", "guest optimization preset (-O0, -O1, -O2, -O3, -Os or -Oz)", func(v string) error {
		switch v {
		case "0", "1", "2", "3", "s", "z":
			r.Level = "O" + v
			return nil
		default:
			return fmt.Errorf("unknown optimization level %q, want 0, 1, 2, 3, s or z", v)
		}
	})
	fs.Func("f", "override an individual pass (-fNAME or -fno-NAME, repeatable)", func(v string) error {
		if !known(strings.TrimPrefix(v, "no-")) {
			return fmt.Errorf("unknown optimization %q", v)
		}
		r.Overrides = append(r.Overrides, v)
		return nil
	})
	fs.StringVar(&r.Profile, "profile", "", "compact runtime contract (diagnostic or shipping), defaults to compact-code.json")
	fs.StringVar(&r.Manifest, "optimization-manifest", "", "write resolved guest optimizations and static coverage as JSON (full generation with a preset, profile or override defaults to OUT/optimization-manifest.json)")
}

// Only expand switches, never another flag's value (e.g. --optimize -O2,
// the host compiler option in snesbuild all). Preserve the flag package's
// stop-at-first-positional and -- handling.
func Parse(fs *flag.FlagSet, args []string) error {
	argv := append([]string(nil), args...)
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if a == "--" || a == "-" || !strings.HasPrefix(a, "-") {
			break
		}
		name, _, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		if f := fs.Lookup(name); f != nil {
			b, ok := f.Value.(interface{ IsBoolFlag() bool })
			if !hasValue && (!ok || !b.IsBoolFlag()) {
				i++
			}
			continue
		}
		if strings.HasPrefix(a, "-O") || strings.HasPrefix(a, "-f") {
			argv[i] = a[:2] + "=" + a[2:]
		}
	}
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional argument %q (use --flag=false for boolean flags)", fs.Arg(0))
	}
	return nil
}

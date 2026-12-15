// Package optimization resolves guest code generation policies. These options
// are independent of the compiler used to build the generated C.
package optimization

import (
	"flag"
	"fmt"
	"strings"
)

type Request struct {
	Level     string
	Profile   string
	Overrides []string
	Manifest  string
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

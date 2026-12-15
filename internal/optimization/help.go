package optimization

import (
	"flag"
	"fmt"
	"strings"
)

// Group the old spellings without changing their registration, parsing or
// validation. Only advertise switches supported by this particular command.
func printUsage(fs *flag.FlagSet) {
	out := fs.Output()
	active := flag.NewFlagSet(fs.Name(), flag.ContinueOnError)
	active.SetOutput(out)
	var legacy []string
	fs.VisitAll(func(f *flag.Flag) {
		name := strings.TrimPrefix(f.Name, "experimental-")
		switch {
		case f.Name == "prefix":
			legacy = append(legacy, "-prefix TEXT  ignored by regen")
		case f.Name == "experimental-semantic-ir":
			legacy = append(legacy, "-experimental-semantic-ir LIST  use -fNAME for each pass")
		case known(name):
			legacy = append(legacy, "-"+f.Name+"  use -f"+name)
		default:
			active.Var(f.Value, f.Name, f.Usage)
			active.Lookup(f.Name).DefValue = f.DefValue
		}
	})
	fmt.Fprintf(out, "Usage of %s:\n", fs.Name())
	active.PrintDefaults()
	fmt.Fprintln(out, "\nGuest passes (-fNAME or -fno-NAME):")
	col := 0
	for _, name := range passNames {
		if col+len(name)+1 > 78 {
			fmt.Fprintln(out)
			col = 0
		}
		if col == 0 {
			fmt.Fprint(out, " ")
			col++
		}
		fmt.Fprint(out, " ", name)
		col += 1 + len(name)
	}
	fmt.Fprintln(out)
	if len(legacy) > 0 {
		fmt.Fprintln(out, "\nCompatibility switches for existing scripts (see docs/BUILD_FLAGS.md):")
		for _, line := range legacy {
			fmt.Fprintln(out, "  "+line)
		}
	}
}

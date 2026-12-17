package regen

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/promote"
)

var promoteLineRE = regexp.MustCompile(`^([+-])\s*([0-9A-Fa-f]{2}):?([0-9A-Fa-f]{4})(?:\s+M([01])X([01]))?$`)

// readPromoteList reads which routines must or must not get a fast body. A
// line has + or -, a PC as in the report, and M0X0 to M1X1 for one variant.
// Text behind # is a comment.
func readPromoteList(path string) (promote.Choice, error) {
	if path == "" {
		return promote.Choice{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return promote.Choice{}, fmt.Errorf("--promote-list: %w", err)
	}
	lists := map[string]map[ir.HandlerKey]bool{"+": {}, "-": {}}
	for n, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		f := promoteLineRE.FindStringSubmatch(line)
		if f == nil {
			return promote.Choice{}, fmt.Errorf("--promote-list: %s:%d: want \"+ 80C836\" or \"- 80C836 M0X0\", got %q", path, n+1, line)
		}
		pc, _ := strconv.ParseUint(f[2]+f[3], 16, 32)
		for mx := uint8(0); mx < 4; mx++ {
			key := ir.HandlerKey{Address: uint32(pc), M: mx >> 1, X: mx & 1}
			if f[4] != "" && (f[4][0]-'0' != key.M || f[5][0]-'0' != key.X) {
				continue
			}
			if lists["+"][key] || lists["-"][key] {
				return promote.Choice{}, fmt.Errorf("--promote-list: %s:%d: %s is on the list already", path, n+1, f[2]+f[3])
			}
			lists[f[1]][key] = true
		}
	}
	var choice promote.Choice
	if len(lists["+"]) != 0 {
		choice.Always = func(k ir.HandlerKey) bool { return lists["+"][k] }
	}
	if len(lists["-"]) != 0 {
		choice.Never = func(k ir.HandlerKey) bool { return lists["-"][k] }
	}
	return choice, nil
}

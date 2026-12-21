package regen

import (
	"strings"
	"testing"
)

func TestRegionProfileValidation(t *testing.T) {
	const file = `{"version":1,"rom_sha256":"test","limit":2,"sites":[{"pc":32768,"m":1,"x":0,"hits":50}]}`
	if p, err := parseRegionProfile([]byte(file), "test"); err != nil || p.Limit != 2 || len(p.Hits) != 1 {
		t.Fatal(p, err)
	}
	for _, change := range [][2]string{{"test", "other"}, {`"x":0,`, ""}, {`"x":0`, `"x":2`}, {"32768", "16777216"}, {"50", "0"}, {"50", "-1"}, {`"limit":2`, `"limit":0`}, {`"version":1`, `"version":2`}, {`"pc"`, `"ip"`}, {"]}", `,{"pc":32768,"m":1,"x":0,"hits":1}]}`}, {"]}", "]}{}"}} {
		if _, err := parseRegionProfile([]byte(strings.Replace(file, change[0], change[1], 1)), "test"); err == nil {
			t.Fatal(change)
		}
	}
}

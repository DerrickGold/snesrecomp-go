package regen

import (
	"encoding/csv"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// hostCase is one instruction that gets to a register with a callback of the
// host. The values that lead there come from memory, so the planner cannot
// know them unless the case says so.
type hostCase struct {
	name   string
	setup  []byte // with sixteen-bit registers, D and DB zero
	access []byte
	eight  bool // the access runs with M set
	narrow bool // and with X set
	// inside says the address is plain enough for the fast body to do the
	// access itself. All others have to hand it back.
	inside bool
	// beside says the access stays off the register, if only just.
	beside bool
}

func low(v int) byte  { return byte(v) }
func high(v int) byte { return byte(v >> 8) }

// hostCases combines the ways to address memory with the registers.
func hostCases() (list []hostCase) {
	put := func(at byte, v int) []byte { return []byte{0xa9, low(v), high(v), 0x85, at} } // LDA #v, STA at
	join := func(parts ...[]byte) (out []byte) {
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	x := func(v int) []byte { return join(put(0x20, v), []byte{0xa6, 0x20}) } // LDX $20
	y := func(v int) []byte { return join(put(0x22, v), []byte{0xa4, 0x22}) } // LDY $22
	pointer := func(v int) []byte { return join(put(0x12, v>>16), put(0x10, v&0xffff)) }
	page := func(v int) []byte { return []byte{0xf4, low(v), high(v), 0x2b} }      // PEA, PLD
	bank := func(v int) []byte { return []byte{0xf4, low(v), low(v), 0xab, 0xab} } // PEA, PLB, PLB
	add := func(name string, setup, access []byte, inside bool) {
		for _, eight := range []bool{false, true} {
			list = append(list, hostCase{name: fmt.Sprintf("%s m%d", name, map[bool]int{true: 1}[eight]), setup: setup, access: access, eight: eight, inside: inside,
				beside: eight && strings.Contains(name, "a byte early") && !strings.Contains(name, "APUIO3")}) // that is APUIO2
		}
	}
	for _, r := range []struct {
		name     string
		reg      int
		op, long byte // of the main group: STA $80 or LDA $a0 and so on
	}{{"STA INIDISP", 0x2100, 0x80, 0}, {"STA APUIO0", 0x2140, 0x80, 0}, {"STA APUIO3", 0x2143, 0x80, 0}, {"LDA RDNMI", 0x4210, 0xa0, 0}, {"ADC RDNMI", 0x4210, 0x60, 0}} {
		abs := func(op byte, v int) []byte { return []byte{r.op | op, low(v), high(v)} }
		far := func(op byte, v int) []byte { return []byte{r.op | op, low(v), high(v), byte(v >> 16)} }
		dp := func(op, at byte) []byte { return []byte{r.op | op, at} }
		add(r.name+" abs", nil, abs(0x0d, r.reg), true)
		add(r.name+" abs, a byte early", nil, abs(0x0d, r.reg-1), true)
		add(r.name+" abs, bank 80", bank(0x80), abs(0x0d, r.reg), true)
		add(r.name+" long", nil, far(0x0f, r.reg), true)
		add(r.name+" long, bank bf", nil, far(0x0f, 0xbf0000|r.reg), true)
		add(r.name+" abs,X", x(0x200), abs(0x1d, r.reg-0x200), false)
		add(r.name+" abs,X, a byte early", x(0x1ff), abs(0x1d, r.reg-0x200), false)
		add(r.name+" abs,Y", y(0x1000), abs(0x19, r.reg-0x1000), false)
		add(r.name+" abs,X into the next bank", x(0x8000), abs(0x1d, r.reg+0x8000), false)
		add(r.name+" abs,X from bank 7f", join(x(r.reg+0x1000), bank(0x7f)), abs(0x1d, 0xf000), false)
		add(r.name+" long,X", x(0x3000), far(0x1f, r.reg-0x3000&0xffff), false)
		add(r.name+" long,X from bank 7f", x(r.reg+0x1000), far(0x1f, 0x7ff000), false)
		add(r.name+" long,X around the top", x(r.reg+0x1000), far(0x1f, 0xfff000), false)
		add(r.name+" dp", page(r.reg-0x10), dp(0x05, 0x10), true)
		add(r.name+" dp,X", join(x(0x40), page(r.reg-0x50)), dp(0x15, 0x10), false)
		add(r.name+" (dp)", pointer(r.reg), dp(0x12, 0x10), false)
		add(r.name+" (dp), bank 80", join(pointer(r.reg), bank(0x80)), dp(0x12, 0x10), false)
		add(r.name+" (dp),Y", join(pointer(r.reg-0x123), y(0x123)), dp(0x11, 0x10), false)
		add(r.name+" (dp),Y into the next bank", join(pointer(0xf000), y(r.reg+0x1000)), dp(0x11, 0x10), false)
		add(r.name+" [dp]", pointer(0x3f0000|r.reg), dp(0x07, 0x10), false)
		add(r.name+" [dp],Y", join(pointer(0x800000|r.reg-0x21), y(0x21)), dp(0x17, 0x10), false)
		add(r.name+" [dp],Y from bank 7f", join(pointer(0x7ff000), y(r.reg+0x1000)), dp(0x17, 0x10), false)
		add(r.name+" (dp,X)", join(pointer(r.reg), x(0x08)), dp(0x01, 0x08), false)
		add(r.name+" (sr,S),Y", join(y(0x33), []byte{0xf4, low(r.reg - 0x33), high(r.reg - 0x33)}), dp(0x13, 0x01), false)
	}
	// DMA gets to a callback only if its channels do, so the body may start it.
	add("STA MDMAEN", nil, []byte{0x8d, 0x0b, 0x42}, false)
	add("STA MDMAEN, a byte early", nil, []byte{0x8d, 0x0a, 0x42}, false)
	add("STA MDMAEN,X", x(0x200), []byte{0x9d, 0x0b, 0x40}, false)
	add("STA (dp) at MDMAEN", pointer(0x420b), []byte{0x92, 0x10}, false)
	add("TSB MDMAEN", nil, []byte{0x0c, 0x0b, 0x42}, false)
	// Instructions outside the main group.
	add("STZ abs", nil, []byte{0x9c, 0x00, 0x21}, true)
	add("STZ abs,X", x(0x300), []byte{0x9e, 0x00, 0x1e}, false)
	add("STX abs", x(0x1234), []byte{0x8e, 0x40, 0x21}, true)
	add("STY dp", join(y(0x55), page(0x2100)), []byte{0x84, 0x00}, true)
	add("LDX abs,Y", y(0x10), []byte{0xbe, 0x00, 0x42}, false)
	add("LDY abs", nil, []byte{0xac, 0x10, 0x42}, true)
	add("BIT abs,X", x(0x10), []byte{0x3c, 0x00, 0x42}, false)
	add("CPX abs", nil, []byte{0xec, 0x10, 0x42}, true)
	for _, reg := range []int{0x2100, 0x2142, 0x4210} {
		for _, shift := range []struct {
			name string
			op   byte
		}{{"INC", 0xee}, {"DEC", 0xce}, {"ASL", 0x0e}, {"LSR", 0x4e}, {"ROL", 0x2e}, {"ROR", 0x6e}} {
			add(fmt.Sprintf("%s %04x", shift.name, reg), nil, []byte{shift.op, low(reg), high(reg)}, false)
		}
		add(fmt.Sprintf("ROL %04x,X", reg), x(0x400), []byte{0x3e, low(reg - 0x400), high(reg - 0x400)}, false)
		add(fmt.Sprintf("TSB %04x", reg), nil, []byte{0x0c, low(reg), high(reg)}, false)
		add(fmt.Sprintf("TRB dp %04x", reg), page(reg), []byte{0x14, 0x00}, false)
	}
	add("PEI", page(0x4200), []byte{0xd4, 0x10, 0x7a}, false) // and PLY
	count := func(v int) []byte { return []byte{0xc2, 0x20, 0xa9, low(v), high(v)} }
	add("MVN over INIDISP", join(x(0x300), y(0x20f8)), join(count(15), []byte{0x54, 0x00, 0x7e}), false)
	add("MVP over the ports", join(x(0x380), y(0x2146)), join(count(6), []byte{0x44, 0x80, 0x7e}), false)
	add("MVN from RDNMI", join(x(0x420f), y(0x300)), join(count(3), []byte{0x54, 0x7e, 0x00}), false)
	// A byte index stays near its base, so the body can do these itself.
	list = append(list,
		hostCase{name: "STA abs,X with a byte index", setup: x(0x10), access: []byte{0x9d, 0xf0, 0x20}, eight: true, narrow: true, inside: true},
		hostCase{name: "LDA abs,Y with a byte index", setup: y(0x20), access: []byte{0xb9, 0xf0, 0x41}, eight: true, narrow: true, inside: true})
	return list
}

// TestPromotedHostRegisters runs each case from random machines. The host of
// the check calls back by the address an access really has, looks at every
// register and changes some, and the two bodies have to agree on all of it.
func TestPromotedHostRegisters(t *testing.T) {
	cases := hostCases()
	code, at := map[uint32][]byte{}, 0x8800
	var config strings.Builder
	config.WriteString("func Reset 8000 entry_mx:1,1\n")
	main := []byte{0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a}
	top := len(main)
	for n, c := range cases {
		routine := append([]byte{}, c.setup...)
		routine = append(routine, 0xa5, 0x40, 0x18, 0x69, 0x35, 0x12) // LDA $40, CLC, ADC #$1235, which D may have moved
		if c.eight || c.narrow {
			routine = append(routine, 0xe2, map[bool]byte{true: 0x20}[c.eight]|map[bool]byte{true: 0x10}[c.narrow])
		}
		routine = append(routine, c.access...)
		if strings.HasSuffix(strings.TrimRight(c.name, " m01"), "(sr,S),Y") {
			routine = append(routine, 0xfa) // PLX takes the pointer off
		}
		// Show A, X, Y and P in memory, with D and DB back at zero.
		routine = append(routine, 0x08, 0xf4, 0, 0, 0x2b, 0xf4, 0, 0, 0xab, 0xab, 0xc2, 0x30, 0x85, 0x44, 0x86, 0x46, 0x84, 0x48,
			0xe2, 0x20, 0x68, 0x85, 0x4a, 0xc2, 0x30, 0xa5, 0x44, 0x18, 0x65, 0x46, 0x85, 0x4c, 0x60)
		code[uint32(at)] = routine
		fmt.Fprintf(&config, "func H%d %04X entry_mx:0,0\n", n, at)
		main = append(main, 0x20, low(at), high(at))
		at += len(routine) + 1
	}
	back := top - len(main) - 3
	code[0x8000] = append(main, 0x82, low(back), high(back))
	if at > 0xff00 || len(main) > 0x700 {
		t.Fatalf("the cases end at %04x, the calls need %d bytes", at, len(main))
	}
	for _, output := range []string{"ordinary", "packed"} {
		t.Run(output, func(t *testing.T) {
			options := promotedOptions(t, code, config.String())
			checkedOutput(&options, output)
			found := promotedRun(t, options)
			build := filepath.Join(t.TempDir(), "build")
			buildPromotedCheck(t, build, options)
			t.Run("only looking", func(t *testing.T) {
				t.Setenv("SR_CHECK_CALLBACK", "read")
				if sums, out := runPromotedCheck(t, build, options, 12); sums["failed"] != 0 || sums["callbacks"] == 0 {
					t.Errorf("%v\n%s", sums, out)
				}
			})
			report, coverage := filepath.Join(t.TempDir(), "report.csv"), filepath.Join(t.TempDir(), "blocks.csv")
			t.Setenv("PROMOTED_CHECK_REPORT", report)
			t.Setenv("PROMOTED_CHECK_COVERAGE", coverage)
			sums, out := runPromotedCheck(t, build, options, 24)
			if sums["failed"] != 0 {
				t.Errorf("%v\n%s", sums, out)
			}
			variants, blocks := readCounts(t, report), readCounts(t, coverage)
			at := 0x8800
			for n, c := range cases {
				start, end := at, at+len(code[uint32(at)])
				at = end + 1
				key := fmt.Sprintf("%06X", start)
				if reason, ok := found[key+" M0X0"]; !ok || reason != "" {
					t.Errorf("%s: not promoted: %q", c.name, reason)
				}
				v := variants[key+",0,0"]
				back := 0
				for name, b := range blocks {
					if pc, _ := strconv.ParseInt(name[:6], 16, 32); int(pc) >= start && int(pc) < end {
						back += b["back_register"] + b["back_index"]
					}
				}
				switch {
				case c.beside:
					if v["callbacks"] != 0 || v["whole"] == 0 && c.inside {
						t.Errorf("%s (H%d): one byte should stay off the register, in the fast body: %v", c.name, n, v)
					}
				case v["equal"] == 0 || v["callbacks"] == 0:
					t.Errorf("%s (H%d): the register was never reached: %v", c.name, n, v)
				case c.inside && (v["whole"] == 0 || back != 0):
					t.Errorf("%s (H%d): the fast body should do this itself: whole %d, handed back %d", c.name, n, v["whole"], back)
				case !c.inside && back == 0:
					t.Errorf("%s (H%d): nothing was handed back: %v", c.name, n, v)
				}
			}
			t.Logf("%d instructions: %v", len(cases), sums)
		})
	}
}

// TestPromotedDisplayCallback has the programs with which an audit showed, in
// December 2026, that a promoted body could run a callback behind INIDISP with
// registers in CpuState that were out of date. One names the register, one
// gets there with an index and one through a pointer.
func TestPromotedDisplayCallback(t *testing.T) {
	program := maps.Clone(promotedProgram)
	// SEP #$20, LDX #$0200, LDA #$5A, STA $2100 or STA $1F00,X, RTS
	program[0x80e0] = []byte{0xe2, 0x20, 0xa2, 0x00, 0x02, 0xa9, 0x5a, 0x8d, 0x00, 0x21, 0x60}
	program[0x8080] = []byte{0xe2, 0x20, 0xa2, 0x00, 0x02, 0xa9, 0x5a, 0x9d, 0x00, 0x1f, 0x60}
	// SEP #$20, the pointer $2100 into $10, LDA #$5A, STA ($10), RTS
	program[0x8120] = []byte{0xe2, 0x20, 0xa9, 0x00, 0x85, 0x10, 0xa9, 0x21, 0x85, 0x11, 0xa9, 0x5a, 0x92, 0x10, 0x60}
	for _, output := range []string{"ordinary", "packed"} {
		t.Run(output, func(t *testing.T) {
			options := promotedOptions(t, program, promotedProgramConfig)
			checkedOutput(&options, output)
			promotedRun(t, options)
			build := filepath.Join(t.TempDir(), "build")
			buildPromotedCheck(t, build, options)
			for _, callback := range []string{"read", "change"} {
				for _, pc := range []string{"80e0", "8080", "8120"} {
					t.Run(callback+"_"+pc, func(t *testing.T) {
						t.Setenv("SR_CHECK_CALLBACK", callback)
						t.Setenv("PROMOTED_CHECK_ONLY", pc)
						sums, out := runPromotedCheck(t, build, options, 200)
						if sums["failed"] != 0 || sums["callbacks"] < 100 || sums["whole"]+sums["handed_back"] < 50 {
							t.Errorf("%v\n%s", sums, out)
						}
						t.Logf("%v", sums)
					})
				}
			}
		})
	}
}

// readCounts reads a table of the comparison, by the first three columns.
func readCounts(t *testing.T, path string) map[string]map[string]int {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]int{}
	for _, row := range rows[1:] {
		counts := map[string]int{}
		for i := 3; i < len(row); i++ {
			counts[rows[0][i]], _ = strconv.Atoi(row[i])
		}
		out[strings.Join(row[:3], ",")] = counts
	}
	return out
}

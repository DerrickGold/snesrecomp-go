package regen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestOrderedDeviceLoop(t *testing.T) {
	for _, tc := range []struct {
		name       string
		packed     bool
		pass, hook string
		change     int
		value      byte
		want       bool
	}{
		{"native", false, "ipl-streams", "", 0, 0, true},
		{"packed", true, "graph-state,algorithm-loops,ipl-streams", "", 0, 0, true},
		{"compared native", false, "ipl-streams", "", -1, 0, true},
		{"compared packed", true, "graph-state,algorithm-loops,ipl-streams", "", -1, 0, true},
		{"compared zero", true, "ipl-streams", "", -2, 0, false},
		{"compared short", false, "ipl-streams", "", -2, 2, false},
		{"compared hook", true, "ipl-streams", "hle_func_if 9230 Replace Ready\n", -1, 0, false},
		{"analysis only", false, "algorithm-ir", "", 0, 0, false},
		{"opposite compare", false, "ipl-streams", "", 8, 0xf0, false},
		{"different port", false, "ipl-streams", "", 14, 0x41, false},
		{"counter increments", false, "ipl-streams", "", 18, 0xe8, false},
		{"different token", false, "ipl-streams", "", 10, 0x3a, false},
		{"lost swap", true, "ipl-streams", "", 4, 0xea, false},
		{"index changes twice", true, "ipl-streams", "", 18, 0xc8, false},
		{"hooked reader", false, "ipl-streams", "hle_func_if 9230 Replace Ready\n", 0, 0, false},
		{"hooked owner", true, "ipl-streams", "hle_func_if 8100 Replace Ready\n", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := func(name string) string { return filepath.Join(dir, name) }
			put := func(name string, b []byte) {
				t.Helper()
				if err := os.WriteFile(path(name), b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			img := make([]byte, 0x8000)
			// A retry nested inside a word store with a byte token. The word
			// store and the decrement are in a different block from the poll.
			copy(img[0x100:], []byte{0xeb, 0x20, 0x30, 0x92, 0xeb, 0xcd, 0x40, 0x21, 0xd0, 0xfb, 0x1a, 0xc2, 0x20, 0x8d, 0x40, 0x21, 0xe2, 0x20, 0xca, 0xd0, 0xeb, 0x60})
			copy(img[0x1230:], []byte{0xb7, 0x56, 0xc8, 0xd0, 0x05, 0xa0, 0x00, 0xa0, 0xe6, 0x58, 0x60})
			if tc.change < 0 {
				lo, hi := byte(0x39), byte(0x7a)
				if tc.change == -2 {
					lo, hi = tc.value, 0
				}
				copy(img[0x1230:], []byte{0xb7, 0x56, 0xc8, 0xc0, lo, hi, 0xd0, 5, 0xe6, 0x58, 0xa0, 0x12, 0x34, 0x60})
				// A speculative X8 entry can consume RTS as an operand. Bound those variants.
				copy(img[0x123e:], []byte{0x60, 0x60, 0x60, 0x60})
			} else if tc.change != 0 {
				img[0x100+tc.change] = tc.value
			}
			put("image.sfc", img)
			put("bank00.cfg", []byte("bank = 00\nfunc Send 8100 entry_mx:1,0\nfunc Fetch 9230 entry_mx:1,0\n"+tc.hook))
			put("compact-code.json", []byte(`"shipping"`))
			if tc.packed {
				put("compact-hot-pcs.txt", []byte("008000\n"))
			}
			o := Options{ConfigDir: dir, ROMPath: path("image.sfc"), OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true, ExperimentalPackedFlow: tc.packed, ExperimentalSemanticIR: tc.pass, LoopRegionReport: path("loops.json"), OptimizationReport: path("sites.json")}
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			get := func(f string) []byte {
				t.Helper()
				d, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				return d
			}
			var graph regions.Graph
			if err := json.Unmarshal(get(o.LoopRegionReport), &graph); err != nil {
				t.Fatal(err)
			}
			if tc.want || tc.name == "analysis only" {
				if graph.Algorithms == nil || len(graph.Algorithms.DeviceLoops) != 1 {
					t.Fatalf("missing transaction in %+v", graph.Loops)
				}
				d := graph.Algorithms.DeviceLoops[0]
				poll := graph.Nodes[d.Poll]
				if !poll.StateBarrier || poll.Start.Address != 0x8105 || d.Reader == nil || d.Reader.PointerDP != 0x56 || d.Reader.ReturnWord != 0x8103 || !d.Reader.LoadNZ {
					t.Fatalf("lost poll or reader effects: %+v %+v", poll, d.Reader)
				}
				plan, ok := d.IPL(poll.Start.Address)
				if !ok || (tc.change == -1 && (plan.Limit != 0x7a39 || !d.Reader.BankFirst)) || (tc.change >= 0 && plan.Limit != 0) {
					t.Fatalf("invalid stream bound %+v", plan)
				}
				d.Reader.Compare = !d.Reader.Compare
				if _, ok := d.IPL(poll.Start.Address); ok {
					t.Fatal("accepted inconsistent CPY and limit")
				}
				d.Reader.Compare = !d.Reader.Compare
				d.Reader.LoadNZ = false
				if _, ok := d.IPL(poll.Start.Address); ok {
					t.Fatal("accepted erased packed status write")
				}
			}
			var sites struct{ Sites map[string][]uint32 }
			if err := json.Unmarshal(get(o.OptimizationReport), &sites); err != nil {
				t.Fatal(err)
			}
			if got := sites.Sites["IPL_STREAMS"]; (len(got) != 0) != tc.want || len(got) > 1 || len(got) > 0 && got[0] != 0x8105 {
				t.Fatalf("unexpected poll report %v", got)
			}
			files, err := filepath.Glob(filepath.Join(o.OutputDir, "*.c"))
			if err != nil || len(files) == 0 {
				t.Fatal("no generated source", err)
			}
			var src strings.Builder
			for _, f := range files {
				src.Write(get(f))
			}
			text := src.String()
			wantCalls := 0
			if tc.want {
				wantCalls = 1
			}
			if count := strings.Count(text, "cpu_offer_ipl_stream(") + strings.Count(text, "cpu_offer_ipl_stream_limit("); count != wantCalls {
				t.Fatalf("expected %d offers, found %d", wantCalls, count)
			}
			call := "cpu_offer_ipl_stream(cpu, 0x008105u, 0x2140u, 0x56u, 0x8103u)"
			if tc.change == -1 {
				call = "cpu_offer_ipl_stream_limit(cpu, 0x008105u, 0x2140u, 0x56u, 0x8103u, 0x7a39u)"
			}
			if tc.want && (!strings.Contains(text, call) || strings.Contains(text, "cpu_offer_apu_upload(cpu, 0x008105u")) {
				t.Fatal("wrong or duplicate upload contract")
			}
			if !tc.want && tc.change != 8 && !strings.Contains(text, "cpu_offer_apu_upload(cpu, 0x008105u") {
				t.Errorf("lost ordinary offer on %s", tc.name)
			}
		})
	}
}

// A word payload and a separate byte token must never inherit the byte
// protocol just because both wait on the first APU port. Keep the explicit
// side-arm write and the conditional counter exit in the ordered graph.
func TestOrderedWordPoll(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		packed, hook, badSide, byteOnly bool
	}{
		{name: "native"}, {name: "packed", packed: true},
		{name: "byte only", byteOnly: true},
		{name: "opaque owner", packed: true, hook: true}, {name: "unmodeled side effect", badSide: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := func(f string) string { return filepath.Join(dir, f) }
			write := func(name string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path(name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			img := make([]byte, 0x8000)
			copy(img[0x300:], []byte{
				0xb7, 0x60, 0xc8, 0xc8, 0xd0, 0x02, 0xe6, 0x61,
				0xec, 0x40, 0x21, 0xd0, 0xfb, 0xe8, 0x8d, 0x41,
				0x21, 0x8e, 0x40, 0x21, 0xc6, 0x70, 0xd0, 0xe8, 0x60})
			if tc.badSide {
				img[0x306] = 0x85
			} // STA dp instead of INC dp
			write("image.sfc", img)
			cfg := "bank = 00\nfunc Tx 8300 entry_mx:0,1\n"
			if tc.hook {
				cfg += "hle_func_if 8300 Replace Ready\n"
			}
			write("bank00.cfg", []byte(cfg))
			write("compact-code.json", []byte(`"shipping"`))
			if tc.packed {
				write("compact-hot-pcs.txt", []byte("008000\n"))
			}
			o := Options{ConfigDir: dir, ROMPath: path("image.sfc"), OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true,
				ExperimentalPackedFlow: tc.packed, ExperimentalSemanticIR: "graph-state,algorithm-loops,ipl-streams", LoopRegionReport: path("loops.json"), OptimizationReport: path("sites.json")}
			if !tc.byteOnly {
				o.ExperimentalSemanticIR += ",word-streams"
			}
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(o.LoopRegionReport)
			if err != nil {
				t.Fatal(err)
			}
			var g regions.Graph
			if err := json.Unmarshal(b, &g); err != nil {
				t.Fatal(err)
			}
			report, err := os.ReadFile(o.OptimizationReport)
			var sites struct{ Sites map[string][]uint32 }
			if err != nil || json.Unmarshal(report, &sites) != nil {
				t.Fatal("missing optimization report", err)
			}
			wantOffer := !tc.hook && !tc.badSide && !tc.byteOnly
			if got := sites.Sites["WORD_STREAMS"]; len(got) > 1 || (len(got) > 0) != wantOffer || len(got) > 0 && got[0] != 0x8308 || len(sites.Sites["IPL_STREAMS"]) != 0 {
				t.Fatalf("wrong stream attribution: %+v", sites)
			}
			files, err := filepath.Glob(filepath.Join(o.OutputDir, "*.c"))
			if err != nil || len(files) == 0 {
				t.Fatal("missing generated source", err)
			}
			var src strings.Builder
			for _, f := range files {
				data, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				src.Write(data)
			}
			const offer = " && !cpu_offer_apu_word_stream(cpu, 0x008308u, 0x2140u, 0x60u, 0x70u, 2u, ((const uint32[]){0x00830du, 0x008300u}))"
			if strings.Contains(src.String(), offer) != wantOffer || !wantOffer && strings.Contains(src.String(), "cpu_offer_apu_word_stream(") || tc.byteOnly && !strings.Contains(src.String(), "cpu_poll_apu_port_x(cpu, 0x008308u") {
				t.Fatal("unexpected word offer or missing scalar fallback")
			}
			l := g.Algorithms.DeviceLoops
			if tc.hook || tc.badSide {
				if len(l) != 0 {
					t.Fatal("crossed unknown effects")
				}
				return
			}
			if len(l) != 1 {
				t.Fatalf("expected one word transaction, got %d in %+v", len(l), g.Loops)
			}
			d := l[0]
			if _, ok := d.IPL(g.Nodes[d.Poll].Start.Address); ok || d.Token != "X" || d.Width != 1 || d.Reader != nil || d.Address != 0x2140 {
				t.Fatalf("wrong protocol %+v", d)
			}
			if d.WordTransfer == nil || d.WordTransfer.PointerDP != 0x60 || d.WordTransfer.CounterDP != 0x70 {
				t.Fatalf("lost typed word stream %+v", d.WordTransfer)
			}
			for _, change := range []struct {
				name   string
				slot   int
				mutate func(*regions.StreamEvent)
			}{
				{"token width", 2, func(e *regions.StreamEvent) { e.Width = 2 }},
				{"payload width", 1, func(e *regions.StreamEvent) { e.Width = 1 }},
				{"different payload port", 1, func(e *regions.StreamEvent) { e.Offset++ }},
				{"pointer alias", 3, func(e *regions.StreamEvent) { e.Offset = 0x5f }},
				{"carry alias", 3, func(e *regions.StreamEvent) { e.Offset = 0x62 }},
				{"counter wrap", 3, func(e *regions.StreamEvent) { e.Offset = 255 }},
				{"wrong rollover", 8, func(e *regions.StreamEvent) { e.Offset++ }},
				{"lost status", 5, func(e *regions.StreamEvent) { e.LoadNZ = false }},
			} {
				old := d.Events[change.slot]
				change.mutate(&d.Events[change.slot])
				if d.WordProtocol() != nil {
					t.Errorf("accepted %s", change.name)
				}
				d.Events[change.slot] = old
			}
			want := []string{"step", "write", "write", "step-memory", "exit-zero", "load-indexed", "step", "step", "step-if-zero"}
			if len(d.Events) != len(want) {
				t.Fatalf("events %+v", d.Events)
			}
			for i, e := range d.Events {
				if e.Kind != want[i] {
					t.Fatalf("event %d = %+v", i, e)
				}
			}
			e := d.Events
			if e[1].Width != 2 || e[1].Offset != 0x2141 || e[2].Width != 1 || e[2].Offset != 0x2140 ||
				e[3].Offset != 0x70 || e[3].Delta != -1 || e[5].Offset != 0x60 || e[8].Offset != 0x61 || e[8].Delta != 1 {
				t.Fatalf("missing operands %+v", e)
			}
		})
	}
}

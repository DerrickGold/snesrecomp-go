package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One direct vector and one JSL / RTI thunk. Both handlers include a
// beam wait, a PPU sequence and a real stack save and restore. Compile
// the same image through packed and native paths with pass combinations.
func TestInterruptComposition(t *testing.T) {
	dir := t.TempDir()
	put := func(file string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compact-code.json", []byte(`"shipping"`))
	put("bank00.cfg", []byte("bank = 00\nauto_vectors\nfunc Child 8120\n"))
	image := make([]byte, 0x8000)
	copy(image[0x7fea:], []byte{0, 0x80, 0, 0, 0, 0x81})
	copy(image[0x100:], []byte{0x22, 0x20, 0x81, 0x00, 0x40})
	for _, pc := range []int{0, 0x120} {
		body := []byte{0x08, 0xc2, 0x30, 0x8b, 0x4b, 0xab, 0x48, 0xda, 0x5a, 0xe2, 0x30,
			0xad, 0x12, 0x42, 0x29, 0x40, 0xf0, 0xf9}
		for j := byte(0); j < 4; j++ {
			body = append(body, 0xa5, 0x10+j, 0x8d, 0x0d+j/2, 0x21)
		}
		body = append(body, 0xc2, 0x30, 0x7a, 0xfa, 0x68, 0xab, 0x28, 0x40)
		if pc != 0 {
			body[len(body)-1] = 0x6b
		}
		copy(image[pc:], body)
	}
	put("fixture.sfc", image)
	generate := func(flags string, composed bool, jobs int) []byte {
		t.Helper()
		o := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
			CompactCode: true, ExperimentalComposedIR: composed, ExperimentalSemanticIR: flags, ExperimentalDirectRoutes: true,
			ExperimentalPackedFlow: true, AllowStubs: true, Jobs: jobs}
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		var data []byte
		for _, name := range []string{"compact_v2.h", "compact_v2.c", "bank00_v2.c"} {
			b, err := os.ReadFile(filepath.Join(o.OutputDir, name))
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, b...)
		}
		return data
	}
	const together = "interrupt-routes,interrupt-frames,fusion,live,beam-polls,ppu-writes,entries,callbacks"
	for _, packed := range []bool{false, true} {
		if packed {
			put("compact-hot-pcs.txt", []byte("008100\n"))
		}
		for _, flags := range []string{"", "beam-polls,ppu-writes", "interrupt-frames", "interrupt-dispatch", "interrupt-phases", "interrupt-calls", "interrupt-routes", together} {
			video, frames := strings.Contains(flags, "ppu-writes"), strings.Contains(flags, "interrupt-frames")
			routes := strings.Contains(flags, "interrupt-routes")
			dispatch := routes || strings.Contains(flags, "interrupt-dispatch")
			calls := routes || strings.Contains(flags, "interrupt-calls")
			data := generate(flags, flags == together, 1)
			if flags == together && !bytes.Equal(data, generate("callbacks,entries,ppu-writes,beam-polls,live,fusion,interrupt-frames,interrupt-phases,interrupt-calls,interrupt-dispatch", true, 3)) {
				t.Fatal("worker count or independent flag order changed output")
			}
			for marker, want := range map[string]bool{
				"SEMANTIC_IRQ_VECTOR 2": dispatch, "SEMANTIC_IRQ_JSL 1": calls, "sr_compact_irq_jsl(cpu,": calls,
				"SEMANTIC_INTERRUPT_WRAPPERS 1": frames, "SEMANTIC_INTERRUPT_PAIRED 2": frames,
				"SEMANTIC_INTERRUPT_SAVES 2": frames, "SEMANTIC_INTERRUPT_RESTORES 2": frames,
				"int sr_compact_interrupt_": frames, "!sr_interrupt_stack_ready(cpu)": frames || calls,
				"SEMANTIC_PPU_WRITES 2": video, "SEMANTIC_BEAM_POLLS 2": video,
			} {
				if bytes.Contains(data, []byte(marker)) != want {
					t.Errorf("packed=%t flags=%q expected %s=%t\n%.780s", packed, flags, marker, want, data)
				}
			}
		}
	}
}

// A long jump to the high mirror can resolve to a public body emitted in
// the low bank. Keep the actual runtime bank for PHK and the live JMP.
func TestInterruptMirror(t *testing.T) {
	dir := t.TempDir()
	image := make([]byte, 0x8000)
	copy(image[0x7fea:], []byte{0, 0x80})
	copy(image, []byte{0x5c, 0x10, 0x80, 0x80})
	copy(image[16:], []byte{0xc2, 0x30, 0x0b, 0x48, 0xda, 0x5a, 0x6c, 0x24, 0x00})
	for file, data := range map[string][]byte{
		"fixture.sfc": image, "compact-code.json": []byte(`"shipping"`),
		"bank00.cfg": []byte("bank = 00\nauto_vectors\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	opt := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
		CompactCode: true, ExperimentalSemanticIR: "interrupt-frames,interrupt-routes", AllowStubs: true, Jobs: 1}
	if _, err := Run(opt); err != nil {
		t.Fatal(err)
	}
	var text string
	for _, file := range []string{"compact_v2.h", "compact_v2.c", "bank00_v2.c"} {
		data, err := os.ReadFile(filepath.Join(opt.OutputDir, file))
		if err != nil {
			t.Fatal(err)
		}
		text += string(data)
	}
	for _, marker := range []string{"SEMANTIC_INTERRUPT_SAVES 1", "cpu->PB = 0x80", "sr_read_wram16(cpu, 0x0024u)", "SEMANTIC_IRQ_POINTER 1", "sr_compact_interrupt_"} {
		if !strings.Contains(text, marker) {
			t.Errorf("missing %q in generated mirrored handler", marker)
		}
	}
	if strings.Contains(text, "SEMANTIC_INTERRUPT_PAIRED") {
		t.Fatal("unresolved RAM jump classified as a closed handler")
	}
}

// A child can be shared with a non-interrupt caller. Follow one child
// layer, without treating every reachable subroutine as an interrupt.
func TestInterruptChildFrontier(t *testing.T) {
	dir := t.TempDir()
	image := make([]byte, 0x8000)
	copy(image[0x7fea:], []byte{0, 0x80})
	copy(image, []byte{0x20, 0x20, 0x80, 0x40})
	copy(image[0x20:], []byte{0x20, 0x40, 0x80, 0x60})
	copy(image[0x40:], []byte{0x20, 0x60, 0x80, 0x60})
	image[0x60] = 0x60
	copy(image[0x80:], []byte{0x20, 0x20, 0x80, 0x60})
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("fixture.sfc", image)
	put("compact-code.json", []byte(`"shipping"`))
	put("bank00.cfg", []byte("bank = 00\nauto_vectors\nfunc Child 8020\nfunc Grandchild 8040\nfunc Leaf 8060\nfunc Other 8080\n"))
	for _, packed := range []bool{false, true} {
		if packed {
			put("compact-hot-pcs.txt", []byte("008060\n"))
		}
		for _, direct := range []bool{false, true} {
			opt := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
				CompactCode: true, ExperimentalSemanticIR: "interrupt-calls", ExperimentalDirectRoutes: direct,
				ExperimentalPackedFlow: true, AllowStubs: true, Jobs: 3}
			if _, err := Run(opt); err != nil {
				t.Fatal(err)
			}
			header, err := os.ReadFile(filepath.Join(opt.OutputDir, "compact_v2.h"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(header, []byte("SNESRECOMP_SEMANTIC_IRQ_JSR 2\n")) {
				t.Errorf("packed=%t direct=%t expected only the vector and child calls\n%.900s", packed, direct, header)
			}
		}
	}
}

// A phase handler is a separately emitted function. Its ordinary call must
// remain visible to discovery even if phase specialization itself is off.
func TestInterruptPhaseComposition(t *testing.T) {
	dir := t.TempDir()
	image := make([]byte, 0x8000)
	copy(image[0x7fea:], []byte{0, 0x80})
	copy(image, []byte{0xfc, 0, 0x81, 0x40})
	copy(image[0x100:], []byte{0x20, 0x80, 0x40, 0x80})
	copy(image[0x20:], []byte{0x20, 0x60, 0x80, 0x60})
	image[0x40], image[0x60] = 0x60, 0x60
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("fixture.sfc", image)
	put("compact-code.json", []byte(`"shipping"`))
	put("bank00.cfg", []byte("bank = 00\nauto_vectors\nindirect_dispatch 8000 2 idx:X tables:8100 transfer:call\nfunc Phase 8020\nfunc Other 8040\nfunc Leaf 8060\n"))
	for _, packed := range []bool{false, true} {
		if packed {
			put("compact-hot-pcs.txt", []byte("008060\n"))
		}
		for _, flags := range []string{"interrupt-dispatch", "interrupt-phases", "interrupt-calls", "interrupt-routes"} {
			opt := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
				CompactCode: true, ExperimentalSemanticIR: flags, ExperimentalDirectRoutes: true, ExperimentalPackedFlow: true, AllowStubs: true, Jobs: 2}
			if _, err := Run(opt); err != nil {
				t.Fatal(err)
			}
			header, err := os.ReadFile(filepath.Join(opt.OutputDir, "compact_v2.h"))
			if err != nil {
				t.Fatal(err)
			}
			for def, flag := range map[string]string{"VECTOR": "interrupt-dispatch", "PHASE": "interrupt-phases", "JSR": "interrupt-calls"} {
				before := "SNESRECOMP_SEMANTIC_IRQ_" + def + " "
				want := flags == flag || flags == "interrupt-routes"
				if bytes.Contains(header, []byte(before)) != want || (want && !bytes.Contains(header, []byte(before+"1\n"))) {
					t.Errorf("packed=%t %q expected %s=%t\n%.420s", packed, flags, def, want, header)
				}
			}
		}
	}
}

// Selection follows the resolved graph beyond the one-child call frontier.
// The unrelated copy has the same instruction shapes but is not a handler.
func TestInterruptRegisterComposition(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	image := make([]byte, 0x8000)
	copy(image[0x7fea:], []byte{0, 0x80})
	copy(image, []byte{0x20, 0x20, 0x80, 0x40})
	copy(image[0x20:], []byte{0x20, 0x40, 0x80, 0x60})
	setup := []byte{0xe2, 0x30, 0x9c, 0x12, 0x43, 0x9c, 0x13, 0x43, 0x9c, 0x14, 0x43, 0xa9, 2, 0x8d, 0x0b, 0x42,
		0x9c, 0x0d, 0x21, 0x9c, 0x0d, 0x21, 0xea}
	copy(image[0x80:], append(bytes.Clone(setup), 0x60))
	for j := byte(0); j < 4; j++ {
		setup = append(setup, 0xa5, 0x10+j, 0x8d, 0x0d+j/2, 0x21)
	}
	copy(image[0x40:], append(setup, 0x60))
	put("fixture.sfc", image)
	put("compact-code.json", []byte(`"shipping"`))
	put("bank00.cfg", []byte("bank = 00\nauto_vectors\nfunc Child 8020\nfunc Helper 8040\nfunc Unrelated 8080\n"))
	for _, packed := range []bool{false, true} {
		if packed {
			put("compact-hot-pcs.txt", []byte("008000\n"))
		}
		generate := func(flags string, jobs int) string {
			t.Helper()
			opt := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
				CompactCode: true, ExperimentalSemanticIR: flags, ExperimentalDirectRoutes: true,
				ExperimentalPackedFlow: true, ExperimentalComposedIR: true, AllowStubs: true, Jobs: jobs}
			if _, err := Run(opt); err != nil {
				t.Fatal(err)
			}
			read := func(name string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(opt.OutputDir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			h, c, b := read("compact_v2.h"), read("compact_v2.c"), read("bank00_v2.c")
			for _, kind := range []string{"dma", "registers"} {
				want := strings.Contains(flags, "interrupt-"+kind)
				key := "SNESRECOMP_SEMANTIC_IRQ_" + strings.ToUpper(kind) + " "
				prefix := "sr_compact_irq_" + kind + "_"
				count := "1\n"
				if kind == "registers" && !strings.Contains(flags, "ppu-writes") {
					// The dedicated PPU pass owns the last four writes when enabled.
					count = "2\n"
				}
				if strings.Contains(h, key) != want || want && !strings.Contains(h, key+count) ||
					strings.Contains(b, prefix) != want || strings.Contains(h, "int "+prefix) != want || strings.Contains(c, "int "+prefix) != want {
					t.Fatalf("packed=%t flags=%q missing or unexpected %s program, declaration or definition\n%.680s", packed, flags, kind, h)
				}
			}
			if strings.Contains(flags, "interrupt-calls") && (!strings.Contains(h, "SEMANTIC_IRQ_JSR 2\n") || !strings.Contains(h, "SEMANTIC_PPU_WRITES 1\n")) {
				t.Fatalf("other passes masked\n%.620s", h)
			}
			return h + c + b
		}
		for _, f := range []string{"", "interrupt-dma", "interrupt-registers"} {
			generate(f, 1)
		}
		if generate("interrupt-dma,interrupt-registers,interrupt-calls,ppu-writes,interrupt-frames", 1) != generate("ppu-writes,interrupt-frames,interrupt-calls,interrupt-registers,interrupt-dma", 3) {
			t.Fatal("worker count or flag order changed output")
		}
	}
}

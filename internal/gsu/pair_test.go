package gsu

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pairCheck compiles the image twice, once plainly and once with enable
// applied after Compile, and runs testdata/pair.c on both: every root,
// several random device states and every grant size up to a bound must
// leave identical device state and RAM after every grant. setup is the C
// body of pair_setup(SrGsu *g, uint8_t *ram, unsigned seed).
func pairCheck(t *testing.T, image []byte, roots []uint32, enable func(*Program), setup string) (candidate []byte) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	emit := func(apply bool) []byte {
		p, err := Compile(image, roots, 4096)
		if err != nil {
			t.Fatal(err)
		}
		if apply {
			enable(p)
		}
		var out bytes.Buffer
		if err := p.Emit(&out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	// Exercise the optional aligned-halfword target against the portable
	// byte-lane reference. The harness supplies aligned storage for both.
	candidate = append([]byte("#define SNESRECOMP_GSU_ALIGNED_RAM 1\n"), emit(true)...)
	reference := bytes.ReplaceAll(emit(false), []byte("g_sr_gsu_program ="), []byte("g_sr_gsu_reference ="))
	dir := t.TempDir()
	var header strings.Builder
	fmt.Fprintf(&header, "#define PAIR_RAM 32768\nstatic const uint8_t pair_image[] = {")
	for i, b := range image {
		if i%32 == 0 {
			header.WriteString("\n")
		}
		fmt.Fprintf(&header, "%d,", b)
	}
	header.WriteString("\n};\nstatic const uint16_t pair_roots[] = {")
	for _, pc := range roots {
		fmt.Fprintf(&header, "0x%04x,", uint16(pc))
	}
	fmt.Fprintf(&header, "};\nstatic void pair_setup(SrGsu *g, uint8_t *ram, unsigned seed) {\n(void)g; (void)ram; (void)seed;\n%s\n}\n", setup)
	files := map[string][]byte{"candidate.c": candidate, "reference.c": reference, "pair_roots.h": []byte(header.String())}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "pair")
	cmd := exec.Command(cc, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-I../../runtime/include", "-I"+dir,
		filepath.Join(dir, "candidate.c"), filepath.Join(dir, "reference.c"), "testdata/pair.c",
		"../../runtime/src/snes/gsu.c", "-o", bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil {
		t.Fatalf("execute: %v\n%s", err, out)
	}
	t.Logf("%s", bytes.TrimSpace(out))
	return candidate
}

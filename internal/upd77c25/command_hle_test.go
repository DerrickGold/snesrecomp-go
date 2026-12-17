package upd77c25

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCommandHLERequiresVerifiedFirmware(t *testing.T) {
	p := randomProgram(42)
	src, summary := TranslateWithOptions(p, p.image(), TranslateOptions{NativeCommands: true, CommandHLE: true})
	generic, _ := Translate(p, p.image())
	if summary.CommandHLE || summary.ProjectionMath || src != generic {
		t.Fatal("unknown program selected DSP-1 command math")
	}
}

func TestCommandHLEPortFrontEnd(t *testing.T) {
	var src strings.Builder
	emitCommands(&src)
	other, front, ok := strings.Cut(src.String(), "static void Run(SrDsp1Chip *s)")
	if !ok || !strings.Contains(front, "default: RunOtherCommands(s);") {
		t.Fatal("missing command dispatcher")
	}
	for _, name := range []string{"NativePhase3ac", "sr_dsp1_clip", "sr_dsp1_wide"} {
		if !strings.Contains(other, "SNESRECOMP_HOT_DSP1_PROJECTION("+name+")") {
			t.Errorf("missing projection placement hook for %s", name)
		}
	}
	_, front, ok = strings.Cut(front, "if (s->sr & SR_UPD77C25_SR_RQM) return;")
	if !ok || !strings.Contains(front, "if (s->pc == 0x3ac)") || !strings.Contains(front, "switch (s->pc)") {
		t.Fatal("partial port access must return before dispatch")
	}
	for _, pc := range []string{"0", "4", "0x3a4", "0x3a8", "0x414", "0x416"} {
		if !strings.Contains(front, "case "+pc+":") {
			t.Errorf("port transition %s reaches the general command switch", pc)
		}
	}
}

// The opt-in image supplies the same coefficients to both paths. No firmware,
// generated source or command output fixtures are part of the repository.
func TestCommandHLEAgainstFirmware(t *testing.T) {
	path := os.Getenv("SNESRECOMP_DSP1_IMAGE")
	if path == "" {
		t.Skip("set SNESRECOMP_DSP1_IMAGE to the verified DSP-1 firmware")
	}
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(image, false)
	if err != nil {
		t.Fatal(err)
	}
	opts := TranslateOptions{NativeCommands: true, CommandHLE: true}
	src, info := TranslateWithOptions(p, image, opts)
	if !info.CommandHLE || !info.ProjectionMath || info.Waits != dsp1WaitCount ||
		info.NativePhases != info.Waits || strings.Contains(src, "RunWork") ||
		strings.Contains(src, "TRANSFER(") || strings.Count(src, "static void NativePhase3ac(") != 1 {
		t.Fatalf("incomplete command HLE: %+v", info)
	}
	combined := opts
	combined.PhaseLiveness, combined.ProjectionMath, combined.ExtraPhaseLimit = true, true, MaxNativePhaseNodes
	if other, _ := TranslateWithOptions(p, image, combined); src != other {
		t.Fatal("phase passes changed whole-command output")
	}
	for _, disabled := range []TranslateOptions{{NativeCommands: true}, {CommandHLE: true}} {
		if _, s := TranslateWithOptions(p, image, disabled); s.CommandHLE {
			t.Fatalf("unexpected HLE with %+v", disabled)
		}
	}
	altered := *p
	altered.Data[0] ^= 1
	if _, s := TranslateWithOptions(&altered, image, opts); s.CommandHLE {
		t.Fatal("accepted altered data ROM")
	}
	altered = *p
	altered.Code[0x27d] ^= 1
	if _, s := TranslateWithOptions(&altered, image, opts); s.CommandHLE {
		t.Fatal("accepted altered instruction ROM")
	}

	// Compare every resume point against unoptimized translation. Separately
	// compare actual byte transactions against the interpreter in dsp1_unit.
	dir := t.TempDir()
	file := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(tool string, args ...string) {
		t.Helper()
		output, err := exec.Command(tool, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", tool, err, output)
		}
		if len(output) != 0 {
			t.Logf("%s", output)
		}
	}
	var waits strings.Builder
	for _, pc := range analyze(p).waits {
		fmt.Fprintf(&waits, "0x%03x,\n", pc)
	}
	file("waits.inc", waits.String())
	generic, _ := Translate(p, image)
	ref := filepath.Join(dir, "reference.o")
	hle := filepath.Join(dir, "hle.o")
	ports := filepath.Join(dir, "ports.o")
	states := filepath.Join(dir, "states")
	check := filepath.Join(dir, "check")
	const inc = "-I../../runtime/include"
	run("cc", "-std=c11", "-O2", inc, "-Dg_sr_dsp1_program=reference", "-c", file("reference.c", generic), "-o", ref)
	run("cc", "-std=c11", "-O2", inc, "-c", file("hle.c", src), "-o", hle)
	run("cc", "-std=c11", "-O2", inc, "-I"+dir, "testdata/command_states.c", ref, hle, "-o", states)
	run(states)
	run("cc", "-std=c11", "-O2", inc, "-I../../runtime/src", "-c", "testdata/command_ports.c", "-o", ports)
	// Only link the chip unit and ports. The cartridge and save-state APIs
	// refer to the rest of the SNES runtime and are unused by this test.
	strip := "-Wl,--gc-sections"
	if runtime.GOOS == "darwin" {
		strip = "-Wl,-dead_strip"
	}
	run("c++", "-std=c++20", "-O2", "-ffunction-sections", "-fdata-sections", strip, inc,
		"-I../../runtime/src", "-I../../runtime/src/snes", "-I../../runtime/src/snes/accuracy/include",
		"-I../../runtime/src/core", "../../runtime/src/snes/dsp1_unit.cpp", ports, hle, "-o", check)
	run(check, path)
}

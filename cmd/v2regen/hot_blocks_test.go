package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHotBlocksCounter(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "hot.c"), filepath.Join(dir, "hot")
	// Same low offset in multiple banks, low and high halves of one bank,
	// clock metadata, a skipped window, and an incomplete last window.
	program := `#include <assert.h>
#include "snesrecomp/host/hot_blocks.h"

int main(void) {
    assert(!sr_hot_blocks_create(0));
    SrHotBlocks *h = sr_hot_blocks_create(4);
    assert(h && !sr_hot_blocks_write(h, stdout));
    for (unsigned n = 0; n < 3; ++n)
        sr_hot_blocks_count(h, 0, 0xab800001u);
    sr_hot_blocks_count(h, 1, 0x000001u);
    sr_hot_blocks_count(h, 3, 0x808001u);
    sr_hot_blocks_count(h, 3, 0x800001u);
    sr_hot_blocks_count(h, 4, 0x800001u);
    sr_hot_blocks_count(h, 5, 0xfeffffffu);
    SrRunnerEvent event = {.type = SR_EVENT_FRAME_BOUNDARY};
    sr_hot_blocks_observe(h, NULL, &event);
    event.type = SR_EVENT_EXECUTION_BLOCK;
    event.frame_counter = 17;
    event.pc24 = 0xffffff;
    for (unsigned n = 0; n < 5; ++n) sr_hot_blocks_observe(h, NULL, &event);
    sr_hot_blocks_count(h, 18, 0x808001u);
    assert(sr_hot_blocks_write(h, stdout));
    sr_hot_blocks_count(h, 2, 0u);
    assert(!sr_hot_blocks_write(h, stdout));
    sr_hot_blocks_destroy(h);
}
`
	if err := os.WriteFile(src, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), cc, "-std=c11", "-Wall", "-Wextra", "-Werror", "-I../../runtime/include", src, "-o", bin).CombinedOutput(); err != nil {
		t.Fatalf("host collector: %v\n%s", err, output)
	}
	capture, err := exec.CommandContext(t.Context(), bin).CombinedOutput()
	if err != nil {
		t.Fatalf("run host collector: %v\n%s", err, capture)
	}
	if got, want := string(capture), "000001 1/4 1\n800001 4/4 5\n808001 1/4 2\nffffff 5/4 6\n"; got != want {
		t.Fatalf("counter emitted %q, want %q", got, want)
	}
	path := filepath.Join(dir, "run.hot")
	if err := os.WriteFile(path, capture, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writeHotBlocks([]string{path}, &out); err != nil || out.String() != "800001\nffffff\n" {
		t.Fatalf("native selection %q: %v", out.String(), err)
	}
}

func TestHotBlocksMerge(t *testing.T) {
	if err := run([]string{"hot-blocks", "--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help: %v", err)
	}
	dir := t.TempDir()
	profile := func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a := profile("first.hot", "# capture\nABCDE0 3/4 10\n000000 3/4 8\n000001 2/2 2\nff00ef 2/2 2\n")
	b := profile("second.hot", "abcDe0 1.5000 12 # old format\n000000 0.7500 3\nFFFFF0 2.0000 2\n")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{a, b}, "000001\nabcde0\nff00ef\nfffff0\n"},
		{[]string{b, a, b}, "000001\nabcde0\nff00ef\nfffff0\n"},
		{[]string{"--rate", "0.75", "--exclude", "000001", "--exclude", "abcde0-ff00ef", a, b}, "000000\nfffff0\n"},
	} {
		var out bytes.Buffer
		if err := writeHotBlocks(tc.args, &out); err != nil || out.String() != tc.want {
			t.Errorf("selection %s: %q, want %q, err %v", tc.args, out.String(), tc.want, err)
		}
	}
	reject := func(args ...string) {
		t.Helper()
		var out bytes.Buffer
		if err := writeHotBlocks(args, &out); err == nil || out.Len() != 0 {
			t.Fatalf("%v: output %q and error %v", args, out.String(), err)
		}
	}
	reject()
	reject("--rate", "3", a, b)
	reject("--rate", "NaN", a)
	reject("--rate", "-1", a)
	reject("--exclude", "ffff00-000000", a)
	reject("--exclude", "000000-ffffff", a)
	reject(a, filepath.Join(dir, "missing"))
	for _, input := range []string{"# empty", "222222", "222222 5/3 4", "012345 2/0 6", "012345 NaN 2", "1234567 1 3", "aaaaaa 1.0 0", "aaaaaa 1.0 3 extra", strings.Repeat("f", 70000)} {
		reject(a, profile("invalid.hot", input))
	}
}

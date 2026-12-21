package workbench

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func fixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func imageFixture(hi bool) rom.Image {
	d := make(rom.Image, 65536)
	off, reset, mode := 0x7fc0, 0, byte(0x20)
	if hi {
		off, reset, mode = 0xffc0, 0x8000, 0x21
	}
	d[off+0x15] = mode
	binary.LittleEndian.PutUint16(d[off+0x1c:], 65535)
	binary.LittleEndian.PutUint16(d[off+0x3c:], 0x8000)
	d[reset] = 0x60
	return d
}

func TestDirectoryDiscovery(t *testing.T) {
	root := t.TempDir()
	if p, err := discover(root, "tool"); err != nil || len(p) != 0 {
		t.Fatal(p, err)
	}
	for _, name := range []string{"first.sfc", "second.SMC", "recomp/bank00.cfg", "one/Only.sfc", "one/recomp/bankC0.cfg", "one/deep/nested.sfc", "notes.txt", ".archived/skip.sfc", "two/NoCFG.sfc", "two/recomp/readme.md"} {
		fixture(t, filepath.Join(root, name), nil)
	}
	p, err := discover(root, "tool")
	if err != nil || len(p) != 4 {
		t.Fatal(p, err)
	}
	for _, g := range p {
		if !g.local || g.Compiler != "tool" || (g.Config != "") != (g.Name == "one/Only.sfc") {
			t.Fatal(g)
		}
	}
}
func TestStarterBanks(t *testing.T) {
	for _, hi := range []bool{false, true} {
		dir := t.TempDir()
		img := imageFixture(hi)
		path := filepath.Join(dir, "image.smc")
		fixture(t, path, append(make([]byte, 512), img...))
		got, err := inspect(path)
		if err != nil || !bytes.Equal(got, img) || (got.Mapper() == rom.HiROM) != hi {
			t.Fatal(err)
		}
		cfg := filepath.Join(dir, "recomp")
		if err = seed(cfg, got); err != nil {
			t.Fatal(err)
		}
		for _, bank := range []string{"00", "01", "80", "81", "c0", "7e", "7f"} {
			b, err := os.ReadFile(filepath.Join(cfg, "bank"+bank+".cfg"))
			want := bank != "7e" && bank != "7f" && (bank != "c0" || hi)
			if want != (err == nil) || strings.Contains(string(b), "auto_vectors") != (bank == "00") {
				t.Fatalf("bank %s: %q %v", bank, b, err)
			}
		}
	}
}

func TestBrowserImport(t *testing.T) {
	s := server{uploads: t.TempDir(), exe: "local-tool"}
	h := s.handler("local")
	post := func(name string, data []byte, want int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/open?name="+name, bytes.NewReader(data))
		r.Host = "local"
		r.Header.Set("X-Workbench", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d: %s", name, w.Code, w.Body.String())
		}
		var label string
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &label); err != nil {
				t.Fatal(err)
			}
		}
		return label
	}
	post("bad.sfc", nil, 422)
	post("bad.sfc", make([]byte, 32768), 422)
	post("../file.sfc", imageFixture(false), 400)
	post("file.txt", imageFixture(false), 400)
	post("huge.sfc", make([]byte, maxImage+1), 413)
	if post("new.sfc", imageFixture(false), 200) != "new.sfc" || post("new.sfc", imageFixture(true), 200) != "new.sfc (2)" || post("copy.sfc", imageFixture(false), 200) != "new.sfc" {
		t.Fatal("wrong name or duplicate import")
	}
	if len(s.projects) != 2 {
		t.Fatal(s.projects)
	}
	for _, p := range s.projects {
		if filepath.Dir(p.ROM) != s.uploads || !p.local || p.Config != "" {
			t.Fatal(p)
		}
	}
}

func TestStarterArchive(t *testing.T) {
	r := result{dir: t.TempDir(), Starter: true, ID: 1, Args: []string{"-O2"}}
	for _, f := range []string{"input.sfc", "build.log", "gen/test.c", "funcs.h", "program.json", "blocks.jsonl", "recomp/bank00.cfg"} {
		fixture(t, filepath.Join(r.dir, f), []byte(f))
	}
	s := server{last: &r}
	req := httptest.NewRequest("GET", "/api/project/1", nil)
	req.Header.Set("X-Workbench", "1")
	w := httptest.NewRecorder()
	s.handler(req.Host).ServeHTTP(w, req)
	b := w.Body.Bytes()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"README.md", "src/gen/test.c", "recomp/funcs.h", "recomp/bank00.cfg", "program.json", "blocks.jsonl"} {
		if _, err = z.Open(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"input.sfc", "build.log"} {
		if _, err = z.Open(f); err == nil {
			t.Fatal(f)
		}
	}
	r.Starter = false
	w = httptest.NewRecorder()
	s.handler(req.Host).ServeHTTP(w, req)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestSeedBeforeGeneration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.sfc")
	fixture(t, path, imageFixture(false))
	s := server{projects: []Project{{Name: "raw", ROM: path, local: true}, {Name: "authored", Config: dir, ROM: path, local: true}}}
	for _, name := range []string{"raw", "authored", "missing"} {
		r := httptest.NewRequest("GET", "/api/seed?game="+name, nil)
		r.Header.Set("X-Workbench", "1")
		w := httptest.NewRecorder()
		s.handler(r.Host).ServeHTTP(w, r)
		if name != "raw" {
			if w.Code != 404 {
				t.Fatalf("unexpected status %d", w.Code)
			}
			continue
		}
		b := w.Body.Bytes()
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = z.Open("recomp/bank00.cfg"); err != nil {
			t.Fatal(err)
		}
		for _, f := range z.File {
			if f.Name != ".gitignore" && f.Name != "README.md" && !strings.HasSuffix(f.Name, ".cfg") {
				t.Fatal(f.Name)
			}
		}
	}
}

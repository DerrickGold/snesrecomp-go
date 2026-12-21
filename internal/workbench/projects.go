package workbench

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

const maxImage = (8 << 20) + 512

func romName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".sfc" || ext == ".smc"
}

// Look only in the requested folder and direct project children. A folder
// containing multiple images must not apply one game's CFG to unrelated ROMs.
func discover(root, exe string) ([]Project, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	dirs := []string{root}
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	var out []Project
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			if os.IsPermission(err) {
				continue
			}
			return nil, err
		}
		var images []string
		for _, f := range files {
			if f.Type().IsRegular() && romName(f.Name()) {
				images = append(images, f.Name())
			}
		}
		for _, file := range images {
			path := filepath.Join(dir, file)
			name, _ := filepath.Rel(root, path)
			p := Project{Name: filepath.ToSlash(name), ROM: path, Compiler: exe, local: true}
			if len(images) == 1 || strings.EqualFold(file, "game.sfc") {
				cfg := filepath.Join(dir, "recomp")
				if banks, err := os.ReadDir(cfg); err == nil {
					for _, f := range banks {
						if ok, _ := filepath.Match("bank[0-9a-f][0-9a-f].cfg", strings.ToLower(f.Name())); ok && f.Type().IsRegular() {
							p.Config = cfg
							break
						}
					}
				}
			}
			out = append(out, p)
		}
	}
	return out, nil
}

func inspect(path string) (rom.Image, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxImage {
		return nil, fmt.Errorf("expected a cartridge image up to 8 MiB plus an optional copier header")
	}
	image, err := rom.Load(path)
	if err != nil {
		return nil, err
	}
	if len(image) < 0x8000 || len(image) > 8<<20 || len(image)%1024 != 0 {
		return nil, fmt.Errorf("expected a 32 KiB to 8 MiB SNES image, with an optional 512-byte copier header")
	}
	if err = image.ValidateMapping(); err != nil {
		return nil, err
	}
	h := image.Header()
	reset := binary.LittleEndian.Uint16(image[h.Offset+0x3c:])
	if reset == 0xffff || !image.IsROM(0, reset) {
		return nil, fmt.Errorf("reset vector $00:%04X does not point to mapped cartridge code", reset)
	}
	return image, nil
}

// Register ROM windows for cross-bank discovery, without planting roots at
// guessed addresses. Keep each logical bank, including mirrors, distinct.
func seed(dir string, image rom.Image) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for i := 0; i <= 255; i++ {
		if i == 0x7e || i == 0x7f || (!image.IsROM(byte(i), 0x8000) && !image.IsROM(byte(i), 0)) {
			continue
		}
		text := fmt.Sprintf("bank = %02X\n", i)
		if i == 0 {
			text += "auto_vectors\n"
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("bank%02x.cfg", i)), []byte(text), 0600); err != nil {
			return err
		}
	}
	return nil
}

// A browser file is a bounded stream, never a path to open on the host.
func (s *server) openROM(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if !romName(name) || len(name) > 255 || strings.ContainsAny(name, "/\\\r\n\x00") {
		http.Error(w, "Choose a .sfc or .smc file", 400)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImage))
	if err != nil {
		http.Error(w, "Could not read image. Maximum size is 8 MiB plus a copier header.", 413)
		return
	}
	path := filepath.Join(s.uploads, fmt.Sprintf("%x.sfc", sha256.Sum256(body)))
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.projects, func(p Project) bool { return p.ROM == path }); i >= 0 {
		json.NewEncoder(w).Encode(s.projects[i].Name)
		return
	}
	if err = os.WriteFile(path, body, 0600); err != nil {
		http.Error(w, "Could not stage ROM", 500)
		return
	}
	if _, err = inspect(path); err != nil {
		os.Remove(path)
		http.Error(w, err.Error(), 422)
		return
	}
	label := name
	for i := 2; slices.ContainsFunc(s.projects, func(p Project) bool { return p.Name == label }); i++ {
		label = fmt.Sprintf("%s (%d)", name, i)
	}
	s.projects = append(s.projects, Project{Name: label, ROM: path, Compiler: s.exe, local: true})
	json.NewEncoder(w).Encode(label)
}

// Allow work on an incomplete decode even when regeneration fails.
func (s *server) downloadSeed(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.URL.Query().Get("game"))
	if !ok || !p.local || p.Config != "" {
		http.Error(w, "Select an unconfigured ROM", 404)
		return
	}
	image, err := inspect(p.ROM)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	dir, err := os.MkdirTemp("", "snes-seed-")
	if err != nil {
		http.Error(w, "Unable to create starter", 500)
		return
	}
	defer os.RemoveAll(dir)
	if err = seed(filepath.Join(dir, "recomp"), image); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	res := result{dir: dir, Args: []string{"-O2"}}
	res.sendArchive(w, false)
}

// Only package outputs of a fresh, tool-generated starter. Never include
// uploaded cartridge bytes, authored files or catalog-supplied arguments.
func (s *server) download(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("generation"))
	s.mu.RLock()
	defer s.mu.RUnlock()
	res := s.last
	if err != nil || res == nil || res.ID != id || !res.Starter {
		http.Error(w, "Generate a fresh ROM project before exporting", 404)
		return
	}
	res.sendArchive(w, true)
}

func (res *result) sendArchive(w http.ResponseWriter, generated bool) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="snes-project.zip"`)
	z := zip.NewWriter(w)
	if err := res.archive(z, generated); err != nil {
		return
	}
	z.Close()
}

func (r *result) archive(z *zip.Writer, generated bool) error {
	readme, err := z.Create("README.md")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(readme, `# SNES source project

Place your own original image here as game.sfc. The ROM is omitted.
Use a matching snesrecomp-go compiler and C runtime. Run from this folder.

    v2regen regen --rom game.sfc --cfg-dir recomp --out-dir src/gen --funcs-out recomp/funcs.h --allow-stubs %s --program-report program.json --ir-report blocks.jsonl

Bank 00 starts from reset and native interrupt vectors. Other bank files
enable cross-bank discovery. Edit recomp/*.cfg and regenerate to refine
entry points, data and indirect dispatches. Run v2regen serve here to
reopen the project.

This is a starting point for a partial translation. Review unresolved
transfers and generated traps before integrating a frontend, hardware
emulation, input or audio. Keep generated code and reports private
unless you have distribution rights.
`, strings.Join(r.Args, " "))
	if err != nil {
		return err
	}
	ignore, err := z.Create(".gitignore")
	if err != nil {
		return err
	}
	if _, err = io.WriteString(ignore, "*.sfc\n*.smc\n/blocks.jsonl\n/program.json\n/src/gen/\n/recomp/funcs.h\n"); err != nil {
		return err
	}
	if err := r.addDir(z, "recomp", "recomp/"); err != nil || !generated {
		return err
	}
	if err := r.addDir(z, "gen", "src/gen/"); err != nil {
		return err
	}
	funcs, err := z.Create("recomp/funcs.h")
	if err != nil {
		return err
	}
	if err = copyFile(funcs, filepath.Join(r.dir, "funcs.h")); err != nil {
		return err
	}
	for _, name := range []string{"program.json", "blocks.jsonl"} {
		file, err := z.Create(name)
		if err != nil {
			return err
		}
		if err = copyFile(file, filepath.Join(r.dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (r *result) addDir(z *zip.Writer, src, dst string) error {
	entries, err := os.ReadDir(filepath.Join(r.dir, src))
	if err != nil {
		return err
	}
	for _, f := range entries {
		if !f.Type().IsRegular() {
			continue
		}
		file, err := z.Create(dst + f.Name())
		if err != nil {
			return err
		}
		if err = copyFile(file, filepath.Join(r.dir, src, f.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(dst io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(dst, f)
	return err
}

// Package workbench runs the local, single-user compiler inspector.
package workbench

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

//go:embed index.html
var page []byte

// The catalog is trusted local configuration. No command, path or extra
// argument is accepted from the browser. ROM uploads are treated as data.
type Project struct {
	local                       bool
	Name, ROM, Config, Compiler string
	Args                        []string
}
type request struct {
	Output string
	Game   string
	Level  string
	Flags  map[string]bool
}
type block struct {
	Name         string
	Owner, Block struct {
		PC   uint32
		M, X uint8
	}
	PCs     []uint32
	Changed bool
	offset  int64
	length  int
}
type result struct {
	Starter  bool
	ID       int
	Game     string
	Args     []string
	Blocks   []block
	ROM      json.RawMessage
	Coverage json.RawMessage
	Jumps    json.RawMessage `json:"indexed_jumps"`
	Plan     json.RawMessage
	dir      string
}
type server struct {
	uploads, exe string
	projects     []Project
	busy         sync.Mutex
	mu           sync.RWMutex
	last         *result
}

var levels = []string{"O0", "O1", "O2", "O3", "Os", "Oz"}

func Serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	root := fs.String("root", "", "project folder to scan (default current directory)")
	catalog := fs.String("projects", "", "trusted JSON array of project definitions")
	port := fs.Int("port", 0, "loopback port (0 picks a free port)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: v2regen serve [--root folder] [--projects games.json] [--port 0]")
	}
	var s server
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	s.exe = exe
	if *catalog != "" {
		raw, err := os.ReadFile(*catalog)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &s.projects); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for i := range s.projects {
		p := &s.projects[i]
		if p.Name == "" || seen[p.Name] || p.ROM == "" || p.Config == "" {
			return fmt.Errorf("incomplete or duplicate project %q", p.Name)
		}
		seen[p.Name] = true
		if p.Compiler == "" {
			p.Compiler = exe
		}
		for _, path := range []*string{&p.Config, &p.ROM, &p.Compiler} {
			if !filepath.IsAbs(*path) {
				*path = filepath.Join(filepath.Dir(*catalog), *path)
			}
			if *path, err = filepath.Abs(*path); err != nil {
				return err
			}
			if _, err = os.Stat(*path); err != nil {
				return err
			}
		}
	}
	if *catalog == "" || *root != "" {
		found, err := discover(*root, exe)
		if err != nil {
			return err
		}
		for _, p := range found {
			if !seen[p.Name] {
				s.projects = append(s.projects, p)
			}
		}
	}
	s.uploads, err = os.MkdirTemp("", "snes-inputs-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(s.uploads)
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	httpd := &http.Server{Handler: s.handler(l.Addr().String()), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan struct{})
	go func() { <-ctx.Done(); httpd.Shutdown(context.Background()); close(done) }()
	fmt.Printf("Compiler workbench at http://%s/\n", l.Addr())
	err = httpd.Serve(l)
	stop()
	<-done
	if s.last != nil {
		os.RemoveAll(s.last.dir)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *server) handler(host string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /api/catalog", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		names := []string{}
		modes := map[string]string{}
		for _, p := range s.projects {
			names = append(names, p.Name)
			switch {
			case !p.local:
				modes[p.Name] = "catalog"
			case p.Config != "":
				modes[p.Name] = "configured"
			default:
				modes[p.Name] = "starter"
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"games": names, "modes": modes, "flags": optimization.PassNames(), "levels": levels})
	})
	mux.HandleFunc("POST /api/open", s.openROM)
	mux.HandleFunc("GET /api/project/{generation}", s.download)
	mux.HandleFunc("GET /api/seed", s.downloadSeed)
	mux.HandleFunc("POST /api/run", s.run)
	mux.HandleFunc("GET /api/block/{generation}/{id}", s.block)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		origin := r.Header.Get("Origin")
		if r.Host != host || (origin != "" && origin != "http://"+host) || (r.URL.Path != "/" && r.Header.Get("X-Workbench") != "1") {
			http.Error(w, "Use the local workbench page", 403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		mux.ServeHTTP(w, r)
	})
}

func (s *server) lookup(name string) (Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.projects {
		if p.Name == name {
			return p, true
		}
	}
	return Project{}, false
}

func (s *server) run(w http.ResponseWriter, r *http.Request) {
	var q request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid request", 400)
		return
	}
	p, ok := s.lookup(q.Game)
	if !ok || !slices.Contains(levels, q.Level) {
		http.Error(w, "Unknown project or optimization level", 400)
		return
	}
	if q.Output != "" && (!p.local || q.Output != "portable" && q.Output != "compact") {
		http.Error(w, "Unknown output mode for this project", 400)
		return
	}
	var overrides []string
	if p.local {
		if q.Output == "compact" {
			overrides = append(overrides, "--compact-code", "--profile=shipping")
		}
		p.Args = []string{"--allow-stubs", "--jobs", "4"}
	}
	overrides = append(overrides, "-"+q.Level)
	for _, name := range optimization.PassNames() {
		if on, ok := q.Flags[name]; ok {
			if on {
				overrides = append(overrides, "-f"+name)
			} else {
				overrides = append(overrides, "-fno-"+name)
			}
			delete(q.Flags, name)
		}
	}
	if len(q.Flags) != 0 {
		http.Error(w, "Unknown optimization", 400)
		return
	}
	if !s.busy.TryLock() {
		http.Error(w, "Another generation is running", 409)
		return
	}
	defer s.busy.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	res, err := generate(ctx, p, overrides)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	s.mu.Lock()
	prev := s.last
	res.ID = 1
	if prev != nil {
		res.ID = prev.ID + 1
	}
	s.last = res
	s.mu.Unlock()
	if prev != nil {
		os.RemoveAll(prev.dir)
	}
	json.NewEncoder(w).Encode(res)
}

func (s *server) block(w http.ResponseWriter, r *http.Request) {
	gen, e := strconv.Atoi(r.PathValue("generation"))
	id, f := strconv.Atoi(r.PathValue("id"))
	s.mu.RLock()
	defer s.mu.RUnlock()
	if e != nil || f != nil || s.last == nil || s.last.ID != gen || id < 0 || id >= len(s.last.Blocks) {
		http.Error(w, "Block expired or unavailable. Generate again.", 404)
		return
	}
	b := s.last.Blocks[id]
	file, err := os.Open(filepath.Join(s.last.dir, "blocks.jsonl"))
	if err != nil {
		http.Error(w, "IR unavailable", 500)
		return
	}
	defer file.Close()
	io.Copy(w, io.NewSectionReader(file, b.offset, int64(b.length)))
}

func generate(ctx context.Context, p Project, overrides []string) (*result, error) {
	dir, err := os.MkdirTemp("", "snes-workbench-")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(dir)
		}
	}()
	starter := p.local && p.Config == ""
	if starter {
		image, err := inspect(p.ROM)
		if err != nil {
			return nil, err
		}
		p.Config = filepath.Join(dir, "recomp")
		if err = seed(p.Config, image); err != nil {
			return nil, err
		}
		p.ROM = filepath.Join(dir, "input.sfc")
		if err = os.WriteFile(p.ROM, image, 0600); err != nil {
			return nil, err
		}
	}
	args := []string{"regen", "--rom", p.ROM, "--cfg-dir", p.Config}
	if !p.local {
		args = append(args, "--compact-code")
	}
	args = append(args, p.Args...)
	args = append(args, overrides...)
	args = append(args, "--out-dir", "gen", "--funcs-out", "funcs.h", "--program-report", "program.json", "--ir-report", "blocks.jsonl")
	cmd := exec.CommandContext(ctx, p.Compiler, args...)
	cmd.Dir = dir
	log, err := os.Create(filepath.Join(dir, "build.log"))
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = log, log
	err = cmd.Run()
	if err != nil {
		defer log.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if info, e := log.Stat(); e == nil {
			log.Seek(max(0, info.Size()-3000), io.SeekStart)
		}
		tail, _ := io.ReadAll(log)
		return nil, fmt.Errorf("generation failed (%v)\n%s", err, strings.TrimSpace(string(tail)))
	}
	log.Close()
	res := &result{Starter: starter, dir: dir, Game: p.Name, Args: overrides, Blocks: []block{}}
	data, err := os.ReadFile(filepath.Join(dir, "program.json"))
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, res); err != nil {
		return nil, err
	}
	res.Plan, err = os.ReadFile(filepath.Join(dir, "gen", "optimization-manifest.json"))
	if err != nil {
		return nil, err
	}
	if err = res.index(); err != nil {
		return nil, err
	}
	keep = true
	return res, nil
}

func (r *result) index() error {
	file, err := os.Open(filepath.Join(r.dir, "blocks.jsonl"))
	if err != nil {
		return err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	var pos int64
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF && len(line) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		var item struct {
			block
			Before []struct{ PC uint32 }
			After  json.RawMessage
		}
		if err = json.Unmarshal(line, &item); err != nil {
			return err
		}
		b := item.block
		b.Changed = len(item.After) > 0
		b.offset, b.length = pos, len(line)
		for _, ins := range item.Before {
			b.PCs = append(b.PCs, ins.PC)
		}
		r.Blocks = append(r.Blocks, b)
		pos += int64(len(line))
	}
}

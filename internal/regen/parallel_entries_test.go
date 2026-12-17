package regen

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// Synthetic short functions make repeated bank scans visible without
// relying on a specific ROM or injecting timing thresholds into tests.
func parallelEntryFixture(t testing.TB, count int) Options {
	t.Helper()
	dir := t.TempDir()
	o := Options{ROMPath: filepath.Join(dir, "game.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), Jobs: 4, CompactCode: true,
		Optimization: optimization.Request{Level: "O2", Profile: "shipping", Manifest: filepath.Join(dir, "manifest.json")}}
	image := make([]byte, 0x8000)
	var cfg strings.Builder
	cfg.WriteString("bank = 00\n")
	for i := range count {
		pc := 0x8000 + 16*i
		fmt.Fprintf(&cfg, "func F_%04X %04X entry_mx:%d,%d\n", pc, pc, (i>>1)&1, i&1)
		copy(image[16*i:], []byte{0xa5, byte(i), 0x1a, 0x85, byte(i + 1), 0x60})
	}
	if err := os.WriteFile(o.ROMPath, image, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bank00.cfg"), []byte(cfg.String()), 0600); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestRegenerateSharedBank(t *testing.T) {
	o := parallelEntryFixture(t, 64)
	var serial Report
	for _, jobs := range []int{1, 4, 2} {
		o.Jobs = jobs
		r, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		if jobs == 1 {
			serial = r
			continue
		}
		if len(r.SemanticSourceSHA256) != 64 || len(r.GeneratedSHA256) != 64 || r.SemanticSourceSHA256 != serial.SemanticSourceSHA256 || r.GeneratedSHA256 != serial.GeneratedSHA256 {
			t.Fatalf("jobs=%d changed output hashes", jobs)
		}
	}
}

func BenchmarkRegenerateSharedBank(b *testing.B) {
	o := parallelEntryFixture(b, 1024)
	b.ReportAllocs()
	for b.Loop() {
		r, err := Run(o)
		if err != nil {
			b.Fatal(err)
		}
		if r.Functions != 1024 {
			b.Fatalf("emitted %d functions", r.Functions)
		}
	}
}

// A self-jump can re-enter its own PC in another width. A jump to an
// activated sibling must stop unless this exact owner has a resume edge.
func TestParallelEntrySnapshots(t *testing.T) {
	bank := &bankState{Config: &config.Config{Entries: []config.Entry{
		{Start: 0x8000}, {Start: 0x8000, EntryMX: config.MX{M: 1}},
		{Start: 0x8010}, {Start: 0x8020},
		{Start: 0x8030}, {Start: 0x8030, EntryMX: config.MX{M: 1}},
	}}}
	entries := bank.Config.Entries
	dormant := entryVariant(0, entries[3])
	owner := entryVariant(0, entries[4])
	edge := decoder.ResumeEdge{Source: owner, Target: dormant}
	repo := repository{
		image:             make([]byte, 0x8000),
		banks:             []*bankState{bank},
		dormantEntryRoots: map[decoder.Variant]struct{}{dormant: {}},
		provenResumeEdges: map[decoder.Variant]map[decoder.ResumeEdge]struct{}{owner: {edge: {}}},
	}
	copy(repo.image, []byte{0xe2, 0x20, 0x4c, 0, 0x80})
	copy(repo.image[0x10:], []byte{0x4c, 0x20, 0x80})
	repo.image[0x20] = 0x60
	copy(repo.image[0x30:], []byte{0x4c, 0x20, 0x80})
	for _, active := range []bool{false, true} {
		if active {
			delete(repo.dormantEntryRoots, dormant)
		}
		visited := make([]bool, len(entries))
		repo.parallelEntries(4, nil, func(task entryTask) {
			i := task.index
			visited[i] = true
			entry := entries[i]
			_, all := task.allStarts[0x8020]
			_, included := task.base.SiblingEntryPCs[0x8020]
			if !all || included != active {
				t.Errorf("incorrect discovery sets for active=%t", active)
			}
			opts := repo.entryDecodeOptions(*task.base, entryVariant(bank.ID, entry))
			decode := func(opts decoder.Options) *decoder.Graph {
				g, err := decoder.DecodeFunction(repo.image, bank.ID, entry.Start, entry.EntryMX.M, entry.EntryMX.X, opts)
				if err != nil {
					t.Errorf("entry %d: %v", i, err)
				}
				return g
			}
			shared := decode(opts)
			private := decode(repo.decodeOptions(bank, entry))
			if shared == nil || !reflect.DeepEqual(shared, private) {
				t.Errorf("entry %d active=%t differs from a private decode", i, active)
				return
			}
			if i == 0 && len(shared.KeysAtPC(0x8000)) != 2 {
				t.Error("self jump after SEP left the current routine")
			}
			if i == 2 || i == 4 || i == 5 {
				want := !active || i == 4
				if got := len(shared.KeysAtPC(0x8020)) != 0; got != want {
					t.Errorf("entry %d active=%t resumed=%t", i, active, got)
				}
			}
		})
		for i, seen := range visited {
			if seen != (i != 3 || active) {
				t.Fatalf("entry %d active=%t visited=%t", i, active, seen)
			}
		}
	}
}

package launch

import (
	"os"
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestDiscover(t *testing.T) {
	image := make([]byte, 0x10000)
	// Two X calls to a wrapper copied from a mirrored ROM bank.
	copy(image, []byte{
		0xa2, 0x0c, 0, 0xbf, 0x00, 0x83, 0x81, 0x9f, 0x00, 0x54, 0x7f, 0xca, 0x10, 0xf5,
	})
	copy(image[0x8300:], []byte{0xea, 0x8f, 0x34, 0x30, 0x80, 0x8b, 0xa9, 0, 0x48, 0xab, 0x8e, 0x1e, 0x30})
	for _, site := range []int{0x20, 0x70} {
		copy(image[site:], []byte{0xa9, 0x83, 0xa2, 0xcd, 0xab, 0x22, 1, 0x54, 0x7f})
	}
	// Y argument, bank loaded second, directly addressed ROM wrapper.
	copy(image[0x40:], []byte{0xa0, 0xaf, 0x80, 0xa9, 0x41, 0x22, 0x20, 0x83, 0x81})
	copy(image[0x8320:], []byte{0x8d, 0x34, 0x30, 0xad, 0x23, 0x12, 0x09, 0x18, 0x8d, 0x3a, 0x30, 0x8c, 0x1e, 0x30})
	// Inline launch. A later CPU operation is allowed to overlap this job.
	copy(image[0x80:], []byte{0xa9, 1, 0xa2, 2, 3, 0x8d, 0x34, 0x30, 0x8e, 0x1e, 0x30, 0x20, 0xaa, 0x80})
	got := Discover(image)
	if len(got) != 4 {
		t.Fatalf("got %+v", got)
	}
	for i, w := range []struct {
		site, store    int
		entry, wrapper uint32
		copied         bool
	}{
		{0x20, 0x830a, 0x03abcd, 0x7f5401, true},
		{0x40, 0x832b, 0x4180af, 0x818320, false},
		{0x70, 0x830a, 0x03abcd, 0x7f5401, true},
		{0x80, 0x88, 0x010302, 0, false},
	} {
		v := got[i]
		if v.Offset != w.site || v.Entry != w.entry || v.Wrapper != w.wrapper || v.LaunchOffset != w.store ||
			(v.CopyOffset != nil) != w.copied || w.copied && *v.CopyOffset != 0 || v.Reason == "" {
			t.Errorf("site %d: got %+v", i, v)
		}
	}
	if !reflect.DeepEqual(got, Discover(image)) {
		t.Fatal("unstable output")
	}
	for _, edit := range []struct {
		pos   int
		value byte
	}{
		{1, 11},        // last store byte missing
		{2, 128},       // negative index
		{13, 0xf4},     // wrong branch target
		{10, 0x70},     // destination outside WRAM
		{0x8304, 0x40}, // PBR register store uses a non-system bank
		{0x8305, 0xe8}, // INX before launch
		{0x8307, 0x40}, // DB selects a non-system bank
	} {
		bad := append([]byte(nil), image...)
		bad[edit.pos] = edit.value
		if n := len(Discover(bad)); n != 2 {
			t.Errorf("mutation at %x retained %d candidates", edit.pos, n)
		}
	}
	copy(image[0xa0:], image[:14])
	if n := len(Discover(image)); n != 2 {
		t.Errorf("ambiguous relocation retained %d candidates", n)
	}
}

func TestCopiedWrapperThroughWRAMMirror(t *testing.T) {
	image := make([]byte, 0x1000)
	copy(image, []byte{0xa2, 5, 0, 0xbf, 0, 0x81, 0, 0x9f, 0, 4, 0, 0xca, 0x10, 0xf5})
	copy(image[0x100:], []byte{0x8d, 0x34, 0x30, 0x8e, 0x1e, 0x30})
	copy(image[0x40:], []byte{0xa9, 2, 0xa2, 0x12, 0x34, 0x5c, 0, 4, 0x7e})
	if v := Discover(image); len(v) != 1 || v[0].LaunchOffset != 0x103 {
		t.Fatalf("missed mirror or tail jump: %+v", v)
	}
	copy(image[0x80:], image[:14])
	image[0x84] = 0x40
	image[0x88] = 4 // second copy intersects only the STX
	image[0x8a] = 0x7e
	if len(Discover(image)) != 0 {
		t.Fatal("overlapping mirror copy ignored")
	}
}

func TestRejectUncertainFlows(t *testing.T) {
	ok := []byte{0xa9, 1, 0xa2, 0x22, 0x99, 0x8d, 0x34, 0x30, 0xea, 0xea, 0x8e, 0x1e, 0x30}
	for i := range ok {
		if len(Discover(ok[:i])) != 0 {
			t.Fatal("truncated sequence accepted")
		}
	}
	for _, step := range [][]byte{{0xe2, 0x10}, {0xe8}, {0x20}, {0x80}, {0x8d, 0x34, 0x30}, {0x22, 0, 0x80, 0}} {
		code := append([]byte(nil), ok[:8]...)
		code = append(code, step...)
		code = append(code, ok[10:]...)
		if len(Discover(code)) != 0 {
			t.Errorf("unproven setup %x accepted", step)
		}
	}
	cross := make([]byte, 0x8200)
	copy(cross[0x7ff8:], ok)
	if len(Discover(cross)) != 0 {
		t.Fatal("cross-bank match")
	}
	for _, mut := range []struct {
		pos   int
		value byte
	}{{1, 0x70}, {6, 0x35}, {10, 0x8c}, {11, 0x1f}} {
		bad := append([]byte(nil), ok...)
		bad[mut.pos] = mut.value
		if len(Discover(bad)) != 0 {
			t.Errorf("unexpected match after mutation at %d", mut.pos)
		}
	}
}

// Optional local corpus census. No image or launch coordinates are fixtures.
func TestLocalImage(t *testing.T) {
	path := os.Getenv("SNESRECOMP_GSU_IMAGE")
	if path == "" {
		t.Skip("set SNESRECOMP_GSU_IMAGE for a launch inventory")
	}
	image, err := rom.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	list := Discover(image)
	unique := map[uint32]bool{}
	copied := 0
	for _, v := range list {
		if !unique[v.Entry] {
			t.Logf("candidate %06x at +%x via %06x store +%x", v.Entry, v.Offset, v.Wrapper, v.LaunchOffset)
		}
		unique[v.Entry] = true
		if v.CopyOffset != nil {
			copied++
		}
	}
	t.Logf("%d sites including %d through copied wrappers, %d unique candidates", len(list), copied, len(unique))
}

package emitter

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

func TestSelectionIntersection(t *testing.T) {
	var plan selectionPlan
	for i := range plan.nodes {
		plan.nodes[i] = decoder.DecodeKey{PC: 0x208000 + uint32(i)}
		plan.fallback[i] = "original\n"
	}
	for i := range plan.exits {
		plan.exits[i] = decoder.DecodeKey{PC: 0x208010 + uint32(i)}
	}
	var groups [4]intersectionNode
	inside := map[*intersectionNode]bool{}
	for i := 0; i < 2; i++ {
		o := &intersectionOwner{blocks: map[string]*intersectionBlock{}, selections: map[decoder.DecodeKey]selectionPlan{plan.nodes[0]: plan}}
		for j, k := range plan.nodes {
			b := &intersectionBlock{key: k, group: &groups[j], body: plan.fallback[j], owner: o}
			o.blocks[label(k)] = b
			groups[j].sites = append(groups[j].sites, b)
			inside[&groups[j]] = true
		}
		for _, k := range plan.exits {
			o.blocks[label(k)] = &intersectionBlock{key: k, owner: o}
		}
	}
	emit := func() string { return selectionPrefix(&groups[0], inside) }
	if n := strings.Count(emit(), "goto "); n != 5 {
		t.Fatalf("got %d exits", n)
	}
	delete(inside, &groups[2])
	if emit() != "" {
		t.Fatal("shortcut crossed helper boundary")
	}
	inside[&groups[2]] = true
	b := groups[3].sites[1]
	b.body += "hook();\n"
	if emit() != "" {
		t.Fatal("shortcut bypassed another owner's hook")
	}
	b.body = plan.fallback[3]
	delete(b.owner.selections, plan.nodes[0])
	if emit() != "" {
		t.Fatal("shortcut without proof for every owner")
	}
}

func TestSelectionNative(t *testing.T) {
	if testing.Short() {
		t.Skip("native conformance")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("needs CMake")
	}
	source, err := os.ReadFile("testdata/native_select.c")
	if err != nil {
		t.Fatal(err)
	}
	runNativeContract(t, cmake, map[string]string{
		"selection.inc": selectionSupport,
		"fixture.c":     string(source),
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(SelectFixture LANGUAGES C)
add_executable(select_fixture fixture.c)
target_include_directories(select_fixture PRIVATE "${SNESRECOMP_RUNTIME_ROOT}/include")
target_compile_definitions(select_fixture PRIVATE SNESRECOMP_FAST_BUS=2
    SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_TRACE=0 SNESRECOMP_COUNT_WATCHDOG_HEADERS=0
    SNESRECOMP_BLOCK_TRACE_MODE=2 SNESRECOMP_TRACE_RECORDER=0)
`,
	}, "select_fixture")
}

package gsu

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
)

// The callee is discovered solely through the literal R15 write. Its entry
// has the same offset as the caller in a nonadjacent physical slot.
func TestClusterExecution(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{
		0x94, 0xff, 0x00, 0x8c, 0x5f, // LINK #4, IWT R15, ADD R15 in the slot
		0x41, 0x33, 1, 0xd4, 0, // LDW R1, STW R3, marked NOP, INC R4, STOP
	})
	copy(image[0xc00:], []byte{
		0xd2, 0x53, 0x9b, 0xdb, // INC R2, ADD R3, JMP R11, INC R11 in the slot
	})
	copy(image[0xc10:], []byte{0xd5, 0xd6})
	copy(image[0x1000:], []byte{0xd7, 0xd8})
	roots := []uint32{0x8000, 0x8c10, 0x9000, 0x9400}

	for _, tc := range []struct{ cluster, forward, layout bool }{{}, {cluster: true}, {cluster: true, forward: true}, {layout: true}, {layout: true, forward: true}} {
		clustered := tc.cluster || tc.layout
		t.Run(fmt.Sprintf("cluster=%t/forward=%t/layout=%t", tc.cluster, tc.forward, tc.layout), func(t *testing.T) {
			p, err := (CompileOptions{ClusterPages: tc.cluster, RegionLayout: tc.layout}).Compile(image, roots, 64, 0x8007)
			if err != nil {
				t.Fatal(err)
			}
			var pairs [][2]uint32
			if tc.layout {
				if !p.fine || p.Report.GuardedReturns != 1 || p.Report.LayoutCutsAfter != 0 || p.group(0x8000) != p.group(0x8c00) {
					t.Fatalf("layout failed %+v", p.Report)
				}
			} else if clustered {
				pairs = append(pairs, [2]uint32{p.dispatch(0x8000), p.dispatch(0x8c00)})
			}
			if !p.usesIndex(p.bias) || !slices.Equal(p.Report.DispatchPairs, pairs) {
				t.Fatalf("unexpected dispatch layout %+v", p.Report)
			}
			if tc.forward {
				p.EnableEdgeLocals()
				// The slot produced R0 and LINK produced R11. JMP must
				// sample the latter before its own slot increments it.
				if regs := p.regions[0x8000].outRegs; regs != 1|1<<11 {
					t.Fatalf("missing cross-page arguments: %04x", regs)
				}
			}
			var source bytes.Buffer
			fmt.Fprintln(&source, "#define SNESRECOMP_GSU_PROFILE 1")
			fmt.Fprintf(&source, "const int clustered = %d;\n", len(pairs)+p.Report.GuardedReturns)
			if err := p.Emit(&source); err != nil {
				t.Fatal(err)
			}
			checkProgram(t, source.Bytes(), "testdata/cluster_execution.c")
		})
	}
}

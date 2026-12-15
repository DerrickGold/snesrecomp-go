// Package regions analyzes loops across procedure boundaries in lowered guest IR.
// Discovery is independent of host layout. Optional state plans are shared by both backends.
package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Unit is one emitted guest variant before packing and native selection.
// Local block IDs preserve decoder state, even for blocks sharing a guest PC.
type Unit struct {
	Key      ir.HandlerKey
	Entry    int
	Blocks   []Block
	Boundary string
}

type Block struct {
	State       *ir.StateFacts
	Start, Last ir.HandlerKey
	PStack      uint32
	PDepth      uint8
	// PCs retain the original guest instruction coverage even after fusion.
	PCs  []uint32
	Body [][]ir.Op `json:"-"`
	Exit ir.FlowExit
	// IndexedTail is a decoded JMP (abs,X) with a table of possible guest destinations.
	StateBarrier bool
	IndexedTail  bool
	Boundary     string
}

package promote

import "github.com/DerrickGold/snesrecomp-go/internal/ir/value"

// Keep the promotion transfer functions on the shared guest value domain.
type num = value.Bounds
type gap = value.Gap

const congruence = value.Congruence

func exactly(v uint32) num  { return value.Exactly(v) }
func below(width int) num   { return value.Below(width) }
func mask(width int) uint32 { return value.Mask(width) }

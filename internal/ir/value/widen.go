package value

// Widen joins o into a loop fact. An endpoint that still moves goes straight
// to the end of the machine range, and a gap is dropped, so that any sequence
// of calls settles after a few changes. When to widen is the owner's policy.
func (n Bounds) Widen(o Bounds, width int) Bounds {
	r := n.Join(o)
	if r.Min < n.Min {
		r.Min = 0
	}
	if r.Max > n.Max {
		r.Max = Mask(width)
	}
	r.Gap = Gap{}
	return r
}

// Interval keeps the endpoints only.
func (n Bounds) Interval() Bounds { return Bounds{Min: n.Min, Max: n.Max} }

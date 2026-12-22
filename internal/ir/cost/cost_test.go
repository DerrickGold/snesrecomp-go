package cost

import (
	"math"
	"testing"
)

func TestCosts(t *testing.T) {
	e := Estimate{Saved: 6, Setup: 3, Retry: 1, Extra: 5}
	if e.Net(1) != 0 || e.Net(2) != 2 || Shared(5, 4, 2, 11) != -1 {
		t.Fatal("one-time charge")
	}
	const n = math.MaxUint64
	if Density(n, n-1, n-1, n-2) <= 0 || Density(2, 4, 1, 2) != 0 || Density(1, 0, 2, 3) >= 0 || Density(0, 0, 1, 1) <= 0 {
		t.Fatal("density order")
	}
	var work WeightedWork
	work.Add(2, 1.5)
	work.Add(1, 3)
	if work.Density() != 2 {
		t.Fatal(work)
	}
	b := Budget(4)
	if b.Reserve(5, false) || !b.Reserve(4, false) || !b.Reserve(1, true) || b != -1 || b.Reserve(0, false) {
		t.Fatal(b)
	}
}

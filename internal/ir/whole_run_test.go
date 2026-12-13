package ir

import (
	"reflect"
	"testing"
)

func wholeSample(layout string, values ...uint32) RunCandidate {
	r := RunCandidate{References: 1}
	for _, n := range values {
		r.Records = append(r.Records, RunRecord{Layout: layout, Ops: []Op{ConstI{Value: 0, Width: 2, Out: Value{ID: 7}}},
			Args: []Binding{{Parameter: Parameter{Width: 2}, Value: n}}})
	}
	return r
}

func TestWholeRunColumns(t *testing.T) {
	a := wholeSample("a", 1, 1, 42, 1)
	b := wholeSample("a", 2, 2, 42, 3)
	c := wholeSample("a", 2, 2, 42, 4)
	input := []RunCandidate{a, b, c}
	plans := SelectWholeRuns(input, 1)
	if len(plans) != 1 || !reflect.DeepEqual(plans[0].Parameters, []int{0, 3}) || len(plans[0].Runs) != 3 {
		t.Fatal(plans)
	}
	for i, v := range []int{0, 0, -1, 1} {
		if plans[0].Bindings[i].Parameter.Slot != v {
			t.Fatal(plans)
		}
	}
	// Reconstruct every input, including the constant and the colliding
	// operands in the first occurrence.
	for _, r := range input {
		values := r.Arguments()
		for i, binding := range plans[0].Bindings {
			got := binding.Value
			if k := binding.Parameter.Slot; k >= 0 {
				got = values[plans[0].Parameters[k]].Value
			}
			if got != values[i].Value {
				t.Fatal("lost operand", i, got)
			}
		}
	}
}

func TestWholeRunLimits(t *testing.T) {
	a := wholeSample("one", 1, 2, 3, 4)
	for _, b := range []RunCandidate{wholeSample("one", 4, 5, 6, 7), wholeSample("two", 1, 2, 3, 4), wholeSample("one", 1, 2, 3)} {
		if n := len(SelectWholeRuns([]RunCandidate{a, b}, 10)); n != 0 {
			t.Fatal("invalid group", b)
		}
	}
	for i := range 6 {
		b := wholeSample("one", 1, 2, 3, 4)
		switch i {
		case 0:
			b.Records[1].Args[0].Parameter.Width = 1
		case 1:
			b.Records[1].Ops = []Op{SetFlag{Flag: C}}
		case 2:
			b.Records[1].Args[0].Value = 65536
		case 3:
			b.Records[1].Args[0].Parameter.Slot = 3
		case 4:
			b.Records[1].Ops = nil
		case 5:
			b.Records[1].Ops = []Op{Call{}}
			b.References = 2
		}
		if len(SelectWholeRuns([]RunCandidate{a, b}, 8)) != 0 {
			t.Fatal(i)
		}
	}
	if len(SelectWholeRuns([]RunCandidate{a, a}, 0)) != 0 {
		t.Fatal("zero budget")
	}
	b := wholeSample("two", 7)
	a.References = 3
	b.References = 2
	b.InLoop = true
	if p := SelectWholeRuns([]RunCandidate{a, b}, 1); len(p) != 1 || p[0].Runs[0] != 1 || len(p[0].Parameters) != 0 {
		t.Fatal(p)
	}
}

func TestWholeRunStackWidths(t *testing.T) {
	zero, one := uint8(0), uint8(1)
	for _, reg := range []Reg{A, X, Y, D, P, DB, PB} {
		for _, push := range []bool{false, true} {
			sample := func(m, x *uint8) RunCandidate {
				var op Op = PullReg{Reg: reg, StaticM: m, StaticX: x}
				if push {
					op = PushReg{Reg: reg, StaticM: m, StaticX: x}
				}
				return RunCandidate{References: 1, Records: []RunRecord{{Layout: "stack", Ops: []Op{op}}}}
			}
			first := sample(&zero, &zero)
			shape := runShape(first)
			if shape == "" {
				t.Fatal("missing stack shape")
			}
			for _, alt := range []*uint8{nil, &one} {
				// A word, a byte and a live-width operation stay distinct.
				if (shape != runShape(sample(alt, &zero))) != (reg == A) ||
					(shape != runShape(sample(&zero, alt))) != (reg == X || reg == Y) {
					t.Fatalf("wrong width dependency for register %v, push %v", reg, push)
				}
			}
			if !reflect.DeepEqual(first, sample(&zero, &zero)) {
				t.Fatal("normalization mutated the instruction")
			}
		}
	}
}

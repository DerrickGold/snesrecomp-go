package ir

import (
	"reflect"
	"testing"
)

func TestNativeSpans(t *testing.T) {
	x := X
	v := Value{ID: 4}
	step := func(ops ...Op) *SpanStep { return NativeSpanStep("shape", ops) }
	read := func(offset uint32) *SpanStep {
		return step(Read{Seg: SegRef{Kind: Direct, Index: &x, Offset: offset}, Width: 2, Out: v}, WriteReg{Reg: A, Src: v})
	}
	set := step(SetFlag{Flag: C, Value: 1})
	inc := step(IncReg{Reg: X, Delta: 1})
	acc := step(ShiftRun{Kind: LSR, Width: 2, WriteWidth: 0, Count: 3})
	store := step(ReadReg{Reg: A, Out: v}, Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 8}, Width: 2, Src: v})
	left := []*SpanStep{nil, inc, read(2), acc, store, nil, set}
	right := []*SpanStep{inc, read(12), acc, store}
	r := [][]*SpanStep{left, right}
	p := SelectNativeSpans(r, 1)
	if len(p) != 1 || len(p[0].Steps) != 4 || !reflect.DeepEqual(p[0].Sites, []SpanSite{{0, 1}, {1, 0}}) {
		t.Fatalf("missing shared inner span %+v", p)
	}
	b := p[0].Check
	if !b.CheckDB || len(b.Guards) != 1 || b.Guards[0] != (WRAMGuard{Index: X, Direct: true, Delta: 1, Limit: 0x2000 - 2 - 12}) {
		t.Fatalf("unsafe merged guard %+v", b)
	}
	if p[0].Commit != ChangedA|ChangedX|ChangedC|ChangedN|ChangedZ {
		t.Fatal(p[0].Commit)
	}
	if left[2].Instructions[0].Args[0].Value != 2 || left[2].original[0].(Read).Seg.Offset != 2 {
		t.Fatal("binding changed the fallback")
	}
	if len(SelectNativeSpans(r, 0)) != 0 || len(SelectNativeSpans(r[:1], 1)) != 0 {
		t.Fatal("budget or reuse")
	}
	for _, unsafe := range [][]Op{
		{Call{}}, {WriteReg{Reg: A, Src: v}}, {Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x1fff}, Width: 2, Out: v}},
		{Read{Seg: SegRef{Kind: Direct}, Width: 1, SitePC: 1, Out: v}}, {Read{Seg: SegRef{Kind: DPIndirect}, Width: 2, Out: v}},
		{ShiftRun{Kind: ROL, Width: 2, Count: 3}}, {RepFlags{Mask: 32}}, {Transfer{Source: A, Destination: S}},
	} {
		if step(unsafe...) != nil {
			t.Fatalf("unsafe step %v", unsafe)
		}
	}
	// A runtime index load invalidates entry checks for later indexed reads.
	load := step(Read{Seg: SegRef{Kind: Direct}, Width: 2, Out: v}, WriteReg{Reg: X, Src: v})
	for _, test := range [][]*SpanStep{{inc, set, load, read(1)}, {inc, set, set, nil, set, acc}, {inc, set, acc}, {acc, acc, acc, acc, acc}} {
		// Two overlapping matches at the same site cannot justify sharing.
		runs := [][]*SpanStep{test, test}
		if len(test) == 5 {
			runs = runs[:1]
		}
		if s := SelectNativeSpans(runs, 2); len(s) != 0 {
			t.Fatalf("invalid span %+v", s)
		}
	}
}

func TestNativeSpanLayout(t *testing.T) {
	v := Value{ID: 1}
	op := func(layout string, w int) *SpanStep {
		return NativeSpanStep(layout, []Op{ConstI{Out: v, Width: 2, Value: 1}, WriteReg{Reg: A, Src: v, Width: w}})
	}
	a := op("a", 1)
	for _, other := range []*SpanStep{op("b", 1), op("a", 2), op("a", 0)} {
		if len(SelectNativeSpans([][]*SpanStep{{a, a, a, a}, {other, a, a, a}}, 1)) != 0 {
			t.Fatal("merged different register/operand layouts")
		}
	}
}

// The short suffix has many uses. It must not break up a longer profitable
// sequence or move the access with the modified index before its increment.
func TestNativeSpanSelection(t *testing.T) {
	v := Value{ID: 3}
	r := X
	load := NativeSpanStep("index", []Op{Read{Seg: SegRef{Kind: WorkRAM, Offset: 0x10001, Index: &r}, Width: 2, Out: v}, WriteReg{Reg: A, Src: v}})
	inc := NativeSpanStep("incr", []Op{IncReg{Reg: X, Delta: -1}})
	set := NativeSpanStep("set", []Op{SetFlag{Flag: C, Value: 1}})
	suffix := []*SpanStep{set, inc, load, inc}
	long := append([]*SpanStep{inc, inc, set, load, load, inc}, suffix...)
	runs := [][]*SpanStep{long, long, suffix, suffix, suffix, suffix}
	spans := SelectNativeSpans(runs, 1)
	if len(spans) != 1 || len(spans[0].Steps) != len(long) || len(spans[0].Sites) != 2 || len(spans[0].Check.Guards) != 2 {
		t.Fatalf("missing long match %+v", spans)
	}
	if NativeSpanStep("pair", []Op{IncReg{Reg: X, Delta: 1}}, []Op{Call{}}) != nil {
		t.Fatal("pair containing an observer")
	}
}

package gsu

import (
	"fmt"
	"io"

	"github.com/DerrickGold/snesrecomp-go/internal/mathir"
)

// The shared graph keeps the exact producer tree. This backend only joins
// a contiguous, pure, single-use part of that tree. In particular no RAM
// access, ROM latch or observer can move. A subtotal with another use can
// still be the root of its own expression.
func (o nativeOp) signedInputs() (uint16, bool) {
	if o.hook || o.slot || o.control() || o.ramBarrier() || o.src >= 14 || o.dst >= 14 || o.alt != 0 {
		return 0, false
	}
	if o.op == 0xc0 {
		return 1 << o.src, true
	}
	if (o.op>>4 == 5 || o.op>>4 == 6 || o.op>>4 == 8) && o.op&15 < 14 {
		return 1<<o.src | 1<<(o.op&15), true
	}
	return 0, false
}

func (o nativeOp) signedSelector() bool {
	return !o.hook && !o.slot && !o.ramBarrier() && (o.op == 1 ||
		o.op>>4 == 1 && !o.with || o.op>>4 == 2 || o.op>>4 == 11 && !o.with)
}

// Cloned loops use locals even for live outputs, so a local destination
// alone does not prove that the write can disappear. Stop at the first
// instruction with unknown effects or a read of an omitted value.
func (r *region) killedAfterSigned(end int, omitted uint16) bool {
	for _, o := range r.ops[end+1:] {
		if omitted == 0 {
			return true
		}
		if o.signedSelector() {
			continue
		}
		uses, ok := o.signedInputs()
		if !ok || uses&omitted != 0 {
			return false
		}
		omitted &^= o.registerWrites()
	}
	return omitted == 0
}

func (report *MathReport) selectSigned(r *region, m mathValues, s mathir.SignedReduction) {
	end, sum := m.site[s.Root], m.site[s.Sum]
	busy := func(i int) bool { return r.math != nil && r.math.actions[i].kind != 0 }
	if busy(end) {
		return
	}
	root := r.ops[end]
	need, ok := root.signedInputs()
	if !ok || root.op != 0xc0 && root.src == root.op&15 {
		return
	}
	var omitted uint16
	first := end
	mul := root.op>>4 == 8
	for i := end - 1; i >= 0 && end-i <= 24; i-- {
		o := r.ops[i]
		if busy(i) {
			break
		}
		if o.signedSelector() {
			continue
		}
		inputs, pure := o.signedInputs()
		if !pure || o.live != 0 || o.deferFlags || o.beforeSlot {
			break
		}
		// Do not expand a subtree twice (for example x = x * x).
		// Doubling has a dedicated single-use lowering.
		if o.op != 0xc0 && o.op>>4 != 5 && o.src == o.op&15 {
			break
		}
		def := o.registerWrites()
		if def&need == 0 || o.localWrite&def == 0 {
			break
		}
		// Keep shared producers rather than duplicating a product at
		// two use sites. A self-add is a single wrapping scale.
		need &^= def
		if need&inputs != 0 {
			break
		}
		need |= inputs
		omitted |= def
		mul = mul || o.op>>4 == 8
		if mul && i <= sum && r.killedAfterSigned(end, omitted&^root.registerWrites()) {
			first = i
		}
	}
	if first == end {
		return
	}
	for j := first; j < end; j++ {
		if !r.ops[j].signedSelector() {
			r.markAction(j, mathAction{kind: omitSum})
		}
	}
	r.markAction(end, mathAction{kind: signedFold, term: first, group: end})
	report.Signed = append(report.Signed, root.pc)
	// A later addition may consume the scaled product itself.
	// Keep the nested scale visible in both reports and work events.
	for h := first + 1; h <= end; h++ {
		if doubledByte(r.ops[h-1], r.ops[h]) {
			report.Extract = append(report.Extract, r.ops[h].pc)
		}
	}
}

func doubledByte(a, b nativeOp) bool {
	return a.op>>4 == 5 && a.alt == 0 && a.src == a.op&15 && a.dst == b.src && b.op == 0xc0
}

// Lower the covered producers as one C expression. Build with the final
// edge-local map. Reuse the normal root lowering, including delayed carry,
// sign/zero and overflow publication. Narrow before every byte extraction.
func signedOperands(w io.Writer, ops []nativeOp, reg func(byte) string) (string, string) {
	var value [16]string
	get := func(n byte) string {
		if v := value[n]; v != "" {
			return v
		}
		return reg(n)
	}
	for i, o := range ops {
		if o.signedSelector() {
			continue
		}
		a, b := get(o.src), get(o.op&15)
		if i == len(ops)-1 {
			fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_SIGNED, 0);\n", o.pc)
			return a, b
		}
		var expression string
		switch o.op >> 4 {
		case 5:
			if o.src == o.op&15 {
				expression = "2u * " + a
				if doubledByte(o, ops[i+1]) {
					fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_SCALE, 0);\n", ops[i+1].pc)
				}
			} else {
				expression = a + " + " + b
			}
		case 6:
			expression = a + " - " + b
		case 8:
			expression = fmt.Sprintf("fx_signed8((uint8_t)%s) * fx_signed8((uint8_t)%s)", a, b)
		case 12:
			expression = a + " >> 8"
		default:
			panic("unexpected signed math producer")
		}
		value[o.dst] = "((uint16_t)(" + expression + "))"
	}
	panic("missing signed math consumer")
}

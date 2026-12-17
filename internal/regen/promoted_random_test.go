package regen

import (
	"fmt"
	"math/rand"
	"strings"
)

// program writes random routines for the check. They are valid in the way
// compiled or hand-written code is: what they push they pull again, at the
// same widths, and calls go to earlier routines. Beyond that anything goes,
// so the proofs of the pass meet combinations that no game has shown yet.
type program struct {
	*rand.Rand
	code     []byte
	org      int
	m, x     byte // widths here, 1 for eight bits
	routines []guest
	places   []guest // where other code can join a routine
	fixes    []fix
	end      [2]byte // widths this routine returns with
	far      bool
	depth    int // bytes pushed
	nest     int
	index    int
	cost     int // an upper bound for the work of a routine
	times    int // and how often the code here runs in it
	skips    bool
}

type guest struct {
	pc        int
	m, x      byte
	endM, end byte
	far       bool
	skips     bool // it may return to the caller's caller
	cost      int
}

// fix is an operand that holds the address of a place in the code, plus add.
type fix struct{ at, to, add int }

func (p *program) pc() int                { return p.org + len(p.code) }
func (p *program) one(n int) bool         { return p.Intn(n) == 0 }
func (p *program) emit(b ...byte)         { p.code = append(p.code, b...) }
func (p *program) word(op byte, v int)    { p.emit(op, byte(v), byte(v>>8)) }
func pick[T any](p *program, from ...T) T { return from[p.Intn(len(from))] }

// widths puts M and X to the given values, with one instruction or two.
func (p *program) widths(m, x byte) {
	set, clear := m&^p.m<<5|x&^p.x<<4, p.m&^m<<5|p.x&^x<<4
	if set != 0 {
		p.emit(0xe2, set)
	}
	if clear != 0 {
		p.emit(0xc2, clear)
	}
	p.m, p.x = m, x
}

func (p *program) immediate(op, wide byte) {
	p.emit(op, byte(p.value()))
	if wide == 0 {
		p.emit(byte(p.value() >> 8))
	}
}

func (p *program) value() int {
	return pick(p, 0, 1, 2, 0x7f, 0x80, 0xff, 0x100, 0x7fff, 0x8000, 0xffff, p.Intn(0x10000), p.Intn(0x40))
}

// Addresses come from small pools, so that routines touch each other's data.
func (p *program) direct() byte { return byte(0x10 + p.Intn(24)) }
func (p *program) low() int     { return pick(p, 0x200, 0x300, 0x1000, 0x1e00) + p.Intn(0x40) }

// operand appends an instruction of the main group (ORA, AND, EOR, ADC, STA,
// LDA, CMP, SBC) with a random way to address memory.
func (p *program) operand(op byte) {
	switch p.Intn(17) {
	case 0, 1, 2:
		p.emit(op|0x05, p.direct())
	case 3, 4, 5:
		p.word(op|0x0d, p.low())
	case 6:
		p.emit(op|0x15, p.direct())
	case 7, 8, 9: // a field of an object
		p.word(op|0x1d, p.Intn(0x20))
	case 10:
		p.word(op|0x19, pick(p, p.Intn(0x20), p.low()))
	case 11:
		p.word(op|0x1d, p.low())
	case 12:
		p.emit(op|pick[byte](p, 0x01, 0x12, 0x11, 0x07, 0x17), p.direct())
	case 13:
		p.word(op|pick[byte](p, 0x0f, 0x1f), pick(p, p.low(), p.Intn(0x10000)))
		p.emit(pick[byte](p, 0x00, 0x7e, 0x7f))
	case 14:
		if p.depth > 1 {
			p.emit(op|0x03, byte(1+p.Intn(p.depth-1)))
			return
		} else if op != 0x80 && !p.far {
			p.emit(op|0x03, byte(p.depth+3)) // what the caller passed
			return
		}
		fallthrough
	case 15:
		if op != 0x80 {
			p.immediate(op|0x09, p.m)
			return
		}
		fallthrough
	default:
		if op == 0x80 || op == 0xa0 { // a device
			p.word(op|0x0d, pick(p, 0x20ff, 0x2100, 0x2118, 0x213f, 0x2140, 0x2141, 0x2143, 0x4202, 0x4204, 0x420a, 0x420b, 0x420f, 0x4210, 0x4212, 0x4214, 0x4216, 0x4218))
			return
		}
		p.word(op|0x0d, 0x8000+p.Intn(0x7000))
	}
}

// host gets to a register with a callback, mostly in a roundabout way.
func (p *program) host() {
	reg := pick(p, 0x2100, 0x2140, 0x2141, 0x2143, 0x4210, 0x420b) - p.Intn(2)
	op := pick[byte](p, 0x80, 0x80, 0x80, 0xa0, 0xa0, 0x60, 0x00, 0xc0)
	m, at := p.m, p.direct()
	load := func(to byte, v int) { // LDA #v, STA to
		p.word(0xa9, v)
		p.emit(0x85, to)
	}
	switch p.Intn(9) {
	case 0: // a pointer
		p.widths(0, p.x)
		load(at, reg)
		p.widths(m, p.x)
		p.emit(op|0x12, at)
	case 1: // one with a bank
		p.widths(0, p.x)
		load(at, reg)
		load(at+2, pick(p, 0x00, 0x80, 0x3f, 0x7e))
		p.widths(m, p.x)
		p.emit(op|0x07, at)
	case 2: // an index with the whole address
		if p.x == 0 {
			field := p.Intn(0x20)
			p.word(0xa2, reg-field)
			p.word(op|0x1d, field)
		}
	case 3: // an index nobody knows
		p.emit(0xa4, at)
		p.word(op|0x19, reg-p.Intn(0x40))
	case 4: // PHD, PEA, PLD, the access, PLD
		p.emit(0x0b)
		p.word(0xf4, reg&^0xff)
		p.emit(0x2b, op|0x05, byte(reg), 0x2b)
	case 5: // work in place
		p.word(pick[byte](p, 0x0e, 0x2e, 0x4e, 0x6e, 0xce, 0xee, 0x0c, 0x1c, 0x9c), reg)
	case 6: // around the end of a bank
		if p.x == 0 {
			p.word(0xa2, reg+0x1000)
			p.word(op|0x1f, 0xf000)
			p.emit(pick[byte](p, 0x7f, 0xff, 0xbf))
		}
	case 7:
		p.word(pick[byte](p, 0x8e, 0x8c, 0xae, 0xac, 0xec, 0xcc), reg)
	case 8: // a pointer with an index
		p.widths(0, p.x)
		load(at, reg-0x20)
		p.widths(m, p.x)
		p.immediate(0xa0, p.x)
		p.emit(op|0x11, at)
	}
}

func (p *program) simple() {
	switch p.Intn(24) {
	case 0, 1, 2, 3, 4:
		p.operand(0xa0)
	case 5, 6, 7:
		p.operand(0x80)
	case 8, 9, 10:
		p.operand(pick[byte](p, 0x00, 0x20, 0x40, 0x60, 0xc0, 0xe0))
	case 11:
		p.emit(pick[byte](p, 0xaa, 0xa8, 0x8a, 0x98, 0x9b, 0xbb, 0xeb, 0x7b, 0xba, 0x3b))
	case 12:
		p.emit(pick[byte](p, 0xe8, 0xc8, 0xca, 0x88, 0x1a, 0x3a, 0x0a, 0x2a, 0x4a, 0x6a))
	case 13:
		p.emit(pick[byte](p, 0x18, 0x38, 0x18, 0x38, 0xb8, 0x78, 0x58))
	case 14: // shifts and counts in memory
		op := pick[byte](p, 0x00, 0x20, 0x40, 0x60, 0xc0, 0xe0)
		switch p.Intn(4) {
		case 0:
			p.emit(op|0x06, p.direct())
		case 1:
			p.word(op|0x0e, p.low())
		case 2:
			p.word(op|0x1e, p.Intn(0x20))
		case 3:
			p.emit(op|0x16, p.direct())
		}
	case 15:
		switch p.Intn(4) {
		case 0:
			p.emit(0x64, p.direct())
		case 1:
			p.word(0x9c, p.low())
		case 2:
			p.word(0x9e, p.Intn(0x20))
		case 3:
			p.emit(pick[byte](p, 0x04, 0x14, 0x24), p.direct())
		}
	case 16:
		p.immediate(pick[byte](p, 0xa2, 0xa0, 0xe0, 0xc0), p.x)
	case 17, 18:
		p.emit(pick[byte](p, 0xa6, 0xa4, 0x86, 0x84, 0xe4, 0xc4), p.direct())
	case 19:
		p.word(pick[byte](p, 0xae, 0xac, 0x8e, 0x8c, 0xec, 0xcc), p.low())
	case 20: // an object's address
		if p.x == 0 {
			p.word(pick[byte](p, 0xa2, 0xa0), 0x200+0x40*p.Intn(24))
		}
	case 21:
		p.immediate(0x89, p.m)
	case 22:
		p.word(pick[byte](p, 0xbe, 0xbc), pick(p, p.Intn(0x20), p.low()))
	case 23:
		p.immediate(0xa9, p.m)
	}
}

// block writes a few statements.
func (p *program) block() {
	p.nest++
	for n := 1 + p.Intn(5); n > 0; n-- {
		p.statement()
	}
	p.nest--
}

func (p *program) statement() {
	if p.nest > 4 {
		p.simple()
		return
	}
	switch p.Intn(42) {
	case 23, 24:
		p.host()
	case 0:
		p.widths(byte(p.Intn(2)), byte(p.Intn(2)))
	case 15, 16:
		p.count()
	case 17:
		p.device()
	case 18:
		p.frame()
	case 19, 20:
		p.argument()
	case 21:
		p.skip()
	case 22:
		p.detour()
	case 1, 2, 3:
		p.branch()
	case 4:
		p.loop()
	case 5, 6, 7, 8:
		p.call()
	case 9:
		p.pushed()
	case 10: // a wait that an interrupt ends
		p.emit(pick[byte](p, 0xa5, 0xa5, 0xa6, 0xa4), p.direct(), pick[byte](p, 0xf0, 0xd0, 0x30, 0x10), 0xfc)
	case 11:
		p.table()
	case 12:
		if p.one(3) { // a status that stays changed for a while
			p.emit(0xf8)
			p.operand(pick[byte](p, 0x60, 0xe0))
			p.emit(0xd8)
		}
	case 13:
		if p.one(4) { // leave early
			at := len(p.code) + 1
			p.emit(pick[byte](p, 0xf0, 0xd0, 0x90, 0xb0, 0x30, 0x10, 0x50, 0x70), 0)
			m, x := p.m, p.x
			p.leave()
			p.m, p.x = m, x
			p.code[at] = byte(len(p.code) - at - 1)
		}
	case 14:
		if p.x == 0 && p.one(3) { // MVN $7E,$00 or MVP
			p.word(0xa2, p.low())
			p.word(0xa0, 0x1000+p.Intn(0x200))
			m := p.m
			p.widths(0, 0)
			p.word(0xa9, p.Intn(12))
			p.emit(0x8b, pick[byte](p, 0x54, 0x44), pick[byte](p, 0x7e, 0x7e, 0x00), 0x00, 0xab)
			p.widths(m, 0)
		}
	default:
		p.simple()
	}
}

// branch writes an if with or without an else. Both ways usually meet at the
// same widths again.
func (p *program) branch() {
	m, x := p.m, p.x
	at := len(p.code) + 1
	p.emit(pick[byte](p, 0xf0, 0xd0, 0x90, 0xb0, 0x30, 0x10, 0x50, 0x70), 0)
	p.block()
	endM, endX := p.m, p.x
	if p.one(2) {
		if p.one(8) {
			endM, endX = m, x
		}
		p.widths(m, x)
		p.short(at)
		return
	}
	p.emit(0x82, 0, 0)
	p.short(at)
	over := len(p.code)
	p.m, p.x = m, x
	p.block()
	p.widths(endM, endX)
	n := len(p.code) - over
	p.code[over-2], p.code[over-1] = byte(n), byte(n>>8)
}

// short completes a conditional branch. One that is too far gets a BRL.
func (p *program) short(at int) {
	n := len(p.code) - at - 1
	if n <= 0x7f {
		p.code[at] = byte(n)
		return
	}
	tail := append([]byte{}, p.code[at+1:]...)
	p.code = append(p.code[:at+1], 0x82, byte(n), byte(n>>8))
	p.code = append(p.code, tail...)
	p.code[at-1] ^= 0x20 // the opposite condition skips the BRL
	p.code[at] = 3
	p.moved(at+1, 3)
}

// moved shifts what was noted behind a place where code went in.
func (p *program) moved(from, by int) {
	for i := range p.fixes {
		f := &p.fixes[i]
		if f.at >= from {
			f.at += by
		}
		if f.to >= from {
			f.to += by
		}
	}
}

func (p *program) loop() {
	m, x := p.m, p.x
	counter, times := byte(0x40+(5*p.index+p.nest)%180), p.times
	if p.one(2) {
		p.widths(1, x)
	}
	p.emit(0xa9, byte(1+p.Intn(3)))
	if p.m == 0 {
		p.emit(0)
	}
	p.emit(0x85, counter)
	m, x = p.m, p.x
	top := len(p.code)
	p.times *= 3
	p.block()
	p.times = times
	p.widths(m, x)
	p.emit(0xc6, counter)
	p.back(top, 0xd0)
}

func (p *program) call() {
	if len(p.routines) == 0 {
		p.simple()
		return
	}
	r := p.routines[p.Intn(len(p.routines))]
	if !p.mayCall(r) || !p.spend(r) {
		return
	}
	if !p.one(12) { // now and then at widths nobody expects
		p.widths(r.m, r.x)
	} else if p.m != r.m || p.x != r.x {
		return
	}
	if r.far {
		p.word(0x22, r.pc)
		p.emit(pick[byte](p, 0x00, 0x00, 0x80))
	} else {
		p.word(0x20, r.pc)
	}
	p.m, p.x = r.endM, r.end
}

// count writes a loop over an index register, as for a list of objects.
func (p *program) count() {
	m, x, times := p.m, p.x, p.times
	useY := p.one(2)
	p.immediateValue(map[bool]byte{false: 0xa2, true: 0xa0}[useY], pick(p, 2, 4, 6, 7), p.x)
	top := len(p.code)
	p.times *= 5
	for n := 1 + p.Intn(3); n > 0; n-- {
		// Not every statement leaves the register alone, so save it.
		if p.one(2) {
			p.word(pick[byte](p, 0x9d, 0xbd, 0x1d, 0x7d, 0x9e, 0xfe, 0xde), pick(p, p.low(), p.Intn(0x20)))
			continue
		}
		p.emit(map[bool]byte{false: 0xda, true: 0x5a}[useY])
		p.depth += 2 - int(x)
		p.nest++
		p.statement()
		p.nest--
		p.depth -= 2 - int(x)
		p.widths(p.m, x)
		p.emit(map[bool]byte{false: 0xfa, true: 0x7a}[useY])
	}
	p.times = times
	p.widths(m, x)
	p.emit(map[bool]byte{false: 0xca, true: 0x88}[useY])
	if p.one(2) {
		p.emit(map[bool]byte{false: 0xca, true: 0x88}[useY])
	}
	p.back(top, 0x10)
}

// back closes a loop with a condition.
func (p *program) back(top int, op byte) {
	if n := top - len(p.code) - 2; n >= -0x80 {
		p.emit(op, byte(n))
	} else {
		n -= 3
		p.emit(op^0x20, 3, 0x82, byte(n), byte(n>>8))
	}
}

func (p *program) immediateValue(op byte, v int, wide byte) {
	p.emit(op, byte(v))
	if wide == 0 {
		p.emit(byte(v >> 8))
	}
}

// device waits for a hardware flag, or multiplies.
func (p *program) device() {
	m, x := p.m, p.x
	p.widths(1, x)
	if p.one(2) {
		p.word(0xad, pick(p, 0x4212, 0x4210))
		p.emit(pick[byte](p, 0x10, 0x30), 0xfb)
	} else {
		p.word(0x8d, 0x4202)
		p.emit(0xeb)
		p.word(0x8d, 0x4203)
		p.emit(0xea)
		p.widths(p.m, p.x)
		p.word(pick[byte](p, 0xad, 0xae), 0x4216)
	}
	p.widths(m, x)
}

// frame makes room on the stack, or points S into a buffer for a while.
func (p *program) frame() {
	m, x := p.m, p.x
	p.widths(0, x)
	if n := 2 + 2*p.Intn(4); p.one(2) {
		p.emit(0x3b, 0x38, 0xe9, byte(n), 0, 0x1b) // TSC, SEC, SBC #n, TCS
		p.depth += n
		p.block()
		p.depth -= n
		p.widths(0, p.x)
		p.emit(0x3b, 0x18, 0x69, byte(n), 0, 0x1b)
	} else {
		save := byte(0xf8 + p.nest)
		p.emit(0x3b, 0x85, save, 0xa9)
		p.emit(byte(0x40+p.Intn(0x40)), pick[byte](p, 0x04, 0x12), 0x1b)
		for k := 1 + p.Intn(6); k > 0; k-- {
			switch p.Intn(4) {
			case 0:
				p.word(0xf4, p.value())
			case 1:
				p.emit(0xa5, p.direct(), 0x48)
			case 2:
				p.emit(pick[byte](p, 0xda, 0x5a))
			case 3:
				p.emit(0xd4, p.direct())
			}
		}
		p.emit(0xa5, save, 0x1b)
	}
	p.widths(m, p.x)
}

// argument passes a word on the stack. The callee may look at it or not.
func (p *program) argument() {
	if len(p.routines) == 0 {
		return
	}
	p.word(0xf4, p.value())
	p.depth += 2
	p.call()
	p.depth -= 2
	if p.one(2) {
		p.widths(0, p.x)
		p.emit(0x68)
	} else {
		p.widths(p.m, 0)
		p.emit(pick[byte](p, 0xfa, 0x7a))
	}
}

// skip returns to the caller's caller now and then.
func (p *program) skip() {
	if p.far || p.depth > 0 || !p.one(3) {
		return
	}
	p.skips = true
	m, x := p.m, p.x
	p.widths(0, x)
	p.emit(0xa5, p.direct(), 0x29, 7, 0)
	at := len(p.code) + 1
	p.emit(0xd0, 0, 0x68)
	p.widths(p.end[0], p.end[1])
	p.emit(0x60)
	p.code[at] = byte(len(p.code) - at - 1)
	p.m, p.x = 0, x
	p.widths(m, x)
}

// detour pushes the address behind it and jumps to a routine, or returns to
// one it looked up.
func (p *program) detour() {
	if len(p.routines) == 0 {
		return
	}
	r := p.routines[p.Intn(len(p.routines))]
	// The decoder takes the jump for a tail call and expects the widths that
	// the routine returns with from this one too.
	if r.far || !p.mayCall(r) || p.end != [2]byte{r.endM, r.end} || !p.spend(r) {
		return
	}
	p.widths(r.m, r.x)
	p.word(0xf4, 0)
	at := len(p.code) - 2
	if p.one(2) {
		p.word(0x4c, r.pc)
	} else {
		p.word(0xf4, r.pc-1)
		p.emit(0x60)
	}
	p.fixes = append(p.fixes, fix{at, len(p.code), -1})
	p.m, p.x = r.endM, r.end
}

// mayCall reports whether a routine that drops its caller finds the stack and
// the widths that caller would leave.
func (p *program) mayCall(r guest) bool {
	return !r.skips || p.depth == 0 && !p.far && p.end == [2]byte{r.endM, r.end}
}

// spend keeps the calls below one routine from growing without end.
func (p *program) spend(r guest) bool {
	if p.cost+p.times*r.cost > 2000 {
		return false
	}
	p.cost += p.times * r.cost
	return true
}

// table calls through one of four entries that share their widths.
func (p *program) table() {
	var list []guest
	for _, i := range p.Perm(len(p.routines)) {
		r := p.routines[i]
		if len(list) < 2 && !r.far && r.m == p.m && r.x == p.x && p.mayCall(r) && p.spend(r) && (len(list) == 0 || r.endM == list[0].endM && r.end == list[0].end) {
			list = append(list, r)
		}
	}
	if len(list) < 2 {
		p.simple()
		return
	}
	p.emit(0xa5, p.direct(), 0x29, 2)
	if p.m == 0 {
		p.emit(0)
	}
	p.emit(0xaa, 0xfc, 0, 0, 0x80, 4) // TAX, JSR (table,X), BRA over the table
	p.fixes = append(p.fixes, fix{len(p.code) - 4, len(p.code), 0})
	for _, r := range list {
		p.emit(byte(r.pc), byte(r.pc>>8))
	}
	p.m, p.x = list[0].endM, list[0].end
}

// pushed saves something, runs a block and takes it back, not always to the
// same place.
func (p *program) pushed() {
	m, x := p.m, p.x
	kind := p.Intn(10)
	bytes := 0
	switch kind {
	case 0, 1:
		p.emit(0x48)
		bytes = 2 - int(m)
	case 2, 3:
		p.emit(pick[byte](p, 0xda, 0x5a))
		bytes = 2 - int(x)
	case 4:
		p.emit(0x08)
		bytes = 1
	case 5:
		p.emit(0x8b, 0x4b, 0xab) // PHB, PHK, PLB
		bytes = 1
	case 6:
		p.emit(0x0b)
		bytes = 2
		if p.one(2) {
			p.word(0xf4, pick(p, 0, 0, 0x100, 0x1e00))
			p.emit(0x2b)
		}
	case 7:
		p.word(pick[byte](p, 0xf4, 0xf4, 0x62), p.Intn(0x100))
		bytes = 2
	case 8: // another data bank
		p.emit(0x8b)
		p.word(0xf4, pick(p, 0x7e7e, 0x7f7f, 0x8080, 0x7e00))
		p.emit(0xab, 0xab)
		bytes = 1
	case 9: // another direct page
		p.emit(0x0b)
		p.widths(0, p.x)
		p.word(0xa9, pick(p, 0, 0x100, 0x1e00, 0x200+0x40*p.Intn(24)))
		p.emit(0x5b)
		bytes = 2
	}
	p.depth += bytes
	p.block()
	p.depth -= bytes
	switch kind {
	case 0, 1:
		p.widths(m, p.x)
		p.emit(0x68)
	case 2, 3:
		p.widths(p.m, x)
		p.emit(pick[byte](p, 0xfa, 0x7a))
	case 4:
		p.emit(0x28)
		p.m, p.x = m, x
	case 5, 8:
		p.emit(0xab)
	case 6, 9:
		p.emit(0x2b)
	case 7:
		p.widths(0, p.x)
		p.emit(0x68)
	}
}

// leave returns, at the widths of the routine and with its stack.
func (p *program) leave() {
	for n := p.depth; n > 0; n-- {
		p.widths(1, p.x)
		p.emit(0x68)
	}
	p.widths(p.end[0], p.end[1])
	if p.far {
		p.emit(0x6b)
	} else {
		p.emit(0x60)
	}
}

// randomProgram gives code for promotedOptions: a main loop that calls every
// routine, and the routines.
func randomProgram(seed int64, count int) (map[uint32][]byte, string) {
	p := &program{Rand: rand.New(rand.NewSource(seed))}
	code := map[uint32][]byte{}
	var config strings.Builder
	config.WriteString("func Reset 8000 entry_mx:1,1\n")
	at := 0x8800
	for k := range count {
		m, x := byte(p.Intn(2)), byte(p.Intn(2))
		r := guest{pc: at, m: m, x: x, endM: m, end: x, far: p.one(5)}
		if p.one(4) {
			r.endM, r.end = byte(p.Intn(2)), byte(p.Intn(2))
		}
		p.code, p.org, p.m, p.x, p.fixes, p.depth, p.nest, p.skips = nil, at, m, x, nil, 0, 0, false
		p.index, p.cost, p.times = k, 10, 1
		var places []guest
		p.end, p.far = [2]byte{r.endM, r.end}, r.far
		for n := 2 + p.Intn(6); n > 0; n-- {
			if p.one(4) {
				places = append(places, guest{pc: p.pc(), m: p.m, x: p.x, endM: r.endM, end: r.end, far: r.far, cost: 50})
			}
			p.block()
		}
		joins := append(p.places, p.routines...)
		if last := p.Intn(len(joins) + 1); last < len(joins) && p.one(4) && joins[last].far == r.far { // a tail
			t := joins[last]
			p.cost += t.cost
			p.widths(t.m, t.x)
			p.word(0x4c, t.pc)
			r.endM, r.end = t.endM, t.end
			if p.end != [2]byte{t.endM, t.end} { // an early return would disagree
				r.endM, r.end = 2, 2
			}
		} else {
			p.leave()
		}
		for _, f := range p.fixes {
			address := p.org + f.to + f.add
			p.code[f.at], p.code[f.at+1] = byte(address), byte(address>>8)
		}
		if at+len(p.code) > 0xfe00 {
			break
		}
		code[uint32(at)] = p.code
		fmt.Fprintf(&config, "func R%d %04X entry_mx:%d,%d\n", k, at, m, x)
		r.cost, r.skips = p.cost, p.skips
		for i := range places {
			places[i].skips = p.skips
		}
		if r.end != 2 {
			p.routines = append(p.routines, r)
			p.places = append(p.places, places...)
			if e := places; len(e) > 0 && e[len(e)-1].pc != at && p.one(3) { // a second entry
				e := e[len(e)-1]
				fmt.Fprintf(&config, "func E%d %04X entry_mx:%d,%d\n", k, e.pc, e.m, e.x)
				e.cost = r.cost
				p.routines = append(p.routines, e)
			}
		}
		at += len(p.code) + 1
	}
	p.code, p.org, p.m, p.x = []byte{0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a}, 0x8000, 0, 0
	top := len(p.code)
	for _, r := range p.routines {
		if r.skips {
			continue
		}
		p.emit(0xe2, r.m<<5|r.x<<4, 0xc2, (r.m^1)<<5|(r.x^1)<<4)
		if r.far {
			p.word(0x22, r.pc)
			p.emit(0)
		} else {
			p.word(0x20, r.pc)
		}
	}
	p.emit(0xc2, 0x30)
	n := top - len(p.code) - 3
	p.emit(0x82, byte(n), byte(n>>8))
	code[0x8000] = p.code
	// The NMI handler saves everything, calls something cheap and returns.
	p.code = []byte{0xc2, 0x30, 0x48, 0xda, 0x5a, 0x0b, 0x8b, 0x4b, 0xab, 0xa9, 0, 0, 0x5b, 0xe2, 0x20, 0xad, 0x10, 0x42}
	p.m, p.x = 1, 0
	for _, r := range p.routines {
		if !r.far && !r.skips && r.cost < 60 {
			p.widths(r.m, r.x)
			p.word(0x20, r.pc)
			p.m, p.x = r.endM, r.end
			break
		}
	}
	p.emit(0xc2, 0x30, 0xab, 0x2b, 0x7a, 0xfa, 0x68, 0x40)
	code[0x8780] = p.code
	code[0xffea] = []byte{0x80, 0x87}
	return code, config.String()
}

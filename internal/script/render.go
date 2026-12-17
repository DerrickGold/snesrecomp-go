package script

import (
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"strings"
)

const runtimeHeader = `/* Generated ROM script regions. Public fallbacks stay intact. */
#include "snesrecomp/game/script.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
#include <string.h>

#if SNESRECOMP_COMPACT_SHIPPING
#ifndef SR_SCRIPT_ATTRIBUTES
#define SR_SCRIPT_ATTRIBUTES
#endif
#if defined(__GNUC__)
#define SR_SC_INLINE static inline __attribute__((always_inline))
#else
#define SR_SC_INLINE static inline
#endif
SR_SC_INLINE uint16 sr_sc_even(CpuState *cpu,unsigned addr) {
#if defined(__GNUC__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    uint16 val;__builtin_memcpy(&val,__builtin_assume_aligned(cpu->ram+addr,2),2);return val;
#else
    return (uint16)(cpu->ram[addr]|(cpu->ram[addr+1]<<8));
#endif
}
SR_SC_INLINE void sr_sc_put(CpuState *cpu,unsigned addr,uint16 val) {
#if defined(__GNUC__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    __builtin_memcpy(__builtin_assume_aligned(cpu->ram+addr,2),&val,2);
#else
    cpu->ram[addr]=(uint8)val;cpu->ram[addr+1]=(uint8)(val>>8);
#endif
}
SR_SC_INLINE uint16 sr_sc_odd(CpuState *cpu,unsigned addr) {
    const uint8 *r=cpu->ram+addr;return (uint16)(r[0]|(r[1]<<8));
}
SR_SC_INLINE void sr_sc_put_odd(CpuState *cpu,unsigned addr,uint16 val) {
    uint8 *r=cpu->ram+addr;r[0]=(uint8)val;r[1]=(uint8)(val>>8);
}
SR_SC_INLINE uint16 sr_sc_word(CpuState *cpu, unsigned addr) {
    const uint8 *r=cpu->ram+addr;
    if (!(addr&1u)) {
       return sr_sc_even(cpu,addr);
    }
    return (uint16)(r[0]|(r[1]<<8));
}
SR_SC_INLINE void sr_sc_store(CpuState *cpu, unsigned addr, uint16 val) {
    uint8 *r=cpu->ram+addr;
    if (!(addr&1u)) {sr_sc_put(cpu,addr,val); return;}
    r[0]=(uint8)val; r[1]=(uint8)(val>>8);
}
SR_SC_INLINE uint16 sr_sc_read(CpuState *cpu, uint16 addr) {
    if (addr<=0x1ffeu) return sr_sc_word(cpu,addr);
    return cpu_read16(cpu,0,addr);
}
SR_SC_INLINE void sr_sc_write(CpuState *cpu, uint16 addr, uint16 val) {
    if (addr<=0x1ffeu) sr_sc_store(cpu,addr,val);
    else cpu_write16(cpu,0,addr,val);
}
static inline uint16 sr_sc_port(CpuState *cpu, uint8 bank, uint16 addr) {
#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION
    return sr_dsp1_project06_read(cpu,bank,addr,2);
#else
    return cpu_read16(cpu,bank,addr);
#endif
}
`
const load = `a=cpu->A;x=cpu->X;y=cpu->Y;sp=cpu->S;
n=cpu->_flag_N;z=cpu->_flag_Z;v=cpu->_flag_V;c=cpu->_flag_C;p=cpu->P;`

// A resumable indexed child always lands on the PLX proved by pullSuffix.
// Read the live stack slot at PLX, even when the child changed it. The
// outgoing X and lazy N/Z cannot reach any instruction before that pull.
// Keep P separate: PLX updates only two of its bits.
const loadBeforePullX = `a=cpu->A;y=cpu->Y;sp=cpu->S;
v=cpu->_flag_V;c=cpu->_flag_C;p=cpu->P;`
const save = `cpu->A=a;cpu->X=x;cpu->Y=y;cpu->S=sp;
cpu->_flag_N=n;cpu->_flag_Z=z;cpu->_flag_V=v;cpu->_flag_C=c;cpu->P=p;`

func simple(st step, prefix string) string {
	i := st.i
	op := i.Mnemonic
	next := fmt.Sprintf("goto %s%04x;", prefix, st.next)
	if s := conditional[op]; s != "" {
		return fmt.Sprintf("if (%s) {goto %s%04x;} %s", s, prefix, i.Operand, next)
	}
	if i.Opcode == 0x4c || i.Opcode == 0x80 || i.Opcode == 0x82 {
		return fmt.Sprintf("goto %s%04x;", prefix, i.Operand)
	}
	if r := pushes[op]; r != "" {
		return fmt.Sprintf("sr_sc_store(cpu,sp-1,%s);sp-=2; %s", r, next)
	}
	if r := pulls[op]; r != "" {
		return fmt.Sprintf("sp+=2; %s=sr_sc_word(cpu,sp-1); n=%s>>15;z=!%s;p=(p&~0x82u)|(n<<7)|(z<<1); %s", r, r, r, next)
	}
	return st.code + "\n" + next
}
func inlineCall(b *block, i *instruction) string {
	var s strings.Builder
	fmt.Fprintf(&s, "sr_sc_store(cpu,sp-1,0x%04xu);sp-=2; goto @%04x;\n", uint16(i.Address)+2, b.head)
	for _, pc := range keys(b.ops) {
		st := b.ops[pc]
		fmt.Fprintf(&s, "@%04x: ", pc)
		if st.i.Opcode == 0x60 {
			s.WriteString("sp+=2; goto @done;\n")
		} else {
			fmt.Fprintln(&s, simple(st, "@"))
		}
	}
	s.WriteString("@done:;")
	return s.String()
}

// openSelector preserves the site's ordered destinations after a real indexed
// read. A short tail must never dispatch to another open short tail. A failed
// field guard or an opaque entry goes straight to slow, outside this selector.
func (p *planner) openSelector(b *block, at uint16, level int) string {
	body := p.layers[level].blocks
	var code strings.Builder
	add := func(dest uint16) {
		fmt.Fprintf(&code, "if(target==0x%04xu)goto h%04x_%04x;\n", dest, dest, dest)
	}
	if len(b.cursors[at]) > 16 {
		for _, dest := range keys(b.edges[at]) {
			if body[dest] != nil {
				add(dest)
			}
		}
	}
	if level == 0 {
		allowShort := b.callbackOrExit() && !b.shortTail()
		for _, dest := range keys(body) {
			candidate := body[dest]
			if p.terminalLeaf(candidate) || allowShort && candidate.shortTail() {
				add(dest)
			}
		}
	}
	return code.String()
}

func (p *planner) render() string {
	header, _ := p.renderWithRoutes()
	return header
}

func (p *planner) renderWithRoutes() (string, *RouteTable) {
	var locality *RouteTable
	var s strings.Builder
	s.WriteString(runtimeHeader)
	inputs := p.inputs()
	handoff := p.publicHandoff()
	closed := map[uint16]bool{}
	leaves := map[uint16][]string{}
	for _, pc := range keys(p.Entries) {
		e := p.Entries[pc]
		if len(e) != 1 {
			continue
		}
		f := strings.Split(e[0], ":")
		if p.leaf(pc) {
			leaves[pc] = f
			if p.Automatic {
				continue
			}
			fmt.Fprintf(&s, "extern bool %s(CpuState*, RecompCompiledEntry);\nextern RecompReturn %s(CpuState*, RecompCompiledEntry);\n", f[2], f[1])
		}
	}
	if !p.Automatic && len(leaves) > 0 {
		s.WriteString("static int sr_sc_leaf(CpuState *cpu, uint32 target, uint16 entry_s, uint32 jsr, int nested) {switch((uint16)target){\n")
		for _, pc := range keys(leaves) {
			f := leaves[pc]
			if has(p.ReturnLeaves, f[1]) {
				// The leaf consumes exactly one RTS and preserves the admission
				// contract. Only this successful path can return the stable sentinel.
				fmt.Fprintf(&s, "case 0x%04x:return sr_script_leaf_rts(cpu,target,%s,%s)==-1 ? -3 : -2;\n", pc, f[2], f[1])
			} else {
				fmt.Fprintf(&s, "case 0x%04x:return nested ? -2 : sr_script_hle(cpu,target,jsr,entry_s,%s,%s);\n", pc, f[2], f[1])
			}
		}
		s.WriteString("default:return -2;}}\n")
	}
	// Keep one immutable set of checked rows for both levels. A nested
	// call can use the public bindings, never an outer rejoin ordinal.
	var rejoin strings.Builder
	var outerLabels map[uint16]uint16
	var routes string
	if handoff {
		outerLabels = p.rejoinSelector(&rejoin, keys(p.layers[0].blocks))
		routes, locality = p.registryRoutes(outerLabels)
		if routes != "" {
			s.WriteString("#if SR_SCRIPT_FAST\nSR_SC_INLINE const SrScriptRoutes *sr_sc_routes(void) {\n" + routes + "return &routes;\n}\n#endif\n")
		}
	}
	for level := 1; level >= 0; level-- {
		body := p.layers[level].blocks
		var dense, labels map[uint16]uint16
		if level == 0 {
			labels = outerLabels
		}
		if level == 0 {
			s.WriteString("static SR_SCRIPT_ATTRIBUTES int sr_script_step(CpuState *cpu, uint16 entry_s, uint32 jsr,int admitted) {\n")
			fmt.Fprintf(&s, "if(!cpu||cpu->PB!=0x%02xu||(cpu->DB&0x7fu)!=0x%02xu) return -2;\n", p.Bank, p.Bank&127)
			p.emitSiteGuard(&s)
			if lookup, ids := p.selectRoot(labels); ids != nil {
				dense = ids
				s.WriteString(lookup)
			} else {
				s.WriteString("uint16 target; switch(cpu->X){\n")
				for _, x := range keys(p.roots) {
					fmt.Fprintf(&s, "case 0x%04x:target=0x%04x;break;\n", x, p.roots[x])
				}
				s.WriteString("default:return -2;}\n")
			}
			s.WriteString("if(!admitted && !sr_script_available(cpu,3))return -2;\nint stable=1;\nsr_sc_store(cpu,cpu->S-1,(uint16)(jsr+2));cpu->S-=2;cpu->host_return_valid=1;\n")
		} else {
			s.WriteString("static SR_SCRIPT_ATTRIBUTES inline int sr_sc_nested(CpuState *cpu, uint16 entry_s, uint32 jsr, uint32 site, uint16 target, uint32 outer_jsr, uint32 outer_target, uint32 suffix_site, uint16 suffix_base, unsigned increments) {\n")
		}
		// Dense roots and guarded public continuations can share one
		// register reload and handler switch. Public roots never enter
		// that switch until the runtime releases a verified live tail.
		shared := dense != nil && labels != nil
		if level == 0 {
			s.WriteString("uint32 site=jsr;\n")
			if shared {
				s.WriteString("uint32 ordinal=tag>>16;\n")
			}
		}
		// The public wrapper already has the current CPU state. Jump to
		// it before filling any locals, and skip the matching spill.
		publicRoot := false
		if handoff && level == 0 {
			for _, pc := range keys(p.roots) {
				if p.leaf(p.roots[pc]) {
					publicRoot = true
					break
				}
			}
			if publicRoot && dense != nil {
				s.WriteString("if(tag&0x80000000u){target=(uint16)(tag>>16);stable=2;goto public_call;}\n")
			} else if publicRoot {
				seen := map[uint16]bool{}
				for _, pos := range keys(p.roots) {
					pc := p.roots[pos]
					if !seen[pc] && p.leaf(pc) {
						fmt.Fprintf(&s, "if(target==0x%04xu){stable=2;goto public_call;}\n", pc)
						seen[pc] = true
					}
				}
			}
		}
		s.WriteString("uint16 a,x,y,sp;uint8 p;unsigned n,z,v,c;\n")
		if shared {
			s.WriteString("goto sc_enter;\n")
		} else {
			s.WriteString(load)
			if dense != nil {
				s.WriteString("\nswitch(tag>>16){\n")
			} else {
				s.WriteString("\nswitch(target){\n")
			}
			for _, h := range keys(body) {
				if level == 0 {
					head := false
					for _, r := range p.roots {
						if r == h {
							head = true
						}
					}
					if !head {
						continue
					}
				}
				if dense != nil {
					fmt.Fprintf(&s, "case %d:target=0x%04xu;goto h%04x_%04x;\n", dense[h], h, h, h)
				} else {
					fmt.Fprintf(&s, "case 0x%04x:goto h%04x_%04x;\n", h, h, h)
				}
			}
			if level == 0 {
				// A contracted hook may itself be an indexed root. Only an
				// ordinary live tail with unchanged bank/width/stack can rejoin.
				for _, pc := range keys(leaves) {
					root := false
					for _, h := range p.roots {
						if h == pc {
							root = true
							break
						}
					}
					if !root || handoff && publicRoot {
						continue
					}
					f := leaves[pc]
					if dense != nil {
						fmt.Fprintf(&s, "case %d: target=0x%04xu;\n", dense[pc], pc)
					} else {
						fmt.Fprintf(&s, "case 0x%04x:\n", pc)
					}
					if p.Automatic || has(p.ReturnLeaves, f[1]) {
						s.WriteString("goto slow;\n")
						continue
					}
					fmt.Fprintf(&s, "{uint32 dest,next;stable=0;int ret=sr_script_hle_next(cpu,0x%02x%04xu,jsr,entry_s,%s,%s,&dest,&next);if(ret==-2)return sr_script_resume(cpu,0x%02x%04xu,jsr,entry_s,jsr);if(ret!=-3)return ret;\n%s\ntarget=(uint16)dest;site=next;\n", p.Bank, pc, f[2], f[1], p.Bank, pc, load)
					for _, h := range keys(body) {
						if body[h].callbackOrExit() {
							fmt.Fprintf(&s, "if(target==0x%04xu)goto h%04x_%04x;\n", h, h, h)
						}
					}
					s.WriteString("goto slow;}\n")
				}
			}
			if dense != nil {
				s.WriteString("default:abort();}\n")
			} else {
				s.WriteString("default:goto slow;}\n")
			}
		}
		rts := false
		// Only byte-identical selectors within this function may share code.
		// The source PC and target remain live locals on every incoming edge.
		selectorIDs := make(map[string]int)
		var selectors []string
		for _, h := range keys(body) {
			b := body[h]
			dead, guarded := b.deadCachedNZ(), map[uint16]bool{}
			guard := b.prepareFields(dead, guarded)
			var proven map[uint16]map[uint16]bool
			if level == 0 && handoff {
				proven = p.rejoinProof(b, inputs[h])
			} else if level == 0 {
				proven = p.prove(b, inputs[h])
			}
			fused := map[uint16]string{}
			tails := map[uint16]string{}
			order := keys(b.ops)
			for _, pc := range order {
				if b.ops[pc].i.Opcode == 0xfc {
					if f := p.fuseCall(b, pc); f != nil {
						fused[pc] = f.child
						if f.tail != "" {
							s.WriteString(f.table)
							tails[b.callSuffix(pc)] = f.tail
						}
					}
				}
			}
			prefix := fmt.Sprintf("h%04x_", h)
			for _, at := range order {
				st := b.ops[at]
				i := st.i
				fmt.Fprintf(&s, "%s%04x:;\n", prefix, at)
				if at == h {
					s.WriteString(guard)
				}
				if fused[at+4] != "" {
					fmt.Fprintf(&s, "goto %s%04x;\n", prefix, at+4)
					continue
				}
				if fused[at+1] != "" {
					continue
				}
				if v, known := commonWord(proven[at], b.loads[at]); known {
					ld := &instruction{Mnemonic: i.Mnemonic, Operand: uint32(v), Mode: cpu65816.IMM, Length: 3, Opcode: map[string]byte{"LDA": 0xa9, "LDX": 0xa2, "LDY": 0xa0}[i.Mnemonic]}
					if code, ok := emitOperation(ld, nil, !dead[at]); ok {
						closed[h] = true
						fmt.Fprintf(&s, "%s goto %s%04x;\n", code, prefix, st.next)
						continue
					}
				}
				s.WriteString(p.tableCode(b, at, prefix))
				s.WriteString(p.inputCode(b, at, prefix))
				s.WriteString(p.emitResults(b, at, prefix, dead, guarded))
				if vals := b.loads[at]; len(vals) > 0 && len(vals) <= 4 {
					idx := "x"
					if i.Mode == cpu65816.ABSY {
						idx = "y"
					}
					for _, v := range keys(vals) {
						if p.tableWord(int(v)+int(i.Operand)) != int(vals[v]) {
							continue
						}
						ld := &instruction{Mnemonic: i.Mnemonic, Operand: uint32(vals[v]), Mode: cpu65816.IMM, Length: 3, Opcode: map[string]byte{"LDA": 0xa9, "LDX": 0xa2, "LDY": 0xa0}[i.Mnemonic]}
						if code, ok := emitOperation(ld, nil, !dead[at]); ok {
							fmt.Fprintf(&s, "if (%s==0x%04xu) {%s goto %s%04x;}\n", idx, v, code, prefix, st.next)
						}
					}
				}
				if i.Opcode == 0x4c && level == 0 && p.leaf(uint16(i.Operand)) {
					f := leaves[uint16(i.Operand)]
					if p.Automatic || has(p.ReturnLeaves, f[1]) {
						fmt.Fprintf(&s, "target=0x%04xu;site=0x%06xu;goto slow;\n", i.Operand, i.Address)
						continue
					}
					fmt.Fprintf(&s, "{ uint32 dest,next; stable=0; target=0x%04xu;site=0x%06xu; %s\nint ret=sr_script_hle_next(cpu,0x%02x%04xu,jsr,entry_s,%s,%s,&dest,&next); if(ret==-2) return sr_script_resume(cpu,0x%02x%04xu,site,entry_s,jsr); if(ret!=-3) return ret;\n%s\n target=(uint16)dest; site=next;\n", i.Operand, i.Address, save, p.Bank, i.Operand, f[2], f[1], p.Bank, i.Operand, load)
					for _, dest := range keys(b.edges[at]) {
						if body[dest] != nil {
							fmt.Fprintf(&s, "if(target==0x%04xu)goto h%04x_%04x;\n", dest, dest, dest)
						}
					}
					s.WriteString("goto slow;}\n")
					continue
				}
				switch i.Opcode {
				case 0x60:
					rts = true
					fmt.Fprintf(&s, "cpu_trace_block(cpu,0x%06xu); goto returned;\n", i.Address)
				case 0x7c:
					if jump := p.closedJump(i, proven[at], b.cursors[at], body); jump != "" {
						closed[h] = true
						s.WriteString(jump)
						continue
					}
					ordered := keys(b.cursors[at])
					// The port guarantees this ROM window is immutable and reads have
					// no side effects. Resolve small fanouts by the real X after PLX.
					if len(ordered) <= 16 {
						for _, x := range ordered {
							dest := b.cursors[at][x]
							if body[dest] != nil {
								fmt.Fprintf(&s, "if (x==0x%04xu) {target=0x%04xu;site=0x%06xu;goto h%04x_%04x;}\n", x, dest, i.Address, dest, dest)
							} else if p.Automatic && dest >= 0x8000 && p.leaf(dest) &&
								p.word(inc(int(x), int(i.Operand))) == int(dest) {
								// Only fold the immutable pointer. Preserve the public
								// predicate, its side effects and the real tail site.
								fmt.Fprintf(&s, "if (x==0x%04xu) {target=0x%04xu;site=0x%06xu;goto slow;}\n", x, dest, i.Address)
							}
						}
					}
					// A shared lookup only replaces the immutable word read.
					// Keep the same transfer site and all public dispatch edges.
					if tail := tails[at]; tail != "" {
						fmt.Fprintf(&s, "{%starget=cpu_read16_bank_wrap(cpu,cpu->PB,(uint16)(x+%du));}\nsite=0x%06xu;\n", tail, i.Operand, i.Address)
					} else {
						fmt.Fprintf(&s, "target=cpu_read16_bank_wrap(cpu,cpu->PB,(uint16)(x+%du));site=0x%06xu;\n", i.Operand, i.Address)
					}
					selector := p.openSelector(b, at, level)
					if !p.Automatic || selector == "" {
						s.WriteString(selector)
						s.WriteString("goto slow;\n")
						continue
					}
					id, ok := selectorIDs[selector]
					if !ok {
						id = len(selectors)
						selectorIDs[selector] = id
						selectors = append(selectors, selector)
					}
					fmt.Fprintf(&s, "goto sc_open_%d;\n", id)
				case 0xfc:
					suffix := b.callSuffix(at)
					fmt.Fprintf(&s, "{uint16 child;\n%ssr_sc_store(cpu,sp-1,0x%04xu); sp-=2; cpu->host_return_valid=1; uint32 child_site=0x%06xu;\n", fused[at], at+2, i.Address)
					if fused[at] != "" {
						s.WriteString("if(!child) ")
					} else if len(b.cursors[at]) <= 16 {
						for _, x := range keys(b.cursors[at]) {
							fmt.Fprintf(&s, "if(x==0x%04xu) child=0x%04xu; else\n", x, b.cursors[at][x])
						}
					}
					fmt.Fprintf(&s, `child=cpu_read16_bank_wrap(cpu,cpu->PB,(uint16)(x+%du));
      %s
      %s
      int result=sr_sc_nested(cpu,entry_s,0x%06xu,child_site,child,jsr,0x%02x%04xu,0x%02x%04xu,%du,%du);
      if(result==-1) stable=0;
      else if(result!=-3) return result==-2 ? -1 : result;
      %s
      goto %s%04x;
     }
`, i.Operand, p.inlineChild(b, at), save, i.Address, p.Bank, h, p.Bank, suffix, b.ops[suffix].i.Operand, suffix-at-4, loadBeforePullX, prefix, st.next)
				default:
					fmt.Fprintln(&s, strings.ReplaceAll(simple(st, prefix), "@", fmt.Sprintf("%sinline%04x_", prefix, at)))
				}
			}
		}
		if rts {
			s.WriteString("returned: sp+=2;" + save)
			if level == 0 {
				s.WriteString("return stable?-3:-1;\n")
			} else {
				s.WriteString("return -3;\n")
			}
		}
		for id, selector := range selectors {
			fmt.Fprintf(&s, "sc_open_%d:;\n%sgoto slow;\n", id, selector)
		}
		s.WriteString("slow:;\n" + save + "\n")
		if publicRoot {
			s.WriteString("public_call:;\n")
		}
		if shared {
			s.WriteString("{\n")
		}
		s.WriteString("uint32 address=((uint32)cpu->PB<<16)|target;\n")
		if level == 1 {
			if !p.Automatic && len(p.ReturnLeaves) > 0 && len(leaves) > 0 {
				// A single switch for root and child keeps predicate and body paired.
				// Full hooks may unwind, so nested dispatch must never invoke them.
				s.WriteString("if(sr_sc_leaf(cpu,address,entry_s,jsr,1)==-3)return -3;\n")
			}
			if routes != "" {
				s.WriteString("#if SR_SCRIPT_FAST\nreturn sr_script_child_routed(cpu,address,site,jsr,entry_s,outer_jsr,outer_target,suffix_site,suffix_base,increments,sr_sc_routes());\n#else\n")
			}
			s.WriteString("return sr_script_child(cpu,address,site,jsr,entry_s,outer_jsr,outer_target,suffix_site,suffix_base,increments);\n")
			if routes != "" {
				s.WriteString("#endif\n")
			}
			s.WriteString("}\n")
			continue
		}
		if handoff {
			// The first public entry owns its predicate, body, and complete
			// activation. The runtime can release only an ordinary live tail.
			// Only the root branch can set stable=2. The first real call
			// consumes that proof regardless of the predicate's decision.
			selector := "transfer>>24"
			if routes != "" {
				selector = "transfer"
				s.WriteString("uint32 dest,next,transfer;\n#if SR_SCRIPT_FAST\n")
				s.WriteString("SrScriptExit live;\nint ret=sr_script_resume_routed(cpu,address,site,entry_s,jsr,&live,stable==2,sr_sc_routes());\nif(ret!=-3)return ret;\ndest=live.target;next=live.site;\nif(!live.ordinal)return sr_script_resume(cpu,dest,next,entry_s,jsr);\ntransfer=live.ordinal;\n#else\nreturn sr_script_resume(cpu,address,site,entry_s,jsr);\n#endif\nstable=0;site=next;target=(uint16)dest;\n")
			} else {
				s.WriteString("uint32 dest,next;\n#if SR_SCRIPT_FAST\nint ret=sr_script_resume_checked(cpu,address,site,entry_s,jsr,&dest,&next,stable==2);\n#else\nint ret=sr_script_resume_next(cpu,address,site,entry_s,jsr,&dest,&next);\n#endif\nif(ret!=-3)return ret;\n")
				s.WriteString("stable=0;site=next;target=(uint16)dest;\n")
				s.WriteString(rejoin.String())
			}
			switch {
			case shared:
				s.WriteString("ordinal=" + selector + ";\n}\nsc_enter:;\n" + load + "\nswitch(ordinal){\n")
			case labels != nil:
				s.WriteString(load + "\nswitch(" + selector + "){\n")
			default:
				s.WriteString(load + "\nswitch(dest){\n")
			}
			for _, h := range keys(body) {
				if labels == nil {
					fmt.Fprintf(&s, "case 0x%02x%04xu:", p.Bank, h)
				} else {
					fmt.Fprintf(&s, "case %d:", labels[h])
				}
				if shared {
					fmt.Fprintf(&s, "target=0x%04xu;", h)
				}
				if closed[h] {
					guard := rejectUnknownCursor(inputs[h])
					if shared {
						// A direct root already matched its exact cursor.
						guard = "if(!stable){" + guard + "}"
					}
					s.WriteString(guard)
				}
				fmt.Fprintf(&s, "goto h%04x_%04x;\n", h, h)
			}
			// The wrapper already committed. A guard miss must resume the
			// new destination, never redispatch the original hook.
			if shared {
				// Only a verified full address reaches this switch. A
				// folded cursor guard may still reject the live rejoin.
				fmt.Fprintf(&s, "default:abort();}return sr_script_resume(cpu,0x%02x0000u|target,site,entry_s,jsr);}\n", p.Bank)
			} else {
				s.WriteString("}return sr_script_resume(cpu,dest,next,entry_s,jsr);}\n")
			}
			continue
		}
		if len(leaves) > 0 {
			s.WriteString("int ret=sr_sc_leaf(cpu,address,entry_s,jsr,0);if(ret!=-2)return ret==-3&&!stable ? -1 : ret;\n")
		}
		s.WriteString("return sr_script_resume(cpu,address,site,entry_s,jsr);\n}\n")
	}
	s.WriteString(`/* Reuse admission only inside one owner activation. Between steps the
 * owner may update WRAM, A/X/Y and arithmetic flags, never observer state,
 * banks, widths, stack, mode or mappings. Invalidate on every other call. */
typedef struct { CpuState *owner; uint16 stack; } SrScriptBatch;
SR_SC_INLINE int sr_try_script_batch(CpuState *cpu,uint16 entry_s,uint32 jsr,SrScriptBatch *batch){
    int admitted=cpu && batch->owner==cpu && batch->stack==cpu->S;
    batch->owner=NULL;
    int status=sr_script_step(cpu,entry_s,jsr,admitted);
    if(status!=-3)return status;
    batch->owner=cpu;
    batch->stack=cpu->S;
    return -1;
}
int sr_try_script_call(CpuState *cpu,uint16 entry_s,uint32 jsr){
    int status=sr_script_step(cpu,entry_s,jsr,0);
    return status==-3?-1:status;
}
`)
	s.WriteString("#undef SR_SC_INLINE\n#endif\n")
	return s.String(), locality
}

package script

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Two lists share a head and tail. One callback is compiled, the other
// belongs to the runtime. A separate cursor can only be reached by changing
// the saved PHX word in WRAM. No public root is added for that cursor.
func linkedScriptFixture(t *testing.T) (*Program, rom.Image, Config) {
	t.Helper()
	image := make(rom.Image, 0x8000)
	program := New(0x80)
	q := planner{Program: program, image: image}
	add := func(pc uint16, code ...byte) {
		copy(image[pc-0x8000:], code)
		entry := decoder.DecodeKey{PC: 0x800000 | uint32(pc)}
		graph := &decoder.Graph{Entry: entry, Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{}}
		for at := pc; at < pc+uint16(len(code)); {
			ins := q.decode(at, 0)
			if ins == nil {
				t.Fatalf("undecodable fixture at %04x", at)
			}
			key := decoder.DecodeKey{PC: ins.Address}
			graph.Instructions[key] = &decoder.DecodedInstruction{Key: key, Instruction: ins}
			at += uint16(ins.Length)
		}
		program.Add(pc, graph, nil)
	}
	add(0x8200, 0xfc, 0, 0, 0x60)
	// PHX; LDY 2,X; TYX; JSR (0,X); PLX; INX four times; JMP (0,X).
	add(0x8800, 0xda, 0xbc, 2, 0, 0xbb, 0xfc, 0, 0, 0xfa, 0xe8, 0xe8, 0xe8, 0xe8, 0x7c, 0, 0)
	// LDA $40; BEQ skip; LDA #$9010; STA $01fc; skip: INC $42; RTS.
	add(0x8900, 0xa5, 0x40, 0xf0, 6, 0xa9, 0x10, 0x90, 0x8d, 0xfc, 1, 0xe6, 0x42, 0x60)
	add(0x8a00, 0xe6, 0x46, 0x60)
	copy(image[0x1000:], []byte{0, 0x88, 0, 0x91, 0, 0x8a})
	copy(image[0x1014:], []byte{0, 0x8b})
	copy(image[0x1020:], []byte{0, 0x88, 0x20, 0x91, 0, 0x8a})
	copy(image[0x1100:], []byte{0, 0x89})
	copy(image[0x1120:], []byte{0x40, 0x8b})
	return program, image, Config{Sites: []uint16{0x8200}, Heads: []uint16{0x8800}}
}

func TestLinkedScriptBarriers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Program)
	}{
		{"unapproved entry", func(p *Program) { p.Entries[0x8800] = []string{"hle_func_if:Adjust:Ready:source"} }},
		{"unconditional interior", func(p *Program) { p.Entries[0x8808] = []string{"hle_func:Custom"} }},
		{"missing handler", func(p *Program) { delete(p.Entries, 0x8800) }},
		{"conflicting instruction", func(p *Program) { p.Nodes[0x8809].Opcode = 0xca }},
		{"narrow restore", func(p *Program) { p.Nodes[0x8808].X = 1 }},
		{"wrong JSR base", func(p *Program) { p.Nodes[0x8200].Operand = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, image, cfg := linkedScriptFixture(t)
			tc.change(p)
			if h, err := p.Generate(image, cfg); err == nil || h != "" {
				t.Fatal("incompatible script accepted")
			}
		})
	}
	p, image, cfg := linkedScriptFixture(t)
	p.Entries[0x8800] = []string{"hle_func_if:Adjust:Ready:source"}
	cfg.Transparent = []string{"Adjust"}
	if _, err := p.Generate(image, cfg); err != nil {
		t.Fatalf("explicit transparent entry: %v", err)
	}
	// The caller can still run when only the child is opaque. Its first
	// instruction must remain behind the original hook.
	p.Entries[0x8900] = []string{"hle_func_if:Counter:Admit:source"}
	plan, err := p.plan(image, cfg)
	if err != nil || plan.layers[1].blocks[0x8900] != nil {
		t.Fatalf("opaque child entered: %v", err)
	}
}

func TestConflictingPublicGraphs(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		p, image, cfg := linkedScriptFixture(t)
		key := decoder.DecodeKey{PC: 0x808805}
		a := *p.Nodes[0x8805]
		b := a
		b.DispatchTerminal = true
		if reverse {
			a, b = b, a
		}
		delete(p.Nodes, 0x8805)
		for _, node := range []*instruction{&a, &b, &a} {
			p.Add(0x8800, &decoder.Graph{Entry: decoder.DecodeKey{PC: 0x808800}, Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{
				key: {Key: key, Instruction: node},
			}}, nil)
		}
		if _, err := p.Generate(image, cfg); err == nil {
			t.Fatal("conflicting dispatch annotations survived")
		}
	}
}

func TestLinkedScriptExecution(t *testing.T) {
	p, image, cfg := linkedScriptFixture(t)
	// Different first pointers select distinct immutable cursors. Most
	// point to the same child. Keep one opaque child in the same family.
	for j := 0; j < 12; j++ {
		copy(image[0x1200+j*16:], []byte{0, 0x88, byte(2 + j*2), 0x91, 0, 0x8a})
		copy(image[0x1102+j*2:], []byte{0, 0x89})
	}
	header, err := p.Generate(image, cfg)
	for _, needle := range []string{"sc_calls[", "roots[", "child8800_8805_8900:", loadBeforePullX} {
		if !strings.Contains(header, needle) {
			t.Fatalf("missing fused path %q (%v)", needle, err)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	again, err := p.Generate(image, cfg)
	if err != nil || header != again {
		t.Fatalf("unstable generation: %v", err)
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	dir := t.TempDir()
	// The runtime has independent frame/dispatch tests. Stub only its
	// boundaries here, verifying complete CPU and stack handoff to them.
	src := `
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include "script_calls.h"
uint32 g_sr_current_guest_block;
static uint8 rom_data[0x8000];
static _Alignas(2) uint8 low[0x2000];
static int children, resumes, deny, mode, admissions;
enum {normal, rewrite, opaque, complete, unwind};
static uint16 at(unsigned addr){return low[addr]|(low[addr+1]<<8);}
uint8 cpu_read8(CpuState *cpu,uint8 bank,uint16 addr) {
    assert((bank&0x7f)==0 && addr>=0x8000);
    return rom_data[addr-0x8000];
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr) {
    return cpu_read8(cpu,bank,addr)|(cpu_read8(cpu,bank,addr+1)<<8);
}
bool sr_script_available(CpuState *cpu,unsigned depth){
    assert(depth>=2); admissions++;
    return !deny&&!cpu->m_flag&&!cpu->x_flag&&!cpu->emulation&&!cpu->_flag_D&&!cpu->D;
}
int sr_script_child(CpuState *cpu,uint32 target,uint32 site,uint32 jsr,uint16 entry_s,
                    uint32 outer_jsr,uint32 outer_target,uint32 suffix,uint16 base,unsigned inc) {
    assert(++children==1 && mode>=opaque);
    assert(site==0x808805 && jsr==site && target==0x808b40 && entry_s==0x234);
    assert(outer_target==0x808800 && outer_jsr==0x808200);
    assert(suffix==0x80880d && !base && inc==4);
    assert(cpu->S==0x1f9 && cpu->host_return_valid && cpu->X==0x9120 && cpu->Y==0x9120);
    assert(at(0x1fa)==0x8807 && at(0x1fc)==0x9020 && at(0x1fe)==0x8202);
    if (mode==unwind) return 7;
    if (mode==complete) {
        // The runtime completed the caller suffix using the live widths.
        // Generated code must not repeat PLX or re-enter the tail.
        cpu->x_flag=1; cpu->X=0x24; cpu->S=0x1ff; return -2;
    }
    cpu->A=0xcafe; cpu->X=0x7777; cpu->S+=2;
    return -1;
}
int sr_script_resume(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,uint32 jsr) {
    assert(++resumes==1 && mode==rewrite);
    assert(site==0x80880d && jsr==0x808200 && target==0x808b00 && entry_s==0x234);
    assert(cpu->S==0x1fd && cpu->X==0x9014 && cpu->Y==0x9100 && cpu->A==0x9010);
    assert(at(0x42)==1 && at(0x46)==0xffff && at(0x1fc)==0x9010);
    cpu->A=0x4321; cpu->S+=2;
    return -1;
}
int main(int argc,char **argv){
    assert(argc==2);
    FILE *f=fopen(argv[1],"rb");
    assert(f && fread(rom_data,1,sizeof rom_data,f)==sizeof rom_data);fclose(f);
    // Check every cursor, including all hash collisions and empty slots.
    mode=normal; deny=1; admissions=0;
    for(unsigned x=0;x<=0xffffu;++x) {
        CpuState cpu={0};cpu.PB=cpu.DB=0x80;cpu.ram=low;cpu.S=0x1ff;cpu.X=x;
        const int known=(x==0x9000 || x==0x9020 || (x>=0x9200 && x<=0x92b0 && !(x&15)));
        int before=admissions;
        assert(sr_try_script_call(&cpu,0x234,0x808200)==-2);
        assert(admissions-before==known && cpu.S==0x1ff && !cpu.host_return_valid);
    }
    deny=0;
    for(mode=normal;mode<=unwind;mode++){
        CpuState cpu={0};
        memset(low,0,sizeof low);low[0x46]=low[0x47]=0xff;
        low[0x40]=mode==rewrite;
        cpu.PB=0x80;cpu.DB=mode&1?0:0x80; cpu.ram=low;cpu.S=0x1ff;
        cpu.X=mode>=opaque?0x9020:0x9000;
        cpu.P=0x41;cpu._flag_C=cpu._flag_V=1;
        children=resumes=0;
        int rc=sr_try_script_call(&cpu,0x234,0x808200);
        assert(rc==(mode==unwind?7:-1));
        assert(children==(mode>=opaque) && resumes==(mode==rewrite));
        assert(at(0x1fa)==0x8807 && at(0x1fe)==0x8202);
        assert(at(0x42)==(mode<opaque));
        assert(at(0x46)==((mode==normal||mode==opaque)?0:0xffff));
        if(mode==unwind){assert(cpu.S==0x1f9);continue;}
        assert(cpu.S==0x1ff && cpu.host_return_valid);
        if(mode==complete){assert(cpu.x_flag && cpu.X==0x24);continue;}
        if(mode==rewrite){assert(cpu.A==0x4321 && cpu.X==0x9014);continue;}
        assert(cpu.A==(mode==opaque?0xcafe:0));
        assert(cpu.X==(mode==opaque?0x9024:0x9004));
        assert(cpu._flag_Z && !cpu._flag_N && cpu._flag_C && cpu._flag_V && cpu.P==0xc1);
        assert(g_sr_current_guest_block==0x808a02);
    }
    // One admission covers clean steps only. A consumed child or
    // declined root cannot authorize the next call.
    SrScriptBatch batch={0};CpuState loop={0};
    loop.PB=loop.DB=0x80;loop.ram=low;loop.S=0x1ff;children=0;
    admissions=deny=0;memset(low,0,sizeof low);mode=normal;
    for(int i=0;i<3;++i){loop.X=0x9000;assert(sr_try_script_batch(&loop,0x234,0x808200,&batch)==-1);}
    assert(admissions==1 && batch.owner==&loop);
    loop.X=0x9020;mode=opaque;
    assert(sr_try_script_batch(&loop,0x234,0x808200,&batch)==-1);
    assert(!batch.owner && admissions==1);
    loop.X=0x9000;deny=1;
    assert(sr_try_script_batch(&loop,0x234,0x808200,&batch)==-2);
    assert(!batch.owner && admissions==2);
    for(int k=0;k<10;k++){
        CpuState cpu={0},before;
        cpu.PB=cpu.DB=0x80;cpu.ram=low;cpu.S=0x1ff;cpu.X=0x9000;
        cpu.m_flag=k==0;cpu.x_flag=k==1;cpu.D=k==2;cpu._flag_D=k==3;cpu.emulation=k==4;
        if(k==5)cpu.X=0x9010;
        if(k==6)cpu.DB=0x7e;
        if(k==7)cpu.PB=1;
        deny=k==8;
        uint32 jsr=k==9?0x808204:0x808200;
        uint8 saved[sizeof low];
        memset(low,0x56,sizeof low);memcpy(saved,low,sizeof low);memcpy(&before,&cpu,sizeof cpu);
        assert(sr_try_script_call(&cpu,0x234,jsr)==-2);
        assert(!memcmp(&before,&cpu,sizeof cpu) && !memcmp(low,saved,sizeof low));
    }
    return 0;
}
`
	for name, data := range map[string][]byte{"script_calls.h": []byte(header), "fixture.c": []byte(src), "image.bin": image} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(dir, "fixture")
	flags := strings.Fields("-std=c11 -O2 -DSNESRECOMP_COMPACT_SHIPPING=1 -DSNESRECOMP_BLOCK_TRACE_MODE=2 -DSNESRECOMP_FAST_BUS=0 -I../../runtime/include")
	if out, err := exec.CommandContext(t.Context(), cc, append(flags, filepath.Join(dir, "fixture.c"), "-o", binary)...).CombinedOutput(); err != nil {
		t.Fatalf("C compile: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), binary, filepath.Join(dir, "image.bin")).CombinedOutput(); err != nil {
		t.Fatalf("generated execution: %v\n%s", err, out)
	}
}

#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/trace.h"
#include <stdio.h>
#include <string.h>
#include <stdlib.h>
uint32 g_sr_current_guest_block;
#include "selection.inc"
uint16 sr_bus_read16_fallback(CpuState *cpu, uint8 bank, uint16 address) {
    (void)cpu;
    (void)bank;
    (void)address;
    abort();
}
static unsigned seed = 77357;
static unsigned rnd(void) {
    seed = seed * 1664525u + 1013904223u;
    return seed >> 4;
}
static uint8 mem[0x2000];
static void put(unsigned offset, unsigned val) {
    mem[offset] = val;
    mem[offset + 1] = val >> 8;
}
static uint16 get(unsigned offset) { return mem[offset] | (mem[offset + 1] << 8); }
static uint16 load(CpuState *s, uint16 v) {
    s->_flag_Z = v == 0;
    s->_flag_N = v >> 15;
    s->P = (s->P & 0x7d) | (s->_flag_Z << 1) | (s->_flag_N << 7);
    return v;
}
static void cmp(CpuState *s, uint16 a, uint16 b) {
    s->_flag_N = (uint16)(a - b) >> 15;
    s->_flag_Z = a == b;
    s->_flag_C = a >= b;
}
static int ref(CpuState *s, const SrPrioritySelect *p) {
    s->X = load(s, get(p->cur_a));
    s->Y = load(s, get(s->X + p->link_a));
    cmp(s, s->Y, p->end_a);
    if (s->_flag_Z) {
        cpu_trace_block(s, p->empty_pc);
        s->X = load(s, get(p->cur_b));
        s->Y = load(s, get(s->X + p->link_b));
        cmp(s, s->Y, p->end_b);
        return s->_flag_Z ? 1 : 2;
    }
    cpu_trace_block(s, p->nonempty_pc);
    s->A = load(s, s->Y);
    s->X = load(s, get(p->cur_b));
    s->Y = load(s, get(s->X + p->link_b));
    cmp(s, s->Y, p->end_b);
    if (s->_flag_Z)
        return 3;
    cpu_trace_block(s, p->compare_pc);
    s->X = load(s, s->A);
    s->A = load(s, get(s->X + p->key_a));
    cmp(s, s->A, get(s->Y + p->key_b));
    return s->_flag_C ? 4 : 5;
}
int main(void) {
    unsigned counts[6] = {0};
    for (unsigned i = 0; i < 200000; ++i) {
        SrPrioritySelect p = {rnd() % 256,
                              rnd() % 256,
                              rnd() % 0x1fff,
                              256 + rnd() % 256,
                              rnd() % 256,
                              rnd() % 0x1fff,
                              rnd() % 256,
                              rnd() % 384,
                              1,
                              2,
                              3};
        CpuState s = {0};
        s.A = rnd();
        s.X = rnd();
        s.Y = rnd();
        s.S = rnd();
        s.PB = rnd();
        s.DB = rnd() & 0xbf;
        s.P = rnd();
        s._flag_C = rnd() & 1;
        s._flag_Z = rnd() & 1;
        s._flag_N = rnd() & 1;
        s._flag_V = rnd() & 1;
        s.ram = mem;
        unsigned x0 = 512 + (rnd() % 256), x1 = 1024 + (rnd() % 256), a = 1536 + rnd() % 256,
                 b = 2048 + rnd() % 256;
        put(p.cur_a, x0);
        put(p.cur_b, x1);
        put(x0 + p.link_a, a);
        put(x1 + p.link_b, b);
        unsigned key = rnd();
        put(a + p.key_a, key);
        put(b + p.key_b, i % 9 == 0 ? key : rnd());
        if (i % 6 < 2)
            p.end_a = a;
        if (i % 6 == 0 || i % 6 == 2)
            p.end_b = b;
        if (i % 7 == 0) {
            switch ((i / 7) % 10) {
            case 0:
                s.DB |= 64;
                break;
            case 1:
                s.x_flag = 1;
                break;
            case 2:
                s.m_flag = 1;
                break;
            case 3:
                s.D = 1;
                break;
            case 4:
                s.emulation = 1;
                break;
            case 5:
                s.ram = NULL;
                break;
            case 6:
                put(p.cur_a, 0x1fff - p.link_a);
                break;
            case 7:
                put(p.cur_b, 0xffff);
                break;
            case 8:
                put(x0 + p.link_a, 0xffff);
                p.end_b = 1;
                break;
            case 9:
                put(x1 + p.link_b, 0x1fff - p.key_b);
                p.end_a = 1;
                p.end_b = 1;
                break;
            }
        }
        CpuState expected = s;
        g_sr_current_guest_block = 99;
        int want = i % 7 ? ref(&expected, &p) : 0;
        unsigned last = g_sr_current_guest_block;
        g_sr_current_guest_block = 99;
        int got = sr_select_priority(&s, &p);
        if (got != want || last != g_sr_current_guest_block ||
            memcmp(&s, &expected, sizeof(s)) != 0) {
            fprintf(stderr, "case %u expected %d found %d\n", i, want, got);
            return 1;
        }
        ++counts[got];
    }
    for (int i = 0; i < 6; ++i) {
        if (!counts[i])
            return 1;
        printf("%d %u\n", i, counts[i]);
    }
    return 0;
}

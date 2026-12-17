/* Command-level implementation for the verified DSP-1 revision.
 * The only entry points are power-on and the latched byte/word boundaries.
 * State is the normal save-state representation. All timing below is chip
 * cycles added to the counter, never host cycles spent waiting. */
typedef SrUpd77c25State SrDsp1Chip;

static inline uint8_t sr_dsp1_flags(uint16_t value) {
    return sr_upd77c25_logical_flags(value, 0);
}

static inline void sr_dsp1_latch(SrDsp1Chip *s, uint16_t next, uint16_t data, unsigned clocks) {
    s->cycles += clocks;
    s->pc = next;
    s->dr = data;
    s->sr = (uint16_t)((s->sr | SR_UPD77C25_SR_RQM) & ~SR_UPD77C25_SR_DRS);
}

static inline void sr_dsp1_ready(SrDsp1Chip *s, unsigned clocks) {
    s->sr = SR_UPD77C25_SR_DRC;
    s->acc_b = 0xc0;
    sr_dsp1_latch(s, 4, 0x80, clocks + 3);
}

static inline void sr_dsp1_product(SrDsp1Chip *s, uint16_t k, uint16_t l) {
    s->k = k;
    s->l = l;
    s->product = sr_upd77c25_product(k, l);
}

/* The chip's data pointer increments only its low nibble. */
static inline unsigned sr_dsp1_index(unsigned address, int delta) {
    return (address & 0xf0u) | ((address + delta) & 15u);
}

static inline void sr_dsp1_return(SrDsp1Chip *s, uint16_t address) {
    s->sp &= 3;
    s->stack[s->sp] = address;
}

static inline void sr_dsp1_nested(SrDsp1Chip *s, uint16_t address) {
    s->stack[(s->sp + 1) & 3] = address;
}

static inline uint16_t sr_dsp1_asr(uint16_t v) {
    return (uint16_t)((v >> 1) | (v & 0x8000u));
}

/* The command group, bank and aliases come from the low six bits. Some
 * aliases leave a nonzero initial accumulator, including multiply-plus-one. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
static void sr_dsp1_begin_command(SrDsp1Chip *s) {
    const uint16_t word = s->dr;
    const unsigned op = word & 63;
    const unsigned group = op & 15;
    uint16_t masked = s->acc_b & word;
    s->flag_b = sr_dsp1_flags(masked);
    if (masked) {
        s->acc_a = word;
        s->acc_b = 0xc0;
        sr_dsp1_latch(s, 4, word, 4);
        return;
    }

    unsigned shift = 4, cost = 0;
    uint16_t next = 0;
    switch (group) {
    case 0: shift = 5; next = op & 16 ? 0x1b2 : 0x1ab; cost = 14 + ((op >> 4) & 1); break;
    case 1: case 5: next = 0x44b; cost = 15; break;
    case 2: next = 0x27b; cost = 13; s->dp = 0x3a; break;
    case 3: next = 0x4a5; cost = 15; break;
    case 4: shift = 5; next = op & 16 ? 0x200 : 0x1f3; cost = op & 16 ? 16 : 14;
        if (op & 16) s->dp = 0xf0;
        break;
    case 6: next = 0x3a4; cost = 14; s->dp = 0xbc; sr_dsp1_product(s, s->k, 1); break;
    case 7: case 15:
        shift = op & 16 ? 5 : 6;
        next = op & 16 ? 0x4eb : op & 32 ? 0x4ef : 0x4d4;
        cost = op & 16 ? 15 : op & 32 ? 16 : 786;
        break;
    case 8:
        shift = op & 16 ? 5 : 6;
        next = op & 16 ? 0x1e0 : op & 32 ? 0x1bc : 0x1cf;
        cost = op & 16 ? 14 : op & 32 ? 17 : 16;
        break;
    case 9: case 13: next = 0x48b; cost = 15; break;
    case 10: next = 0x360; cost = 14; s->dp = 9; break;
    case 11: next = 0x4c0; cost = 17; break;
    case 12: shift = 5; next = op & 16 ? 0x24f : 0x23e; cost = op & 16 ? 15 : 14; break;
    case 14: next = 0x419; cost = 13; break;
    }
    uint16_t a = (uint16_t)((int16_t)word >> shift);
    s->flag_a = sr_upd77c25_logical_flags(a, (word >> (shift - 1)) & 1);
    s->acc_a = a;
    s->acc_b = 0;
    s->sr = 0;
    switch (next) {
    case 0x44b: case 0x48b: case 0x4a5:
        s->rp = (0x32e - a) & 1023;
        if (next == 0x44b) s->dp = (uint8_t)kData[s->rp];
        break;
    case 0x4c0:
        s->rp = (0x32e + a) & 1023;
        s->dp = (uint8_t)kData[s->rp];
        s->acc_b = 0x32e;
        s->acc_a = 0;
        s->flag_a = SR_UPD77C25_FLAG_Z;
        break;
    case 0x4eb:
        s->rp = a & 1023;
        s->acc_a = sr_upd77c25_add(a, 1, 0, &s->flag_a);
        s->acc_b = 1024;
        break;
    case 0x4d4:
        for (unsigned i = 0; i < 256; i += 2) {
            s->ram[i] = 0x5555;
            s->ram[i + 1] = 0xaaaa;
        }
        s->dp = 0;
        s->acc_a = 255;
        s->acc_b = 0x5555;
        s->flag_a = (s->flag_a & SR_UPD77C25_FLAG_S1) | SR_UPD77C25_FLAG_C | SR_UPD77C25_FLAG_S0;
        s->flag_b = 0;
        break;
    }
    sr_dsp1_latch(s, next, word, cost);
}

/* RAM test. A save may resume between filling the RAM and checking it. */
static void sr_dsp1_ram_test(SrDsp1Chip *s) {
    uint16_t address = s->acc_a, pattern = s->acc_b;
    unsigned clocks = 1;
    for (;;) {
        do {
            s->dp = (uint8_t)address;
            pattern ^= 0xffffu;
            uint16_t diff = pattern ^ s->ram[s->dp];
            clocks += 3;
            if (diff) {
                unsigned steps = 0;
                do {
                    s->flag_b = sr_upd77c25_logical_flags(sr_dsp1_asr(diff), diff & 1);
                    diff = sr_dsp1_asr(diff);
                    ++steps;
                } while (!(s->flag_b & SR_UPD77C25_FLAG_C));
                s->tr = (uint16_t)(((pattern & 0x1000) | s->dp) + (steps - 1) * 0x1100);
                s->trb = 0x1100;
                s->acc_a = s->tr | 0xe000;
                s->acc_b = diff;
                s->flag_a = sr_dsp1_flags(s->acc_a);
                sr_dsp1_latch(s, 0, s->acc_a, clocks + 8 + 3 * steps);
                return;
            }
            address = sr_upd77c25_subtract(address, 1, 0, &s->flag_a);
            clocks += 2;
        } while (!(address & 0x8000));
        clocks += 2;
        s->trb = pattern;
        pattern ^= 0xffffu;
        if (!(pattern & 0x8000)) break;
        for (unsigned i = 0; i < 256; i += 2) {
            s->ram[i] = pattern;
            s->ram[i + 1] = (uint16_t)~pattern;
        }
        address = 255;
        clocks += 771;
    }
    s->flag_b = sr_dsp1_flags(pattern);
    s->acc_b = pattern;
    s->acc_a = address;
    sr_dsp1_latch(s, 0, 0, clocks + 2);
}

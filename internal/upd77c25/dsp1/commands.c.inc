/* Keep the general command switch's register saves and operand loads out
 * of the port front end, including after link-time optimization. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
static void RunOtherCommands(SrDsp1Chip *s) {
    uint16_t *r = s->ram;
    uint16_t x = s->dr, a = s->acc_a, b = s->acc_b;
    unsigned p = s->dp;
    unsigned clocks;
    uint16_t hi = (uint16_t)(s->product >> 16);
    switch (s->pc) {
    /* Multiply and reciprocal. */
    case 0x1ab:
        sr_dsp1_product(s, x, s->l);
        sr_dsp1_latch(s, 0x1ad, x, 2);
        return;
    case 0x1ad:
        sr_dsp1_product(s, s->k, x);
        s->acc_a = 0;
        s->flag_a = SR_UPD77C25_FLAG_Z;
        sr_dsp1_latch(s, 0, a | (s->product >> 16), 5);
        return;
    case 0x1b2:
        s->acc_a = x;
        sr_dsp1_latch(s, 0x1b4, x, 2);
        return;
    case 0x1b4: sr_dsp1_reciprocal_command(s); return;
    case 0x1b9: case 0x1fc:
        s->acc_b = 0;
        s->flag_b = SR_UPD77C25_FLAG_Z;
        sr_dsp1_latch(s, 0, b, 3);
        return;

    /* Distance, squared radius and range share the square products.
     * The low half and carry remain visible between input words. */
    case 0x1bc: case 0x1cf: case 0x1e0:
        sr_dsp1_product(s, x, x);
        s->acc_b = a;
        s->acc_a = sr_upd77c25_add(a, (uint16_t)(s->product >> (s->pc == 0x1bc ? 16 : 0)), 0, &s->flag_a);
        sr_dsp1_latch(s, s->pc + 4, x, 4);
        return;
    case 0x1c0:
        b = sr_upd77c25_add(b, (uint16_t)s->product, 0, &s->flag_b);
        sr_dsp1_product(s, x, x);
        s->acc_b = sr_upd77c25_add(b, (uint16_t)s->product, 0, &s->flag_b);
        sr_dsp1_latch(s, 0x1c4, x, 4);
        return;
    case 0x1c4: sr_dsp1_distance(s); return;
    case 0x1d3: case 0x1d7: case 0x1e4: case 0x1e8: case 0x1ec:
        b = sr_upd77c25_add(b, hi, !!(s->flag_a & SR_UPD77C25_FLAG_C), &s->flag_b);
        sr_dsp1_product(s, x, x);
        if (s->pc == 0x1ec) {
            s->acc_a = sr_upd77c25_subtract(a, (uint16_t)s->product, 0, &s->flag_a);
            s->acc_b = sr_upd77c25_subtract(b, s->product >> 16, !!(s->flag_a & SR_UPD77C25_FLAG_C), &s->flag_b);
            sr_dsp1_latch(s, 0, s->acc_b, 7);
        } else {
            s->acc_a = sr_upd77c25_add(a, (uint16_t)s->product, 0, &s->flag_a);
            if (s->pc == 0x1d7) {
                s->acc_b = sr_upd77c25_add(b, s->product >> 16, !!(s->flag_a & SR_UPD77C25_FLAG_C), &s->flag_b);
                sr_dsp1_latch(s, 0x1dd, s->acc_a, 6);
            } else {
                s->acc_b = b;
                sr_dsp1_latch(s, s->pc + 4, x, 4);
            }
        }
        return;
    case 0x1dd: case 0x24c: case 0x277: case 0x444: case 0x49f: case 0x4b9:
        if (s->pc == 0x444) {
            s->acc_b = 0;
            s->flag_b = SR_UPD77C25_FLAG_Z;
        }
        sr_dsp1_latch(s, 0, b, 3);
        return;

    /* Polar conversion. */
    case 0x1f3:
        clocks = 4;
        sr_dsp1_sincos(s, x, &clocks);
        sr_dsp1_return(s, 0x1f6);
        sr_dsp1_product(s, s->acc_b, s->l);
        s->acc_b = 0;
        s->flag_b = SR_UPD77C25_FLAG_Z;
        sr_dsp1_latch(s, 0x1f7, x, clocks);
        return;
    case 0x1f7:
        b |= sr_dsp1_mul(s->k, x);
        sr_dsp1_product(s, a, x);
        s->acc_b = s->product >> 16;
        s->flag_b = sr_dsp1_flags(s->acc_b);
        s->acc_a = 0;
        sr_dsp1_latch(s, 0x1fc, b, 5);
        return;

    /* Set up one of the attitude matrices and transform in either direction. */
    case 0x44b:
        s->tr = p;
        s->acc_b = sr_dsp1_asr(x);
        s->flag_b = sr_upd77c25_logical_flags(s->acc_b, x & 1);
        r[p] = s->acc_b;
        s->dp = (uint8_t)sr_dsp1_index(p, -1);
        sr_dsp1_latch(s, 0x44f, x, 4);
        return;
    case 0x44f:
        s->acc_a = x;
        r[sr_dsp1_index(p, -1)] = b;
        r[p ^ 0x10] = b;
        s->dp = (uint8_t)(sr_dsp1_index(p, 1) ^ 0x20);
        sr_dsp1_latch(s, 0x453, x, 4);
        return;
    case 0x453:
        clocks = 8;
        r[p] = x;
        p = (p ^ 0xd0) & 0xf0;
        r[p] = s->tr;
        s->dp = p;
        sr_dsp1_sincos(s, a, &clocks);
        sr_dsp1_return(s, 0x457);
        p = r[p] & 255;
        sr_dsp1_product(s, r[p | 0x40], s->acc_a);
        r[sr_dsp1_index(p, -1)] = sr_dsp1_mul(s->k, s->acc_b);
        s->dp = p;
        s->acc_b = 0;
        s->flag_b = SR_UPD77C25_FLAG_Z;
        sr_dsp1_latch(s, 0x45b, x, clocks);
        return;
    case 0x45b: sr_dsp1_attitude(s); return;
    case 0x48b: case 0x48f: case 0x492: case 0x49a:
    case 0x4a5: case 0x4a9: case 0x4ac: case 0x4b4:
        sr_dsp1_transform(s);
        return;

    /* Scalar product keeps the full low half until the final result. */
    case 0x4c0: case 0x4c4: case 0x4c8:
        sr_dsp1_product(s, r[p | 0x40], x);
        if (s->pc == 0x4c0) b = a;
        s->acc_a = sr_upd77c25_add(a, (uint16_t)s->product, 0, &s->flag_a);
        s->acc_b = sr_upd77c25_add(b, s->product >> 16, !!(s->flag_a & SR_UPD77C25_FLAG_C), &s->flag_b);
        if (s->pc == 0x4c8) {
            sr_dsp1_latch(s, 0, s->acc_b, 6);
        } else {
            s->dp = (uint8_t)sr_dsp1_index(p, -1);
            sr_dsp1_latch(s, s->pc + 4, x, 4);
        }
        return;

    /* 2-D and 3-D rotations. Apply one pair of axes at a time, with
     * the signed product rounded before each sum or difference. */
    case 0x23e: case 0x24f:
        s->acc_a = x;
        s->dp = s->pc == 0x23e ? 0x40 : 0x42;
        sr_dsp1_latch(s, s->pc + 3, x, 3);
        return;
    case 0x241:
        clocks = 7;
        r[p] = x;
        sr_dsp1_sincos(s, a, &clocks);
        sr_dsp1_return(s, 0x244);
        s->tr = s->acc_a;
        sr_dsp1_product(s, r[s->dp | 0x40], s->acc_b);
        s->flag_a = SR_UPD77C25_FLAG_Z;
        s->acc_a = sr_upd77c25_add(0, sr_dsp1_mul(s->k, s->tr), 0, &s->flag_a);
        s->acc_b = 0;
        s->flag_b = SR_UPD77C25_FLAG_Z;
        sr_dsp1_latch(s, 0x248, x, clocks);
        return;
    case 0x248:
        b = sr_upd77c25_subtract(b, hi, 0, &s->flag_b);
        s->acc_a = sr_upd77c25_add(a, sr_dsp1_mul(x, s->l), 0, &s->flag_a);
        sr_dsp1_product(s, x, s->tr);
        s->acc_b = sr_upd77c25_add(b, s->product >> 16, 0, &s->flag_b);
        sr_dsp1_latch(s, 0x24c, s->acc_a, 4);
        return;
    case 0x252: case 0x254: case 0x256:
        r[p] = x;
        s->dp = s->pc == 0x254 ? p & 0xf0 : sr_dsp1_index(p, 1);
        sr_dsp1_latch(s, s->pc + 2, x, 2);
        return;
    case 0x258: {
        clocks = 14;
        r[p] = x;
        sr_dsp1_sincos(s, a, &clocks);
        p = s->dp;
        uint16_t c = s->acc_a, sn = s->acc_b;
        uint16_t y = r[p + 1];
        uint16_t vx = sr_dsp1_mul(r[p | 0x40], c);
        uint16_t vy = sr_dsp1_mul(r[p], sn);
        r[p] = (uint16_t)(vx + sr_dsp1_mul(y, sn));
        r[p + 1] = (uint16_t)(sr_dsp1_mul(y, c) - vy);
        sr_dsp1_sincos(s, r[p + 2], &clocks);
        sr_dsp1_return(s, 0x264);
        s->trb = s->acc_b;
        sr_dsp1_product(s, r[p | 0x40], s->acc_a);
        s->acc_a = s->acc_b = 0;
        s->flag_a = s->flag_b = SR_UPD77C25_FLAG_Z;
        sr_dsp1_latch(s, 0x266, x, clocks);
        return;
    }
    case 0x266: {
        clocks = 15;
        uint16_t old = r[p];
        r[p] = (uint16_t)(a + hi - sr_dsp1_mul(x, s->trb));
        r[sr_dsp1_index(p, 2)] = (uint16_t)(b + sr_dsp1_mul(x, s->l) + sr_dsp1_mul(old, s->trb));
        sr_dsp1_sincos(s, r[sr_dsp1_index(p, 3)], &clocks);
        sr_dsp1_return(s, 0x26f);
        p = s->dp;
        s->trb = s->acc_b;
        uint16_t y = sr_dsp1_mul(r[(p + 1) | 0x40], s->acc_a);
        uint16_t z = r[p + 2], cos_x = s->acc_a;
        s->flag_a = s->flag_b = SR_UPD77C25_FLAG_Z;
        s->acc_a = sr_upd77c25_add(y, sr_dsp1_mul(z, s->trb), 0, &s->flag_a);
        s->acc_b = sr_upd77c25_add(0, sr_dsp1_mul(z, cos_x), 0, &s->flag_b);
        sr_dsp1_product(s, r[p + 1], s->trb);
        s->dp = p + 1;
        sr_dsp1_latch(s, 0x275, r[p], clocks);
        return;
    }
    case 0x275:
        s->acc_b = sr_upd77c25_subtract(b, hi, 0, &s->flag_b);
        sr_dsp1_latch(s, 0x277, a, 2);
        return;

    /* Camera inputs and the staged horizon and center outputs. */
    case 0x27b: case 0x27d:
        r[p] = x;
        s->dp ^= s->pc == 0x27b ? 0x10 : 0x30;
        sr_dsp1_latch(s, s->pc + 2, x, 2);
        return;
    case 0x27f:
        r[p] = x;
        s->dp = 0xcf;
        sr_dsp1_latch(s, 0x282, x, 3);
        return;
    case 0x282: case 0x285:
        r[p] = x;
        r[p ^ 0x80] = a;
        if (s->pc == 0x282) {
            s->dp = (uint8_t)sr_dsp1_index(p, -1);
            sr_dsp1_latch(s, 0x285, x, 3);
        } else {
            s->acc_b = 0x7f;
            s->dp = (uint8_t)(sr_dsp1_index(p, 1) ^ 0xb0);
            sr_dsp1_latch(s, 0x289, x, 4);
        }
        return;
    case 0x289: sr_dsp1_azimuth(s); return;
    case 0x28d: sr_dsp1_camera(s); return;
    case 0x34c: {
        uint16_t scale = sr_dsp1_mul(a, r[0xc9]);
        sr_dsp1_product(s, r[0x6f], scale);
        s->flag_a = sr_dsp1_flags((uint16_t)(s->product >> 16));
        s->acc_a = sr_upd77c25_add(s->product >> 16, r[0xba], 0, &s->flag_a);
        sr_dsp1_product(s, r[0x7f], scale);
        s->dp = 0xb9;
        sr_dsp1_latch(s, 0x356, s->tr, 10);
        return;
    }
    case 0x356:
        r[p] = a;
        s->flag_a = SR_UPD77C25_FLAG_Z;
        a = sr_upd77c25_subtract(0, hi, 0, &s->flag_a);
        s->acc_a = sr_upd77c25_add(a, r[sr_dsp1_index(p, 1) ^ 0x10], 0, &s->flag_a);
        s->dp ^= 0x10;
        sr_dsp1_latch(s, 0x35b, s->ram[p], 5);
        return;
    case 0x35b:
        r[p] = a;
        sr_dsp1_latch(s, 0, a, 4);
        return;

    case 0x360:
        r[p] = x;
        r[0x46] = a;
        s->acc_a = 0;
        sr_dsp1_raster(s, 4);
        return;
    case 0x386:
        s->flag_b = SR_UPD77C25_FLAG_Z;
        s->acc_b = 0;
        s->acc_a |= hi;
        s->flag_a = sr_dsp1_flags(s->acc_a);
        sr_dsp1_product(s, r[p | 0x40], r[p]);
        sr_dsp1_latch(s, 0x389, b, 3);
        return;
    case 0x389:
        s->acc_a = 0;
        s->flag_a = SR_UPD77C25_FLAG_Z;
        s->acc_b |= hi;
        s->flag_b = sr_dsp1_flags(s->acc_b);
        sr_dsp1_latch(s, 0x38c, a, 3);
        return;
    case 0x38c: sr_dsp1_latch(s, 0x38e, b, 2); return;
    case 0x38e:
        s->acc_b ^= x;
        s->flag_b = sr_dsp1_flags(s->acc_b);
        if (s->acc_b) sr_dsp1_ready(s, 4);
        else sr_dsp1_raster(s, 3);
        return;
    case 0x398:
        s->acc_a = 0;
        s->flag_a = SR_UPD77C25_FLAG_Z;
        s->acc_b = 0;
        s->flag_b = SR_UPD77C25_FLAG_Z;
        s->sr = 0;
        sr_dsp1_product(s, r[p | 0x40], r[p]);
        sr_dsp1_raster(s, 9);
        return;
    case 0x419:
        s->dp = 8;
        sr_dsp1_product(s, 0x80, x);
        sr_dsp1_latch(s, 0x41d, x, 4);
        return;
    case 0x41d: sr_dsp1_target(s); return;

    /* Gyroscope parameters and outputs. */
    case 0x200: case 0x202: case 0x204: case 0x206:
        r[p] = x;
        if (s->pc == 0x200) s->dp ^= 0x10;
        if (s->pc == 0x202) {
            s->acc_a |= x;
            s->flag_a = sr_dsp1_flags(s->acc_a);
            s->dp ^= 0x30;
        }
        if (s->pc >= 0x204)
            s->dp = (uint8_t)(sr_dsp1_index(p, 1) ^ (s->pc == 0x204 ? 0x90 : 0));
        sr_dsp1_latch(s, s->pc + 2, x, 2);
        return;
    case 0x208: sr_dsp1_gyro(s); return;
    case 0x234:
        s->acc_a = sr_upd77c25_add(a, x, 0, &s->flag_a);
        p = (p & 0xf0) ^ 0xf0;
        s->dp = p ^ 0x10;
        sr_dsp1_latch(s, 0x237, r[p], 3);
        return;
    case 0x237:
        s->dp ^= 0x30;
        s->acc_a = sr_upd77c25_add(a, r[s->dp], 0, &s->flag_a);
        r[s->dp] = s->acc_a;
        sr_dsp1_latch(s, 0x23b, r[p], 4);
        return;
    case 0x23b: sr_dsp1_latch(s, 0, a, 3); return;

    /* Diagnostics, revision and table readout. */
    case 0x4d4: sr_dsp1_ram_test(s); return;
    case 0x4eb:
        s->acc_b = sr_upd77c25_subtract(b, 1, 0, &s->flag_b);
        sr_dsp1_latch(s, s->acc_b ? 0x4eb : 0, kData[s->rp & 1023], 4);
        if (s->acc_b) {
            s->rp = a & 1023;
            s->acc_a = sr_upd77c25_add(a, 1, 0, &s->flag_a);
        }
        return;
    case 0x4ef: sr_dsp1_latch(s, 0, 0x100, 3); return;
    default: s->stalled = 1; return;
    }
}

/* A partial host transfer leaves RQM set. Test it before decoding the PC
 * or fetching any command operands. Direct $06 submission and ordinary
 * port accesses reach the same projection and the same output waits. */
#ifdef SNESRECOMP_HOT_DSP1_COMMAND
SNESRECOMP_HOT_DSP1_COMMAND(Run)
#endif
static void Run(SrDsp1Chip *s) {
    if (s->sr & SR_UPD77C25_SR_RQM) return;
    if (s->pc == 0x3ac) {
        NativePhase3ac(s);
        return;
    }
    switch (s->pc) {
    case 0: sr_dsp1_ready(s, 1); return;
    case 4: sr_dsp1_begin_command(s); return;
    case 0x3a4: case 0x3a8: {
        /* Store X and Y as split signed coordinates. */
        const uint16_t x = s->dr;
        const unsigned p = s->dp;
        sr_dsp1_product(s, x, s->l);
        s->ram[p] = x;
        s->ram[p ^ 0x80] = (uint16_t)(s->acc_a | (s->product >> 16));
        s->dp ^= s->pc == 0x3a4 ? 0x10 : 0x30;
        s->flag_a = SR_UPD77C25_FLAG_Z;
        s->acc_a = 0;
        sr_dsp1_latch(s, s->pc + 4, x, 4);
        return;
    }
    case 0x414: {
        const unsigned p = s->dp;
        s->dp = (uint8_t)sr_dsp1_index(p, -1);
        sr_dsp1_latch(s, 0x416, s->ram[p], 2);
        return;
    }
    case 0x416: sr_dsp1_latch(s, 0, s->ram[s->dp], 3); return;
    default: RunOtherCommands(s); return;
    }
}

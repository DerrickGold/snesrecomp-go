/* Every DSP-1 command and alias. Compare the standalone program to the
 * interpreter and use the device's independent, whole-state lockstep check
 * after every data access. Status polls do not advance either device. */
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include "snes/dsp1.h"
#include "snesrecomp/dsp1_program.h"

extern const SrDsp1Program g_sr_dsp1_program;
static Dsp1 *checked, *native;
static unsigned op, round_no, pc, latch, seen[2048], bytes[256];
static uint64_t accesses, resumes;

static void require(int ok, const char *message) {
    if (ok) return;
    fprintf(stderr, "round %u command %02x wait %03x after %llu checks: %s\n",
            round_no, op, pc, (unsigned long long)accesses, message);
    exit(1);
}

static void observe(SrUpd77c25State *s) {
    /* A reset starts with RQM clear. All subsequent nonstalled
     * transfers in this run originate at a verified host wait. */
    require(!(s->sr & SR_UPD77C25_SR_RQM), "redispatched a partial word");
    ++resumes;
    g_sr_dsp1_program.run(s);
    pc = s->pc;
    latch = s->dr;
    require(pc < 2048 && (s->sr & SR_UPD77C25_SR_RQM), "missing wait");
    seen[pc] = 1;
}

static void check(void) {
    require(!dsp1_diverged(checked) && !dsp1_stalled(checked) && !dsp1_stalled(native),
            "state mismatch or stall");
    require(dsp1_checked_accesses(checked) == ++accesses, "missed lockstep comparison");
    require(dsp1_cycle_count(checked) == dsp1_cycle_count(native), "cycle mismatch");
    require(dsp1_read(checked, true) == dsp1_read(native, true), "status mismatch");
}

static void send(unsigned x) {
    dsp1_write(checked, false, (uint8_t)x);
    dsp1_write(native, false, (uint8_t)x);
    check();
}

static void word(unsigned x) {
    send(x);
    send(x >> 8);
}

static void results(unsigned count) {
    for (unsigned i = 0; i < count * 2; ++i) {
        require(dsp1_read(checked, false) == dsp1_read(native, false), "output mismatch");
        check();
    }
}

static uint16_t operand(unsigned i) {
    static const uint16_t edges[] = {0, 1, 0xffff, 0x7fff, 0x8000, 0x8001, 0x4000, 0xc000};
    static uint32_t seed = 0x3571;
    if (round_no < 8) return edges[(round_no + i) & 7];
    seed ^= seed << 13;
    seed ^= seed >> 17;
    seed ^= seed << 5;
    return (uint16_t)seed;
}

static void command(unsigned code) {
    /* Input and result lengths in 16-bit words. The upper groups change
     * the operation for 0, 4, 7, 8, C and F. Raster is a stream. */
    static const unsigned in[16]  = {2,4,7,3,2,4,3,1,3,3,1,3,3,3,2,1};
    static const unsigned out[16] = {1,0,4,3,2,0,3,1,2,3,0,1,2,3,2,1};
    op = code;
    require(pc == 4, "not at command port");
    send(op);
    bytes[op] = 1;
    if (op < 64) {
        unsigned group = op & 15, n = in[group], m = out[group];
        if (op & 16) {
            switch (group) {
            case 0: m = 2; break;
            case 4: case 12: n = 6; m = 3; break;
            case 7: case 15: m = 1024; break;
            case 8: n = 4; m = 1; break;
            }
        }
        if (op == 0x28) m = 1;
        for (unsigned i = 0; i < n; ++i) word(operand(i));
        results(m);
        if (op == 0x0a) {
            results(4 * 224 + 3);
            require(pc == 0x38e, "lost raster stream");
            word(latch ^ 1); /* End stream by replacing the fourth word. */
        } else if (group == 10) {
            results(224);
            require(pc == 0x398, "lost alternate raster stream");
            dsp1_reset(checked);
            dsp1_reset(native);
            check();
        }
    }
    require(pc == 4, "wrong command length or return");
}

/* Sweep a full word through angles, reciprocal, distance, rotation,
 * camera, projection, target and gyro. Vary the other inputs as well. */
static void sweep(void) {
    for (round_no = 0; round_no < 65536; ++round_no) {
        unsigned i = round_no;
        op = 0x04; send(op); word(i); word(0x7fff); results(2);
        op = 0x10; send(op); word(i); word((i * 13) ^ 0x8000); results(2);
        op = 0x28; send(op); word(i); word(~i); word(i * 23); results(1);
        op = 0x0c; send(op); word(i); word(i ^ 0x8000); word(0xffff); results(2);
        op = 0x02; send(op);
        word(i * 7); word(~i); word(i * 3); word(i * 5); word(i * 13);
        word(i * 23); word(i); results(4);
        op = 0x06; send(op); word(i); word(~i); word(i * 27); results(3);
        op = 0x0e; send(op); word(i); word(i * 29); results(2);
        op = 0x14; send(op); word(i); word(i * 3); word(i * 5);
        word(i * 7); word(i * 9); word(i * 11); results(3);
        require(pc == 4, "return to command port");
    }
    /* Mix reads, writes and resets without respecting word boundaries. */
    for (unsigned k = 0; k < 200000; ++k) {
        uint16_t event = operand(k);
        if ((event & 63) == 0) {
            dsp1_reset(checked);
            dsp1_reset(native);
            check();
        } else if (event & 1) send(event >> 3);
        else {
            require(dsp1_read(checked,false) == dsp1_read(native,false), "mixed read");
            check();
        }
    }
}

int main(int argc, char **argv) {
    uint8_t image[8192];
    FILE *f = argc == 2 ? fopen(argv[1], "rb") : NULL;
    if (!f || fread(image, 1, sizeof image, f) != sizeof image || fgetc(f) != EOF) return 1;
    fclose(f);
    SrDsp1Program observed = g_sr_dsp1_program;
    observed.run = observe;
    checked = dsp1_create_translated(&g_sr_dsp1_program, image, sizeof image, SR_DSP1_FIRMWARE_LITTLE_ENDIAN);
    native = dsp1_create_translated(&observed, NULL, 0, SR_DSP1_FIRMWARE_LITTLE_ENDIAN);
    require(checked && native, "device creation");
    check();
    for (round_no = 0; round_no < 128; ++round_no) {
        for (unsigned code = 0; code < 256; ++code) {
            /* Camera data and matrix banks must survive adjacent commands. */
            unsigned g = code & 15;
            if (code < 64 && (g == 6 || g == 10 || g == 14)) command(2);
            if (code < 64 && (g == 3 || g == 9 || g == 11 || g == 13)) command((code & 48) | 1);
            command(code);
        }
    }
    sweep();
    unsigned waits = 0;
    for (unsigned i = 0; i < 2048; ++i) waits += seen[i];
    for (unsigned i = 0; i < 256; ++i) require(bytes[i], "missing command byte");
    require(waits == 85, "incomplete wait coverage");
    require(resumes < accesses, "no partial words skipped");
    printf("256 command bytes, %u waits, %llu checks, %llu cycles, %llu native runs\n", waits,
           (unsigned long long)accesses, (unsigned long long)dsp1_cycle_count(checked),
           (unsigned long long)resumes);
    dsp1_free(native);
    dsp1_free(checked);
    return 0;
}

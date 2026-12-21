#ifndef SNESRECOMP_APU_PACKETS_H
#define SNESRECOMP_APU_PACKETS_H

#include <stdbool.h>
#include <stdint.h>

enum { SR_APU_PACKET_WORDS = 32, SR_APU_PACKET_PHASE_BITS = 51 };
#define SR_APU_PACKET_PHASE_UNIT (UINT64_C(1) << SR_APU_PACKET_PHASE_BITS)

/* A port access takes 16/7 SPC cycles. As with packet timing, the
 * first addition rounds to the binary64 grid between 2 and 4. Later
 * additions on this grid are exact. Bit i adds a cycle to read i. */
typedef struct SrApuPollPlan {
    uint64_t first, step;
    uint32_t long_polls;
} SrApuPollPlan;

static inline SrApuPollPlan sr_apu_poll_plan(double fraction, double step) {
    const uint64_t unit = SR_APU_PACKET_PHASE_UNIT;
    const uint64_t first = (uint64_t)((fraction + step) * unit);
    const uint64_t increment = (uint64_t)(step * unit);
    uint32_t bits = (uint32_t)(first >> SR_APU_PACKET_PHASE_BITS) - 2u;
    uint64_t phase = first & (unit - 1u);
    for (unsigned i = 1; i < 32; ++i) {
        phase += increment - 2u * unit;
        bits |= (uint32_t)(phase >> SR_APU_PACKET_PHASE_BITS) << i;
        phase &= unit - 1u;
    }
    SrApuPollPlan plan = {first, increment, bits};
    return plan;
}

static inline uint64_t sr_apu_poll_time(SrApuPollPlan plan, unsigned count) {
    return plan.first + (count - 1u) * plan.step;
}

/* Both formats wait for port 0 to echo its current token. A word writes
 * ports 2/1 then increments port 0 on a second bus beat. An IPL byte writes
 * port 1 and the incremented token at port 0 on the same bus beat. */
typedef enum SrApuPacketFormat {
    SR_APU_PACKET_WORD,
    SR_APU_PACKET_IPL_BYTE,
} SrApuPacketFormat;
typedef struct SrApuPacketRequest {
    uint64_t sample_clock, port_clock, last_target[3];
    uint64_t phase_after_first, phase_step;
    uint32_t first_cycles, dsp_slot, count, token;
    uint32_t valid_mask, last_values, minimum_dwell, maximum_lead;
    SrApuPacketFormat format;
    uint16_t words[SR_APU_PACKET_WORDS];
} SrApuPacketRequest;

typedef struct SrApuPacketTiming {
    uint64_t target[3];
    uint32_t data_cycle, token_cycle, polls;
} SrApuPacketTiming;

typedef struct SrApuPacketReply {
    uint64_t phase;
    uint32_t count, tail_polls, elapsed_cycles, last_reply;
    SrApuPacketTiming packets[SR_APU_PACKET_WORDS];
} SrApuPacketReply;

static inline uint64_t sr_apu_port_deadline(uint64_t sample, uint64_t clock,
                                           uint64_t previous, bool hold,
                                           uint32_t dwell, uint32_t lead) {
    const uint64_t target = clock > sample ? clock : sample;
    if (!hold || target >= previous + dwell) return target;
    const uint64_t floor = previous + dwell;
    const uint64_t ceiling = sample + lead;
    return floor < ceiling ? floor : ceiling;
}

/* A live acknowledgement may require a cross-processor fence. If both
 * answers schedule the same sample, keep queuing writes in order without
 * waiting for the remote processor. This never acknowledges a port. */
static inline uint64_t sr_apu_port_deadline_with_ack(
        uint64_t sample, uint64_t clock, uint64_t previous, bool hold,
        uint32_t dwell, uint32_t lead, uint8_t port,
        bool (*acknowledged)(uint8_t)) {
    const uint64_t target = sr_apu_port_deadline(sample, clock, previous, hold, dwell, lead);
    const uint64_t immediate = clock > sample ? clock : sample;
    if (target != immediate && acknowledged && acknowledged(port)) return immediate;
    return target;
}

#endif

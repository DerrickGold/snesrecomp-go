#ifndef SNESRECOMP_APU_PACKETS_H
#define SNESRECOMP_APU_PACKETS_H

#include <stdbool.h>
#include <stdint.h>

enum { SR_APU_PACKET_WORDS = 32, SR_APU_PACKET_PHASE_BITS = 51 };
#define SR_APU_PACKET_PHASE_UNIT (UINT64_C(1) << SR_APU_PACKET_PHASE_BITS)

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

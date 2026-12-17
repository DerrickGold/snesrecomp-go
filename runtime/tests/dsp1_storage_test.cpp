// Include the device to check actual storage identity without a public test API.
#define SNESRECOMP_DSP1_FAST_STORAGE
#define SNESRECOMP_FAST_BUS_DSP1_WORDS 1
#include "../src/snes/dsp1_unit.cpp"

#define CHECK(expr) do { if (!(expr)) { \
  std::fprintf(stderr, "DSP-1 storage line %d: %s\n", __LINE__, #expr); return 1; \
} } while (0)

// Load a test word into DR and park until the host requests the high byte.
static unsigned resumes;
static bool forceStall;
static void offerWord(SrUpd77c25State* s) {
  ++resumes;
  s->stalled = forceStall;
  if (s->pc != 0) return;
  s->dr = 0x1234;
  s->sr = SR_UPD77C25_SR_RQM;
  s->pc = 1;
  ++s->cycles;
}

// A resume observes both DR and SR, so skipping a required intermediate
// transfer changes the result even if the last byte is written correctly.
static void exchange(SrUpd77c25State* s) {
  s->ram[s->dp++] = s->dr;
  s->acc_a ^= s->sr;
  s->dr += 0x5a27u;
  s->sr |= SR_UPD77C25_SR_RQM;
  s->cycles += 13;
}

static int comparePairs() {
  CHECK(g_dsp1_ops.read_word && g_dsp1_ops.write_word);
  const SrDsp1Program program = {sizeof(SrDsp1Program), exchange, nullptr};
  for (unsigned flags = 0; flags < 32; ++flags) {
    for (unsigned op = 0; op < 4; ++op) {
      const bool status = op & 1;
      Dsp1 serial, pair;
      serial.native = pair.native = &program;
      serial.native_wait = pair.native_wait = flags & 16;
      serial.state.stalled = (flags >> 3) & 1;
      serial.state.sr = 0x21ab | (flags & 1 ? SR_UPD77C25_SR_RQM : 0) |
                        (flags & 2 ? SR_UPD77C25_SR_DRS : 0) |
                        (flags & 4 ? SR_UPD77C25_SR_DRC : 0);
      serial.state.dr = 0x57c1;
      serial.state.cycles = UINT64_MAX - 17;
      std::memcpy(&pair.state, &serial.state, sizeof pair.state);
      if (op & 2) {
        dsp1_write(&serial, status, 0x29);
        dsp1_write(&serial, status, 0xab);
        g_dsp1_ops.write_word(&pair, status, 0xab29);
      } else {
        const uint16_t low = dsp1_read(&serial, status);
        const uint16_t high = dsp1_read(&serial, status);
        CHECK(g_dsp1_ops.read_word(&pair, status) == (low | (high << 8)));
      }
      CHECK(pair.native_wait == serial.native_wait);
      CHECK(!std::memcmp(&pair.state, &serial.state, sizeof pair.state));
    }
  }
  return 0;
}

int main() {
  CHECK(!comparePairs());
  const SrDsp1Program program = {sizeof(SrDsp1Program), offerWord, nullptr};
  constexpr auto layout = SR_DSP1_FIRMWARE_LITTLE_ENDIAN;
  const auto create = [&] { return dsp1_create_translated(&program, nullptr, 0, layout); };
  // The interpreter loops back to offerWord after each completed transfer.
  const uint32_t words[] = {0xc00000u | (0x1234u << 6) | 6u, 0x800000u | (0xbeu << 13) | 4u,
                            0x800000u | (0x100u << 13)};
  const SrDsp1Program repeated = {sizeof(SrDsp1Program), [](SrUpd77c25State* s) {
    if (s->pc == 1) {
      s->cycles += 2;  // JRQM falls through, JMP to zero
      s->pc = 0;
    }
    offerWord(s);
  }, nullptr};
  uint8_t image[SR_DSP1_FIRMWARE_BYTE_COUNT]{};
  for (unsigned i = 0; i < 9; ++i) image[i] = uint8_t(words[i / 3] >> (8 * (i % 3)));
  Dsp1* checked = dsp1_create_translated(&repeated, image, sizeof image, layout);
  CHECK(checked && !nativeOwner && !dsp1_diverged(checked));
  CHECK(dsp1_checked_accesses(checked) == 1);
  CHECK(g_dsp1_ops.read_word(checked, false) == 0x1234);
  CHECK(dsp1_checked_accesses(checked) == 3 && !dsp1_diverged(checked));
  g_dsp1_ops.write_word(checked, false, 0xa935);
  CHECK(dsp1_checked_accesses(checked) == 5 && !dsp1_diverged(checked));

  Dsp1* first = create();
  CHECK(first && static_cast<void*>(first) == nativeStorage && first == nativeOwner);
  resumes = 0;
  CHECK(dsp1_read(first, false) == 0x34);
  CHECK(!resumes && dsp1_read(first, true) == 0x90);
  CHECK(dsp1_read(first, false) == 0x12 && resumes == 1);
  dsp1_reset(first);
  resumes = 0;
  dsp1_write(first, false, 0x56);
  CHECK(!resumes && first->state.dr == 0x1256 && dsp1_read(first, true) == 0x90);
  dsp1_write(first, false, 0x78);
  CHECK(resumes == 1 && first->state.dr == 0x7856);
  // RQM in an unverified snapshot or stalled program does not prove a wait.
  dsp1_reset(first);
  struct Snapshot : SaveLoadInfo {
    uint8_t bytes[sizeof(SrUpd77c25State)];
    size_t offset;
  } snapshot{};
  snapshot.func = [](SaveLoadInfo* info, void* bytes, size_t size) {
    auto* file = static_cast<Snapshot*>(info);
    if (size > sizeof(file->bytes) - file->offset) { info->failed = true; return; }
    uint8_t* at = file->bytes + file->offset;
    if (info->saving) std::memcpy(at, bytes, size);
    else std::memcpy(bytes, at, size);
    file->offset += size;
  };
  snapshot.saving = true;
  dsp1_saveload(first, &snapshot);
  CHECK(!snapshot.failed);
  snapshot.saving = false;
  snapshot.offset = 0;
  dsp1_saveload(first, &snapshot);
  CHECK(!snapshot.failed);
  resumes = 0;
  CHECK(dsp1_read(first, false) == 0x34 && resumes == 1);
  forceStall = true;
  dsp1_reset(first);
  forceStall = false;
  resumes = 0;
  dsp1_write(first, false, 0x99);
  CHECK(resumes == 1);
  dsp1_reset(first);
  first->state.sr |= SR_UPD77C25_SR_DRC;
  resumes = 0;
  CHECK(dsp1_read(first, false) == 0x34 && resumes == 1);
  Dsp1* extra = create();
  CHECK(extra && extra != first && nativeOwner == first);
  CHECK(dsp1_read(extra, false) == 0x34);
  first->state.cycles = 999;
  first->state.ram[0] = 0x9876;
  dsp1_free(first);
  CHECK(!nativeOwner);
  dsp1_free(nullptr);

  Dsp1* replacement = create();
  CHECK(replacement && static_cast<void*>(replacement) == nativeStorage);
  CHECK(dsp1_cycle_count(replacement) == 1 && !replacement->state.ram[0]);
  CHECK(dsp1_read(replacement, true) == 0x80 && dsp1_read(extra, true) == 0x90);
  CHECK(dsp1_read(checked, false) == 0x34 && !dsp1_diverged(checked));
  CHECK(dsp1_checked_accesses(checked) == 6);
  dsp1_free(checked);
  dsp1_free(extra);
  CHECK(nativeOwner == replacement && dsp1_read(replacement, false) == 0x34);
  dsp1_free(replacement);
  CHECK(!nativeOwner);
  return 0;
}

# Experimental IR optimization before packing

The optional `--experimental-compact-nz` requires `--compact-code`.
It shares surviving N/Z updates in compact helpers and packed handlers.
An adjacent accumulator write can join the update only for the same value
and live M width. Explicit-width writes keep their original semantics.
Normal template identities and operand records stay stable. The portable
fallback uses non-inlined helpers. Platforms may define
`SNESRECOMP_COMPACT_NZ_ATTRIBUTES(name)` for placement. This experiment is
off by default. Run `go test ./internal/codegen -run CompactNZ` to check
both native and packed output.

`--compact-code -ftuned-ir` applies the existing proven register-width
writes, direct WRAM specialization, and register-only sequence fusion to the IR
before native/packed emission. The legacy `--experimental-native-hotpaths` retains
its native-only behavior. Neither new option is a compact-code default.

`--compact-code --experimental-dsp1-projection-ir` recognizes guarded DSP-1 `$06`
input transactions in typed IR. It replaces the command-byte and three input-word
transfers with one transaction operation. Native emission and packed handlers use
the same operation; no final-C fingerprint or game-PC list is used. Fixed DB-relative
reads of `$6000` and `$7000` use the guarded result API.

The pipeline preserves block entries and branch targets when lowering
the decoded CFG. It recognizes DSP transactions before register tuning,
which treats each transaction as a barrier. With
[composed IR](#reusing-intermediate-results) enabled, specialization and
N/Z liveness precede fusion. The earlier tuning policy fuses first and
then removes overwritten N/Z writes. Use the same flags in graph discovery
and final regeneration so sharing and placement see the same policy.

In the shared N/Z template pass
(`--experimental-compact-nz`), the compiler can also specialize its payload.
This requires `SNESRECOMP_FAST_BUS > 1`, `SNESRECOMP_COMPACT_SHIPPING` and
a successful runtime guard. The IR proves three word outputs in order, no
observable intermediate access, and no changes that can enlarge the index.
For D = 0 and X < $1F00 the largest allowed direct word ends at $1FFF.
On a failed guard, execute the original bus transfers in order. Keep the
first-pass record keys, operand layouts and entry addresses unchanged.

This moves semantic transforms ahead of packing. Target compiler optimization
levels, ARM/Thumb selection, and legacy forced inlining remain backend decisions.
It does not turn every packed instruction into native code or remove all DSP
firmware machinery.

## Native regions

Use `--compact-code --experimental-native-regions=48` to try shared native
regions. The number caps the new templates per generation. The default
is zero. Ordinary macro selection is independent of this cap.

The first emission pass looks at prefixes of four to twelve complete IR
instructions within one basic block, ahead of packed-run selection. It
keeps the longest representable prefix at a point reached by the emitter.
A candidate needs at least four distinct 24-bit instruction addresses.
Width aliases of one address count once. Ranking uses the number of
distinct addresses times the number of instruction boundaries removed,
with deterministic name ordering for ties. A selected region accepts at
most three distinct operands in addition to the CPU pointer.

The second pass emits a native helper with the original bus order.
The state pass forwards low-byte reads when every consumer only needs
that byte. A full register read needs a full-width producer. A narrow
accumulator write preserves its high byte. Dynamic writes can supersede
each other while M stays unchanged. A bus access makes CPU state
observable, even when the operand resembles a direct WRAM address.
Control flow, annotated read sites, stack shuttles, and width changes
end a candidate. Entry PC and watchdog semantics stay with the caller.

Measure the linked image, live cache pressure, and guest cadence together.
The source comments count state operations eliminated in a definition.
They do not say how often that definition executes. This pass can increase
code size and time on some targets. Benchmark it with the same linker
and runtime options as the control before enabling it for a port.

## DSP safety and runtime requirements

A transaction owns complete instructions inside one decoded block. Recognition
rejects calls, dispatch boundaries, incomplete or wrong-width transfers, intervening
MMIO, unsupported operations, and writes to D, DB or index registers. Only CPU-local
work and bounded low-direct-page accesses are accepted between transfers.

The existing runtime guard verifies command `$06`, D=0, bounded X, cartridge
routing, the supported firmware identity and idle state, and absence of observing
hooks. When it fails, all original transfers execute in order. The result-read API
also retains its ordinary bus fallback. Arithmetic still uses the native DSP phase
implementation and can be checked against the firmware interpreter.

Ports must compile the DSP runtime unit with
`SNESRECOMP_DSP1_DIRECT_PROJECTION=1` and provide the native DSP program. Ordinary
non-DSP builds do not emit or link these calls. When selecting runtime units
from generated dependencies, check shared packed handlers as well as bank
translation units.
The initial transaction representation embeds its small payload constants instead
of introducing a new parameterized packet format.

## Validation

- IR safety tests cover dispatch barriers, unsafe memory accesses, register changes,
  incomplete transactions, and typed structural identity.
- Compiled C compares fused register sequences at every 16-bit input and all four
  live M/X combinations, including decoded/live-width mismatches.
- Compiled C compares native and packed projection emission, CPU state, input words,
  and fallback bus ordering over all 16-bit inputs and all four live M/X combinations.
  Both switch and threaded packed dispatch are exercised.
- A local integration run checked 82,048 and 56,977 direct transactions
  over 6,000 and 12,000 frames respectively against the firmware interpreter.
  Neither run reported a guard miss or DSP divergence. The synthetic tests
  above remain the reproducible checks in this repository.

### DSP firmware graph

`v2regen dsp1 --native-commands` uses a separate graph of the DSP firmware.
For each proven native phase it tracks flags at each call context, including
the continuation after a return. A new host wait and the fused normalization
sequence preserve the full flag state. When only carry or borrow survives,
the generated expression uses bit 16 of the widened unsigned result.

With the same validated firmware, `--experimental-extra-phase-limit=N`
also tries every remaining reachable host wait as an entry. N limits the
number of graph nodes per additional body, up to 512. Zero keeps the
established selection. Each proof requires a unique wait exit with the
request bit set, a balanced internal return stack and a bounded path.
An unproven phase continues through the normal firmware translation.
The limit is per body. Check the linked size for the whole program.

For the measured DSP-1 revision, the original four phases become 65 with
a limit of 8 and 79 with a limit of 512. This is static coverage of 85
reachable waits. It says nothing about how frequently any entry executes.
Run `go test ./internal/ir ./internal/codegen ./internal/upd77c25` and
check the user's local firmware with the runtime lockstep interpreter.

For the verified little-endian DSP-1 image, add
`--experimental-projection-math` to `v2regen dsp1 --native-commands` to
replace the calculation between the final input and first result of
command `$06`. The fixed-point math preserves the DSP's rounding,
scratch RAM, flags and elapsed cycles. Image identity, decoded words and
the closed phase must all match. The CLI reports an error when explicitly
requested on unsupported firmware. Other commands and the byte handshake
keep their existing paths. The game-side projection pass is independent.

Run `SNESRECOMP_DSP1_IMAGE=/path/to/local/image go test ./internal/upd77c25 -count=1`
to compare 262,144 complete states with the generic translation. The local
image supplies the scale and reciprocal tables during generation.

### Whole-command DSP-1 math

`v2regen dsp1 --native-commands --experimental-dsp1-hle --firmware IMAGE --out program.c`
selects fixed-point implementations for all 85 host waits in the verified
little-endian revision. This includes command aliases, matrix banks,
projection, both raster streams, diagnostics and data ROM readout.
The firmware provides the coefficients at generation time. Keep the
generated file local with the input image.

This option includes the projection kernel and replaces individual phase
generation. The phase limit and phase liveness flags can stay on when
comparing builds. The separate game-side transaction pass still applies.
The generated program requires no interpreter or firmware file at runtime.
It resumes at power-on and host waits, including partially transferred
words. It accounts for chip cycles without delaying the host. Arbitrary
mid-instruction state injection is outside this interface.

The command-line tool rejects unsupported firmware before writing output.
Without a verified match the library retains its ordinary translation and
reports `Summary.CommandHLE == false`. The earlier test command also checks
all 256 command bytes with the lockstep interpreter and compares 4,096
complete states per wait against the generic translation. Run with `-v` to
see the counts.

With promoted code and `SNESRECOMP_FAST_BUS_DSP1_WORDS=1`, the compiler
recognizes a 16-bit ready poll followed by a counted loop that scatters
four consecutive data words into two indexed WRAM streams. The IR must
prove the poll, all four transfers, the four-byte stride and both branch
edges. The matcher uses no guest PC, fixed DB or row count. Code that
reaches a hook or needs a different continuation keeps its existing route.

The runtime checks the board mapping and both complete ports, WRAM ranges,
observers and chip state before the first transfer. Only a verified native
program waiting for a full four-word raster response can accept the batch.
Partial words, the single-word stream, interpreter and lockstep devices retain
individual accesses. The kernel writes bytes in guest order and leaves the
next row prefetched. The ordinary guest code still terminates the command.
Rebuild generated code and the runtime together to use the optional program
callback. The local firmware test above compares 512 streams, including
overlapping destinations, full chip state and cycle counts.

## Reusing intermediate results

Enable `--compact-code -fcomposed-ir` to try the composed
passes. This implies `-ftuned-ir` and `-fdead-nz`. Using `-ftuned-ir`
alone keeps the four-instruction grouping and its existing call proofs.
The additional rules can increase the number of distinct handlers and
change cache behavior even when they eliminate operations.

Each straight-line span goes through `ir.TuneBlock` after optional DSP
projection when composition is enabled. The emitter splits
at CFG entries and dispatch metadata, preserves the first guest PC of each
replacement, and keeps return-word shuttles separate. Native and packed
selection consume the same result.

1. Specialize widths and direct WRAM accesses in order. Explicit write
   widths survive another pass. Track M/X, direct page and data bank across
   register-only operations, invalidating the old A value when A changes.
2. Walk backwards over those operations. Delete an explicit N/Z write
   only when a later write replaces both the flag mirrors and the bits in
   P before any observer. A transfer among A, X and Y does that. A shift
   or increment alone leaves the P bits visible.
3. Merge compatible ASL/LSR accumulator shifts and same-register increments
   or decrements, including previously fused inputs. Recheck the previous
   neighbor after every merge. Each success removes a step, so this scan
   terminates without a pass limit. A combined shift has at most eight
   steps. A combined delta stays within ±8. A net zero still updates N/Z
   and respects the live width.
4. When enabled, prove direct-call M/X on the resulting instructions.
   The optional native region pass uses the same register effects to keep
   unrelated pending values and preserve implicit reads and writes.

For a new register operation, describe its implicit dependencies with
`LocalRegisterEffect` only if it has no callbacks, N/Z inputs or changes
to M/X, the direct page or the data bank. All bus accesses remain barriers
for flag removal and region forwarding. Keep per-instruction temporaries
separate from the region's canonical values. Test raw and composed inputs,
a second application, and the emitted native and packed C. This local
rewrite does not repeat discovery, cross dispatch entries or rescan C.

Run the focused checks from the generator directory.

```sh
go test ./internal/ir ./internal/emitter ./internal/codegen \
    -run 'Compos|RegisterFusion|TunedCalls|RegisterTuning|NativeRegion|CopyLoop'
```

## Packed code and data layout

With `--compact-code`, use `--experimental-packed-layout=both` to try two
independent changes after the packed operations have been selected. This
is opt-in. The planner uses static run contents and guest addresses. It
requires no profile data or runtime support.

* `handlers` keeps the frequency-ranked instruction numbers and emitted
  bytes. It groups case bodies by the number of times two operations are
  adjacent in either order within a retained run. Strongest-neighbor walks
  stay in bands of 64 ranks. Rank breaks ties. The C compiler may place the
  machine code in a different order, so inspect the final linked addresses.
* `records` orders existing shared records by the lowest known guest PC of
  any alias. Each maximal record moves together with every interned suffix.
  Ties keep their original order. Unanchored records come last. This keeps
  the byte count and encoded operands stable. Rebuild every consumer of
  offsets and the packed image together. Backends that independently
  rearrange records can supersede this ordering.
* `both` applies both changes. Omitting the option keeps the original layout.

Pair selection and threaded dispatch are independent. In particular,
`--experimental-inline-packed-dispatch` can stay enabled while omitting
`--experimental-packed-pairs`. To isolate changes in a two-pass build,
use the same discovery graph and native entry list across all trials.
Compare executed steps, line fills, code size and frame time in the
resulting program. A smaller static instruction count alone cannot
establish a speed improvement.

## Indexed ROM read hints

Append `--rom-read-hints path.json` to a whole-ROM `v2regen regen` command.
Keep the same bank configuration and discovery options. To stop before
generating C, also pass `--rom-read-hints-only`. Write the JSON to an
existing directory outside the generated code tree. For example, from a
project with its own ROM and bank files, run the following.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --compact-code \
    --rom-read-hints reads.json --rom-read-hints-only
```

The report uses the final discovery graphs before pruning. It lowers
instructions to typed IR and groups fixed indexed read bases by physical
offset in the headerless image. It merges M/X aliases of a CPU site and
retains the largest decoded read and index widths. The report includes the
ROM SHA-256, mapper, variant and decode failure counts. Absolute indexed
reads needing the live data bank are counted separately. Indirect reads,
stores, read-modify-write instructions and non-ROM bases are excluded.
Unsupported mirrors may be missed. Existing optional roots affect which
code is discovered. No replay values or execution counts rank these hints.

A base can be a table, a stream, a displaced address or even a reference
from an unused variant. Decoded widths do not prove the live index range.
For a read cache, verify image identity, the mapped live address and every
byte of the access. Preserve device/observer paths, and fall back on
out-of-range, bank-crossing, wrapped or unresident reads. The report does
not choose a cache policy or change the generated program.

## Splitting the packed executor

With `--compact-code --experimental-packed-fast-count=N`, choose 1 to 253
handlers for the primary dispatcher. Zero (the default) keeps a single
executor. If the catalog fits the requested count it also stays unsplit.
The choice uses static operation counts before physical handler layout,
without execution profiles. IDs 2 through N+1 stay in `sr_compact_run`.
For each other operation the primary calls `sr_compact_wide`, which consumes
its operands and returns the next byte pointer. The record format, IDs,
operand widths and guest PC mapping stay the same. Both the computed-goto
and portable switch paths support the split.

Ports can place the primary with `SNESRECOMP_COMPACT_RUN_ATTRIBUTES` and
the secondary with `SNESRECOMP_COMPACT_COLD_ATTRIBUTES`. The latter defaults
to empty. `SNESRECOMP_HOT_PACKED_HELPER(name)`, `SNESRECOMP_HOT_VIDEO(name)`
and `SNESRECOMP_HOT_VIDEO_DISPATCH(name)` allow a port to budget code space
independently while preserving existing placement by default. Check the
final link addresses and benchmark the whole frame. Splitting alone can
cost time when both functions still compete for the instruction cache.

The separate runtime option `SNESRECOMP_HDMA_MATRIX_PLAN=1` reuses channel
descriptors for repeated Mode 7 word transfers from WRAM. It requires
`SNESRECOMP_HDMA_WORD_WRITES` and `SNESRECOMP_HDMA_REPEAT_FAST` with HDMA
and PPU write statistics disabled. The hardware line sink still runs and
reads fresh values on every line. The plan ends before an IRQ, descriptor
reload or frame exit. Other transfers and observed accesses retain the
ordinary channel walk.

### Secondary handler calls

With a positive `--experimental-packed-fast-count`, add
`--experimental-packed-secondary-calls` to emit a function pointer table
instead of a second monolithic switch. Each secondary handler receives
the CPU and its operand pointer, runs one complete operation (or pair)
and returns the next byte pointer. Table order follows serialized IDs
even if body placement uses a different order. Both portable and threaded
dispatch check an extended ID before indexing. The primary set, operand
format and alias offsets are unchanged. There is no effect if the primary
already covers the catalog.

`--experimental-packed-secondary-split=N` additionally places the first N
secondary pointers in one array and the rest in another. Zero, or a count
covering the entire secondary set, keeps a single array. The backend can
define `SNESRECOMP_COMPACT_LOW_TABLE_ATTRIBUTES` and
`SNESRECOMP_COMPACT_HIGH_TABLE_ATTRIBUTES` to put the arrays in different
sections. Both hooks are empty by default. Validate placement after linking
and account for the full pointer width. A faster indirect call can still
lose time if the table displaces data from cache.

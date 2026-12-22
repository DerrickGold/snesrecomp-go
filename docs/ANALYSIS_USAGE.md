# Analysis and configuration export

The analyzer compares independently inferred control-flow facts with a game's
authored configuration. It can help identify missing entries or conflicting
dispatch declarations without changing the project.

Decoding, regeneration, RTS-web scans and saved analysis databases support
LoROM and HiROM. Check the mapper with `v2regen rom-info`. The database
records the mapper, size and SHA-256 of the ROM after any 512-byte copier
header is removed. Regeneration rejects a database for a different image.

Whole-image `rts-webs` and raw-word `xref` scans visit each physical bank
once. LoROM uses the upper 32 KiB of each bank and HiROM uses full banks
`C0–FF`. To check a particular CPU view, use `--bank`. For example,
`v2regen rts-webs --bank 40` can see `40:0100` on HiROM, while
`--bank 00` scans only `00:8000–FFFF`. Coverage is keyed by the configured
CPU bank. For 24-bit raw-word queries, `xref` uses the bank in the query.

## Read-only analysis

From a game project, run:

```sh
snesrecomp-go/build/snesbuild analyze --root . --rom game.sfc
# Or use the lower-level command:
snesrecomp-go/build/v2regen analyze --rom game.sfc --cfg-dir recomp --format json
```

Analysis does not modify configuration or generated C. Use `--format json` for
the full machine-readable report, `--verbose` for all text records, and
`--out-analysis PATH` to export a proven-fact database. `--strict` returns
nonzero when independent evidence proves a semantic conflict.

## Applying facts without changing call-width policy

`regen --analysis-db PATH` applies proven dispatch/entry facts and continuation
sharing, but does **not** globally select inferred direct-call M/X widths. Calls
retain their live-M/X switches and direct compiled targets; authored
`force_variant_at` overrides remain in force. An otherwise valid zero-fact
database produces the same generated source as no database.

This also applies to `v2regen regen --experimental-proven-analysis` and to both
tools' `materialize` command. Materialization records `direct_call_mx` in its
manifest, and compares full/reduced configurations under the same policy.

Migration: older releases implicitly enabled globally inferred widths with
either analysis mode (even for an empty database). To reproduce that experimental
behavior, explicitly add `--experimental-exact-direct-call-mx`. Regeneration
requires isolated output for this flag. It is **not** a per-call-site proof and
may change variant discovery and generated behavior; do not enable it solely to
reduce compile time. Older materialization manifests without `direct_call_mx`
used this inferred policy. New manifests say `live` or `experimental-inferred`.

Continuation sharing checks the complete decoded instructions, successors, and
boundary exits, not just equal PC/M/X sets. Both analysis and emission stop at
HLE entry wrappers; an owner's explicit `end:` also limits its shared region.
When those checks fail, retain the standalone body rather than bypassing a
hook or extending ownership. Importing a database is still a behavior-affecting
opt-in: validate replays and semantic edges in isolated output before adoption.
Fewer variants or more shared helpers do not by themselves establish smaller
generated source, faster compilation, or runtime equivalence.
If an older database claims continuation ownership across an HLE or explicit
end boundary, regenerate that database with `analyze --out-analysis`; do not
remove the hook or widen its authored boundary to make the import succeed.

## Pruning proven direct-call cases

Use `regen -fprune-proven-call-mx` with either `v2regen` or `snesbuild` to
omit impossible M/X cases from selected direct JSR and JSL calls:

```sh
snesrecomp-go/build/v2regen regen --rom game.sfc --cfg-dir recomp \
  --out-dir build/gen-pruned --allow-stubs -fprune-proven-call-mx
```

The emitter starts with unknown widths at each basic-block entry. A call can
become a single compiled call when emitted REP/SEP instructions establish both
bits, the intervening operations preserve them, and the exact target or an
equivalent compiled body exists. A status restore, emulation-mode exchange,
bus operation, or earlier call invalidates the tracked widths. The emitted
`block-local M/X proof` comment identifies each specialization. The normal
live-state switch handles sites with insufficient evidence, and authored
`force_variant_at` overrides take precedence.

The pass keeps the existing variant discovery and runtime dispatch table.
Dropping whole bodies requires separate reachability evidence for computed
calls, returns, and host entry points. For an A/B check, regenerate the same
ROM and configs to separate directories and compare the dispatch table,
diagnostics, and game replays. Use the block-local option on its own for this
comparison. The experimental global inference flag takes precedence when both
are enabled.

## Limiting direct-call variant discovery

For an isolated whole-program size experiment, run

```sh
snesrecomp-go/build/v2regen regen --rom game.sfc --cfg-dir recomp \
  --out-dir build/gen-widths --experimental-direct-width-demand
```

This opt-in switch follows decoded M/X widths through direct JSR, JSL and
long JMP targets during discovery. It also follows closed JMP (abs,X)
tables of near addresses when the table matches the instruction operand
and the dispatch preserves P. Open or synthetic table transfers retain
their usual policy. Each additional caller can demand more widths.
Authored roots and forced variants remain in effect. Ordinary calls
keep their live M/X checks and compact routes. Long jumps keep their
existing transfer policy, which can bind a compiled destination directly.
Local proofs from `-fprune-proven-call-mx` can still specialize a call.
Use `--experimental-exact-direct-call-mx` separately to experiment with
forcing the inferred variant at direct call sites.

A status restore, emulation-mode exchange, software interrupt or indirect
subroutine call makes both bits uncertain. Branches merge that uncertainty.
REP and SEP re-establish each affected bit independently. A direct call
entered with uncertain widths can change both on return. When decoded
exits disagree about one width, the caller follows both continuations
at the same PC and keeps the other width fixed. When both bits vary,
the caller conservatively follows all four combinations, even if the
observed bits were correlated. An incomplete exit analysis supplies
no new summary.

Discovery still assumes the configured roots, instruction boundaries and
direct-call exit summaries. An unseen indirect caller, a hook that changes
status or a misdecoded continuation can still require a missing variant.
The guard diagnoses the missing width without executing an arbitrary
survivor. Retain externally reachable roots and test alternate routes,
interrupts and resets before adopting a smaller build. Compare the final
linked size as well as the number of variants.

## Inventorying code regions before paging

`v2regen regen --region-report FILE` writes an optional JSON report from the
lowered IR. The report has per-variant basic blocks, local loop components,
known cross-entry references, and opaque boundaries. It also reports cyclic
groups of guest entries and matching typed-IR shapes at distinct addresses.
These matches are candidates for code sharing. Outlining still requires proof
of entry, exit, and guest-PC-sensitive behavior.

Each `inventory.references[]` entry keeps the instruction PC in `from` and
the zero-based index into this routine's blocks in `from_block`. Use the
index for loop membership. Calls can end a multi-instruction block and
the same PC can occur with different saved status or widths. Direct calls
and external successors also carry the decoded destination widths in
`target_m` and `target_x`. A zero width bit means 16-bit operation. Dispatch
entries omit these bits. These hints support placement only. They cannot
justify removing a width check or counting dynamic calls.

The optional `inventory.blocks[].wait` field marks candidates in their decoded
M/X variants. It identifies a single-register increment or decrement by one
followed by a branch on nonzero, a polling candidate with one guest bus read,
an interrupt wait (`WAI`), or an unconditional branch back through only NOPs.
The poll retains the address expression and access width. Direct-page and
data-bank operands still need their runtime base resolved to distinguish WRAM
from device registers. A conditional wait can span several blocks when the
taken branch follows a straight path back to the condition. The loop
inventory also lists cyclic regions with more complex control flow.

The countdown's final register and N/Z state are statically predictable.
Removing its elapsed time also requires a platform guarantee about interrupt
delivery, device clocks, and visible bus or trace effects. Polls and `WAI`
represent synchronization points and retain their original execution behavior.

The optional `inventory.blocks[].copy_loop` field describes a straight
conditional cycle containing one unchanged register-mediated load/store
pair. The record sits on the block with the closing branch. Group by
`header` to count distinct loop starts across overlapping blocks, and keep
M/X variants separate for width checks. The report records the source and
destination expressions, access width in bytes, and net X and Y increments.
The detector accepts adjacent index steps before or after register fusion.
A fused step of two can represent a contiguous word copy. Net zero movement
can still update flags and needs the same checks as other fixed addresses.
`unit-stride` means the index steps match the access width and direction.
`fixed-or-port` and `strided` indicate other address patterns. The separate
`block_moves` list records explicit MVN and MVP operations in instruction
order. These fields have no effect on emission.

Before replacing any loop with a host copy, prove the iteration count and
all live-out registers and flags. Resolve both physical ranges, including
bank and direct-page mirrors, at the actual entry. Reject wrapping ranges,
overlap, device registers, memory observers and any path that can yield or
dispatch an interrupt, advance video timing or expose intermediate writes.
An indirect destination can program a DMA channel even when its index
advances by one. An overlapping forward copy can also be a fill. Preserve
the guest order whenever any proof is missing.

Use repeated `--region-root GROUP=BB:AAAA` to walk from known entry points and
inventory the overlap between groups. For a conditional view of an external
table dispatch, repeat `--region-dispatch GROUP=SITE,TARGET` with the targets
assumed for that group. Assume an entire table when no condition is supplied.
The report records unused assumptions, missing entry points, and opaque calls
or exits. Root and target inputs are guest ROM addresses. A port can use a
mode or scene table to choose these inputs.

Use `--region-selector BB:AAAA` to derive those groups from a decoded mode
or scene selector. The report creates one group per distinct known target
and records selectors with open variants or no decoded targets. One target
may serve several table slots.

The group graph uses guest entry addresses and admits the linked variants at
each reached address. The local CFG retains M/X. When roots are supplied,
`placement_hints` collects exclusive entries by group, lists known entrances
and external targets, and gives variant and block counts as size estimates.
Entries reached by several groups, vector entries, and cycles that span
groups are kept out of exclusive groups. Unassigned entries remain live.

The report can overestimate paths through decoded branches and can miss
targets of open runtime transfers. Open transfers are counted alongside each
candidate. An IR loop's entries are relative to its containing routine. Check
linker sizes before choosing overlay contents and retain a safe dispatch path
for all targets. Exposed internal entries include a dependency on the shared
body that implements them. The report includes that body's whole known
closure as a conservative estimate. Replays can verify a resulting layout.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  --region-report build/regions.json
```

The report requires whole-ROM regeneration and is independent of
`--compact-code`. It makes no changes to generated C or the runtime.

## Guest clock estimates

Add `--clock-report build/clocks.json` to a full `v2regen regen` command
for ordinary or compact C. This opt-in report reads guest instructions
and block boundaries from the decoded graphs. It does not instrument
the C, enable runtime tracing, or change device scheduling.

The version 1 JSON includes `semantic_source_sha256` and sorted `blocks`.
A row begins at a 24-bit `pc` with `mx = 2*M + X`. Its `end` is the
exclusive linear byte extent, so `end - pc` counts bytes. Shared code is
split at the union of entry points. `ops` counts guest instructions.
A row ends at a control transfer or the first program-bank boundary.

The 65816 wraps its 16-bit PC within the program bank. A final instruction
can extend one to three bytes past the bank limit in this linear count.
Only rows marked `wrapped_fetch` have such an extent. The decoder resolved
those operands at the bottom of the same bank. An unmapped wrapped operand
leaves an unresolved transfer and has no timing row. A one-byte instruction
at `$FFFF` ends exactly at the limit and needs no wrapped operand.

To reproduce the estimate, start with `base` master clocks. Add
`direct_page` if D's low byte is nonzero. Subtract `io_rebate` if
`(DB & 0x7f) < 0x40`. Add `taken` for a conditional transfer when
the actual successor differs from `(pc & 0xff0000) | (end & 0xffff)`.
Follow `end` with `exit_mx` only for a known straight continuation
strictly below the current bank limit. Stop on
`stop`, on arrival at the observed successor, or when coverage ends.
A missing row is unknown. Never charge it as zero.

REP and SEP can change widths within a row. An `alternate` row
estimates a different incoming width only when every instruction
retains its decoded length. Costs are recalculated at that width.
Such a row says nothing about whether the variant can be executed.

These are native-mode estimates under a slow-fetch bus model. Resolve
D and DB at instruction boundaries for precise accounting. A block
observer that samples them only on entry can miss changes inside a
block. Indexed page crossings, block moves and waits can set
`uncertain`. Even unmarked rows omit effective bus timing, DMA,
interrupt latency, FastROM and device waits. Compare against a
separate timing reference before using this data for scheduling.

### C11 clock lookup

Use `--clock-header` to generate a standalone header for a timing probe
or port. You can request the JSON and the header together or separately.
Both require full regeneration and use the same decoded rows.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  --clock-report build/clocks.json --clock-header build/gen/clocks.h
```

Choose a dedicated `.h` path. The generator can refresh its own header
and refuses to overwrite unrelated headers. Include it in one C file
to keep a single copy of the read-only tables. It adds no instrumentation
or allocation. The port decides when to sample the CPU and use the result.

```c
#include "clocks.h"

bool estimate_span(uint32_t pc, uint32_t next, unsigned mx,
                   unsigned d, unsigned db, uint32_t *clocks, uint32_t *ops)
{
    return sr_clock_estimate(pc, next, mx, d & 255u, db, clocks, ops);
}
```

Pass the preceding block's 24-bit PC and its observed successor, with
`mx = 2*M + X`, D's low byte and DB from the start of the span. The
lookup follows consecutive rows in the same bank, applying width changes
as it goes. It uses the initial D and DB adjustments throughout. On
success, `*clocks` receives the estimated master clocks and `*ops` the
guest instruction count, both as 32-bit values. Invalid inputs and
missing rows, including a missing continuation, return `false` and
leave both outputs untouched. The JSON provides the row-level
`uncertain` and `alternate` annotations for auditing.

When spans repeat, the port can supply its own zero-initialized cache.
The example uses 128 entries and occupies 2 KiB on systems with
four-byte `uint32_t` and no extra structure padding.

```c
struct timing_probe {
    struct sr_clock_cache_entry cache[128];
};

bool estimate_repeated_span(struct timing_probe *probe, uint32_t pc,
                            uint32_t next, unsigned mx, unsigned d,
                            unsigned db, uint32_t *clocks, uint32_t *ops)
{
    return sr_clock_estimate_cached(probe->cache, 128, pc, next, mx,
                                    d & 255u, db, clocks, ops);
}
```

Initialize the owner with `struct timing_probe probe = {0};`. Give each
concurrent caller its own cache and clear it when changing programs.
Use a power-of-two entry count within the allocated array. A null cache,
zero slots or a non-power-of-two count selects direct lookup. Each hit
checks the full PC, successor, M/X, whether D's low byte is nonzero and
whether DB qualifies for the I/O rebate. Collisions replace one entry
only after a successful lookup. Both APIs return the same estimates.

### Checkpoint clock hints

For frequent block lookups, add `--clock-hints` alongside `--clock-header`.
The compiler adds a one-byte hint to eligible literal checkpoints in the
final C after code sharing and packed layout. It keeps the original guest
PC in the low 24 bits. Treat the high byte as opaque. It can name a
position in a bucket of PCs or a shared row of costs for all four M/X
widths. Native and packed heads use the same table. Dynamic entries
and positions that cannot fit a hint use a zero high byte.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  --clock-header build/gen/clocks.h --clock-hints
```

Compile the generated code, runtime and port with
`SNESRECOMP_BLOCK_CLOCK_HINTS=1` and the full block hook. Inside the
execution checkpoint or nested block observer, copy `g_sr_clock_token`
from `snesrecomp/game/trace.h` together with the incoming M/X, D and DB.
Use the saved token when the actual successor becomes known.

```c
bool known = sr_clock_estimate_token(saved_token, next, saved_mx,
                                     saved_d & 255u, saved_db,
                                     &clocks, &ops);
```

The hint accelerates selection of the first row. A zero hint or a
subsequent row uses ordinary PC lookup. Each still uses the live width
and the same continuation and penalty rules. Keep the generated C and
clock header together. A stale token can select a different row. Use
only the ordinary 24-bit PC for dispatch, event history and the direct or
cached APIs. Disabling the runtime option preserves ordinary checkpoints.

If only elapsed time is needed, try
`sr_clock_try_single(saved_token, next, saved_mx, saved_d & 255u, saved_db, &clocks)`.
It succeeds only when one hinted row accounts for the complete span. On
failure it leaves the output untouched. Retry the original token with
`sr_clock_estimate_token` to handle missing hints and multi-row spans,
then use the usual unknown-cost policy if that also fails. A successful
zero-clock result is valid.

For a checkpoint that can span multiple rows, use `sr_clock_try_span`
with the same arguments. It follows indexed fallthroughs within the
bank and applies the intermediate width changes and penalties. The
generated index needs 5 KiB when available and referenced. If the
index cannot represent the decoded targets, the helper still handles
single rows. On failure retry the original token with the full estimator.
Use only tokens from the same generated program. The index covers the
closed set of decoded continuations and assumes a canonical starting
token. Retire the elapsed time at the existing checkpoint so that
observers, interrupts and deadlines retain their ordering.

For a scheduler that needs clocks on every block, define
`SR_CLOCK_DIRECT_COSTS=1` before including the generated clock header.
This selects one word per width with the cost for an aligned direct
page and low bus quadrant, the length, adjustment index and continuation
kind. Other direct page and data bank combinations use one lookup
to restore the exact penalties. The instruction count stays
in a separate array so it can drop out of a time-only build. If any row
or penalty index does not fit, the entire program uses the ordinary
dictionary. Both formats support the same APIs and make the same checks.
Compare linked size and execution time on the target. Direct costs can
use more read-only data when many widths share the same cost.

#### Coarse clock hints

`--clock-coarse` (with `--clock-hints`, not `--clock-windows`) puts a
constant in the high byte instead of a row. The generated statements are
the same; only the token values change, and the header defines
`SR_CLOCK_COARSE`:

- bits 0-6: the block's clocks / 4, rounded
  (`sr_clock_coarse_clocks(token)`), from its entry through fallthrough
  rows that have no checkpoint of their own, at its widest decoded width,
  with an aligned direct page, the low bus quadrant and half the
  taken-branch penalty when it ends in a conditional branch;
- bit 7 (`SR_CLOCK_COARSE_EXACT`): the block may read or write a device or
  coprocessor address (`$2000-$7FFF` in banks `$00-$3F` and `$80-$BF`,
  banks `$70-$7D`), use an indirect address, move a block, or change or
  wait on the interrupt flag (including `REP` and `SEP` with bit 2 set).
  The check accounts for 8-bit and 16-bit indexes, the final byte of
  each access and possible bank crossings. A shared PC keeps this flag
  if any compatible width requires it.
- zero: no constant (no timing row, or over 508 clocks). Use the
  estimator.

A block entered from inside a linked compact run carries its token too, so
it costs no table walk, and it counts as a checkpoint of its own: the
constant of the block before it does not include its clocks.

The header's estimators ignore the high byte in this mode and look up the
PC. A scheduler can charge an unflagged block its constant against a
budget that ends before its next event, and settle that budget into its
clock before a flagged block, an interrupt, a poll or anything else that
reads the clock. The constant is an approximation: a different width,
direct page, data bank or branch outcome is not priced.

Keep D and S below `$1F00` while relying on these hints. For absolute
operands the generator checks the normal I/O window without resolving DB.
Use the full checkpoint if the data bank can expose a device outside that
window, including board RAM. The adapter must also exclude any addresses
where it handles its own events.

`SR_DEFINE_COARSE_CLOCK_CHECKPOINT` in
[`clock_inline.h`](../runtime/include/snesrecomp/game/clock_inline.h)
defines a short path for a registered owner. While the owner's budget
lasts, the short path deducts the pending block's cost and saves the
incoming token. It can settle spent clocks before a flagged block and checks
the scheduler state at the following entry. A changed owner, an active
callback or a block-event subscription always uses the runtime fallback.
Only adapters that control all three transitions can safely opt into
`SR_DEFINE_OWNED_COARSE_CLOCK_CHECKPOINT`, which skips this check while
spending an armed budget. See the
[adapter contract](../runtime/docs/API_REFERENCE.md#coarse-clock-checkpoints)
for the budget, exclusion table and fallback rules.

For dense programs the direct format can combine the low bits of a
16-byte group number and the one-byte hint into an array index. This
saves two offset reads per hinted lookup. The compiler considers
this layout when every bucket fits 255 distinct starts and the array
is at least 75% full. Unused slots have no valid widths.

With hints enabled, the compiler also tries sharing complete timing rows.
It counts distinct starting PCs per row and assigns the 127 most common
rows a direct index. Other rows use a small PC-based table to resolve
the index. Each row preserves missing widths, instruction counts, costs,
penalties and continuation rules. The compiler uses this layout only
when the tables shrink in both formats. A program that cannot fit these
indices keeps the ordinary PC lookup or rank hints. Selection uses
static code alone. Always regenerate the header and sources together,
even if the semantic hash is unchanged.

A port that owns a checkpoint can also opt into
[`SNESRECOMP_BLOCK_CLOCK_INLINE`](../runtime/docs/API_REFERENCE.md).
An eligible callback may retire private timing state directly. It must
fall back without side effects whenever an interrupt, yield, device or
other callback needs service.

#### Guarded and shared checkpoints

Clock hints and the following refinements stay off at every optimization level.
For example, a port with a coarse-clock scheduler can request just the index
guards alongside its usual compact build.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  -O2 --compact-code --profile=shipping --clock-header build/gen/clocks.h \
  --clock-hints --clock-coarse --clock-guards
```

These opt-in switches require `--clock-coarse`. A port can select them independently. Keep the usual coarse-clock mapping and event exclusions. Compare the same replay with each option off and on, including guest memory and device state at identical guest ticks.

| Switch | What changes | What stays on the original path |
| --- | --- | --- |
| `--clock-guards` | The IR tracks immediate values, masks, transfers and index widths. A static bound can remove the device bit. Otherwise native checkpoints and linked packed entries test live input registers against an inclusive limit. | An unknown value, indirect access, bank crossing, interrupt operation or failed test keeps the exact checkpoint. The price and guest PC stay intact. |
| `--clock-shared` | A compact helper can attach the same cost at every call site. The PC field itself stays unchanged even when a data address shares it. | A branch-dependent price, rounding, alignment penalty, bank rebate, incomplete continuation or disagreement among widths or callers keeps the original estimator. |
| `--clock-wide` | The header adds `SR_CLOCK_WIDE` and an optional time-only lookup for PCs whose coarse costs exceed 508 clocks. | The original untagged entry still runs. The owner must call the lookup explicitly. A miss or a request for operation counts uses the original estimator. |

The guard checks all 16 bits of an incoming index even in narrow mode, because a block move can leave the high byte set. A proven narrow write restores the byte bound. Missing fallthrough rows force the device bit on without changing the original time charge. For an indexed access below the I/O window the guard includes the last byte of a word and adds D for a direct-page operand. A ROM read must stay within its bank. The stock CPU performs multiplication and division synchronously. Only writes wholly inside `$4202–$4206` and reads wholly inside `$4214–$4217` in a system bank get that exemption. Leave guards off where a cartridge, observer or delayed math implementation needs to synchronize those accesses. An owner that changes a tested register while servicing a checkpoint must settle and disarm its budget before resuming.

At retirement, use the width, D low byte and DB captured on entry. The wide lookup accepts a complete timing row, preserves the taken-branch penalty and leaves the output untouched on failure.

```c
uint32_t clocks, ops;
if (!sr_clock_wide_cost(token, next, mx, dp, db, &clocks) &&
    !sr_clock_estimate_token(token, next, mx, dp, db, &clocks, &ops))
    return false;
```

When the compact build has a nonempty hot set, only that set gets inline tests at literal checkpoints. Other literal checkpoints retain the exact bit if a dynamic check would be necessary. Static proofs and shared packed tests still apply everywhere.

Keep an eye on linked size and cache pressure. The guard expressions, packed handler variants and optional wide table have a cost. Fewer exact tags do not by themselves establish a speedup.

### Routine, loop and interrupt effects

`v2regen regen --effect-report effects.json` adds a diagnostic to a full generation. It inspects the original typed operations before packing and sharing. Reports use decimal guest PCs and the M and X status bits. The source digest identifies the generation.

- `routines` summarizes each variant, including direct callees. `reads` and `writes` are half-open ranges. WRAM uses physical byte offsets. Unresolved D, DB and cartridge mappings retain their own address spaces and an unknown reason. Stack accesses, recognized waits, device accesses and interrupt-mask changes are separate.
- `interrupt_entries` and `interrupts` cover native IRQ and NMI variants, including the automatic stack frame. `interrupt_memory_if_stack_in_low_wram` reports `unknown`, `possible-overlap` or `disjoint` for a routine or loop. Even a disjoint result requires separate register, mapper, observer and event-order proofs before time can move across an interrupt.
- `terms` lists block costs, successors and calls. Add the cost of a referenced callee once per visit. `fixed` already includes fixed callees on a single path. For a simple loop multiply `per_lap.base` by the lap count and add the taken penalty once per backedge, or once on the exit when `taken_on_exit` is set. For the D and DB adjustments, apply the same predicates as the clock estimator. Use the individual terms if those predicates vary. `uncertain` flags limits of the instruction model.
- A term's `straight_from` names a candidate predecessor by index within the routine. The analysis excludes cycle members, other owners, joins, hooks, calls and visible effects. The compiler retains both checkpoints. A scheduler still needs to prove that a deadline cannot fall between them and preserve block history.

### Reporting hardware waits

`--region-report` identifies `beam-counter-poll` loops that latch the beam through `$2137` and read `$213C` or `$213D`. Inspect `read` and `beam` for the counter, mask, loop head and an immediate target, a memory operand or a half-open range. Check the live mapping, latch enable, byte phase and deadlines before advancing a scheduler. The report leaves every read in place.

A scheduler that owns the execution checkpoint can also opt into [APU zero waits](../runtime/docs/API_REFERENCE.md#apu-zero-waits). The callback runs on the taken edge. The next lap still reads the device.

### Clocked loop prefixes

Use compact code with `--clock-hints -floops -fno-entries` and a runtime with full block history. Eliding intermediate entries would conflict with the scheduling contract. Add `--clock-counters` for empty count loops, repeated accumulator shifts and paired video-port stores ending in a unit step and a nonzero backedge. The owner must charge the elapsed guest time even for an empty delay. Shifts preserve carry, the narrow accumulator's high byte and the counter's final flags. A refused reservation follows the original native or packed path.

The video path also requires `SNESRECOMP_BLOCK_CLOCK_VRAM=1` and a reservation that ends before any video observation. It checks the mapping, observers, increment mode and remapping before reserving time. A byte fill can use the platform transfer helper. Word stores preserve the extra write to `$211A`. In a nested countdown only the proven inner loop is batched.

Combine `-floops`, compact shipping, `--clock-hints` and `--clock-header`
with the [runtime reservation contract](../runtime/docs/API_REFERENCE.md#clocked-loop-reservations).
This experiment keeps the ordinary native or packed root as the fallback.
It supports a fixed path of at most eight same-width block heads with
guarded work RAM access and a proved trip count. Separate branches,
callbacks, device effects and unknown addresses can prevent batching.
Promoted bodies can remap block positions and are excluded from this path.

The compiler preserves the ordered entry PCs before packing. After the
range guards pass, the owner can accept a prefix of at least two laps.
The helper carries out just that work and publishes the register and flag
state. On partial completion the next ordinary root marker retires the
last taken backedge. On full completion the exit marker retires the
fallthrough. A refusal executes the original loop without any prior charge.

A constant fill can use an accumulator countdown ending in BPL with
independent index increments. The proof handles split and combined steps,
keeps the accumulator high byte in narrow mode, and checks indexed
endpoints against the index width and the WRAM mapping. An accumulator
whose value is being stored cannot also be this changing fill counter.

### Resumable clock windows

With compact shipping, add `-floops --clock-header build/gen/clocks.h
--clock-hints --clock-windows` to generate a second, native implementation
of suitable branching loops. This is an experiment for ports with a
clock owner and a [deadline contract](../runtime/docs/API_REFERENCE.md#clock-windows-across-branches).
It is disabled at every optimization level unless requested.

The compiler finds strongly connected components in the decoded control
flow after removing calls, hooks, polling, stack operations and unsafe
effects. It keeps scalar registers and flags local until a side exit.
A guard checks each indexed direct-page range before that block starts.
For example, after a register transfer the guard can use the incoming
value of the source register. Absolute indexed accesses into work RAM
can carry across the bank boundary. A missing proof keeps the ordinary
block. The code makes no assumptions about the number of laps.

The timing owner accepts or declines **each** successor. A deadline
returns to that successor's original checkpoint with the previous head
still pending. This preserves the device schedule even with changes to
accumulator width. Promoted block positions are excluded. Paid branch
costs follow the same estimates as the generated clock table.

A candidate can have at most 64 distinct resumption labels including its
exits. Equivalent owners share the helper and can share the dispatch
switch. Ordinary packed or native bodies stay available for fallbacks,
so measure linked size, startup memory and the number of accepted edges
before enabling this on a constrained target.

## Cross-function loops

Use this report to find loops whose iterations span calls, and to inspect
where execution may leave a candidate region. It works in a full regeneration
with ordinary native, compact native, or packed output.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  --loop-region-report build/loops.json
```

The optional pass takes the typed guest operations after local transforms,
keeps the original guest PCs, and joins the surviving variants once width
pruning converges. It runs before final compact selection. It has no profile
input of its own. Any dispatch observations supplied to regeneration can
change which variants the decoder finds. Omit them for a static census.

In version 1, IDs are zero-based indices into `Nodes` or `Fragments`.
A missing reference is `-1`. The in-memory graph retains the operations.
The JSON records the control flow, the guest PCs and the final
`SemanticSourceSHA256` for pairing it with the generated build.

* A node's `Owner` identifies the entry of its decoded variant. Use node
  IDs to distinguish identical addresses with different owners, M/X widths,
  or saved processor status. `Next` records ordinary successors. On a
  `Tail` node it records candidate same-frame targets of an indexed jump.
  Check the live target and widths and preserve the fallback even if all
  listed targets resolve. `External` retains open or excluded edges.
* A `Site` describes a guest call. Each `Resume` needs the exact guest
  continuation PC in the caller bank. A direct match requires a path to
  RTS for JSR or RTL for JSL, at the continuation's M/X. A fixed point
  propagates these facts from actual returns through nested calls.
  Recursion without a returning base case supplies no evidence.
* Each loop or fragment has local `Members`, nested `Calls` and `Exits`.
  On a call, visit its fragment and push that site's `Resume`. Pop only
  at a listed `Returns` node. Two callers can use one fragment and resume
  at different addresses. Fragments can be recursive. To count covered
  blocks, visit each fragment once and deduplicate by node ID.
* `Loops` includes nested cycles. `Entries` lists structural entrances
  within the linked graph. An empty list can describe an interior cycle
  with no established incoming edge. `Guards` marks conditional rejoins
  after opaque indexed calls. A guard requires a live successful return,
  matching frame, PC and widths. No callback body is inferred. An exit's
  `At` identifies the transfer. Its `To` is a possible destination and
  gives no permission to skip the transfer.
* `Stats.Matched` counts direct call sites with at least one matching
  structural return. `CallingLoops` counts loops containing such a call
  edge and `GuardedLoops` counts loops with indexed callback rejoins.
  These sets may overlap. `ExpandedBlocks` and `ExpandedInstructions`
  count the union of the loop and its transitive fragments across all
  represented alternatives. Two contexts at one guest PC count separately.
  `IndexedTailSites` counts open table jumps in that union.

Discovery alone leaves the generated program unchanged. A structural path
can still be infeasible at run time or encounter a live hardware access.

### Lookup chains and indexed calls

Two optional arrays in the loop report describe whole patterns in the
typed graph. They use the same node IDs as `Nodes`. Both arrays are absent
when empty. A match alone does not select an optimization. The optional
[traversal and lookup passes](#indexed-traversals-and-lookup-chains)
apply additional checks before emitting a helper.

* `Lookups` follows a saved-status routine that loads a data bank with
  PEA and PLB. `Bank` and `ExitDB` are the low and high bytes of that
  immediate. The second PLB consumes the high byte. `DPBytes` is the
  exclusive upper end of direct-page accesses, including both bytes of
  each indirect pointer. For a low WRAM window of size `0x2000`, a
  nonwrapping direct page requires `D + DPBytes <= 0x2000`.
* `InputNode` reads through `InputDP`. The word table at `TableNode` uses
  the index `(input & Mask) * Scale + offset`, with the three parameters
  in `TableIndex` and `0 <= offset <= OffsetMax`. This is a bound for
  the first traversal under binary arithmetic, the decoded widths and
  disjoint scratch storage. Include the second byte of the table read
  when checking the address range. `Pointers` lists the direct-page
  slots used for the dependent reads.
* A scalar lookup ends in A. When `Loop` is present, `Outer` and `Inner`
  identify the two backedges' destinations. `CounterDP`, `Width` in
  bytes and `Seed` describe the countdown. `Step` and `Mask` describe
  the inner index update and test. Keep `Stores` in order. Each source
  displacement is relative to the final pointer and each destination
  includes the index displacement since the inner header. Actual bank
  crossing, index wrap and aliases still need checks.
* `IndexedLoops` links a `Loop` index to its literal seed, stepping
  register, signed step, optional comparison and repeat condition.
  `IndexWrites` lists explicit writes outside the latch update in
  the local loop. `WritingCalls` and `OpenCalls` list call nodes whose
  return fragments transitively write the register or have open paths.
  `StackPairs` records matching-width pushes and pulls immediately
  around a call and its specific resume. A call may appear in several
  lists. A saved register can still alias a store. Implicit truncation
  on a width change also needs a separate check.

A candidate provides no trip count or general memory-safety guarantee.
Preserve observer hooks, the stack image, live flags, index truncation
and exact fallback continuations when testing a lowering. Compare the
same guest variants across backend selections before attributing any
change in generated size or runtime to these patterns.

## Whole-region state

The experimental `region-state` pass can keep A, X, Y, packed P and the
N/Z/C/V mirrors in locals across a complete loop and its direct calls.
Use a full compact shipping regeneration. For example, with a shipping
configuration in `recomp/compact-code.json`, run

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  --compact-code --profile=shipping -fregion-state \
  --loop-region-report build/loops.json
```

The report is optional. Combine `-fregion-state` with other overrides
on the same command line. The compiler uses the
surviving lowered IR before packed or native placement. Both backends call
the same native helper at the loop header. The original code and public
entry points remain available. Each specialized direct call has its own
return continuation, including two calls to the same routine. A backward
liveness analysis tracks the packed status bits separately from their
mirrors. It preserves branch inputs and exit state, including the values
needed if the next iteration has to restart.

The first implementation requires a single loop entry, one normal branch
exit, balanced native-mode stack use and a matching returning call on a
backedge. It supports checked low WRAM, including indirect Y access, and
reads from physical WRAM and banks `$7E` and `$7F`. Changes to M alone are
allowed inside a wide-index path with the original width restored at call,
return and loop boundaries. Live I/O, polls, unknown targets, hooks, other
width changes and excessive expansion stop that path.

The helper checks for unobserved WRAM, a low stack, matching CPU state and
binary arithmetic where needed. It writes guest return images and ordinary
memory in program order. A failed guard reverses only this iteration's
writes and restores its stack bytes. The previous completed iteration's
register state is then published and execution resumes at the ordinary
header. Normal completion publishes the registers once at the loop exit.

Use the matching runtime with `SNESRECOMP_FAST_BUS=2`,
`SNESRECOMP_FAST_WRAM_CALLS=1`, minimal activation stack and entry diagnostics,
latest-only block tracing, and watchdogs, call statistics, tracing and reverse
debugging disabled. Otherwise the guard uses the original path. Additional
passes can impose their own runtime requirements.

With the pass enabled, `State` in the loop report lists specialized graphs.
`Owner`, `Header`, `Exit` and each block's `Node` refer to the guest graph.
`Next` and branch-only `Taken` index the private block array. Zero starts
the next iteration, `-1` retries the current iteration and `-2` exits normally.
`Helper` identifies the emitted guard. `StackBytes` and `UndoWords` bound
guest stack bytes and logged stores per iteration before address analysis. `LocalWrites`
counts original scalar field definitions, `RemovedWrites` counts definitions
dropped by liveness, and `CrossBlockWrites` is the subset that needed
information from other blocks. Counts include alternate paths and are
independent of host instruction selection. Check final symbol sizes and
runtime coverage before treating a static match as a performance gain.

## Region address analysis

Use `-fregion-addresses`. It enables
`region-state` with the same compact shipping requirements. Add
`graph-state` to include local graphs as well. Both packed and native
entry points use the same proof after dead state writes are removed.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir gen \
  --compact-code --profile=shipping -fgraph-state -fregion-addresses \
  --loop-region-report regions.json
```

The pass checks the selected graph, including callees and continuation
labels. It can omit the program bank comparison when all blocks and
exits stay in one bank and no call pushes PB. It preserves the caller's
actual PB. It makes no assumption about cartridge bank aliases.

The pass distinguishes 8 KiB mirrors from the two full WRAM banks.
It keeps address sums wide until the last byte has been checked. A
successful bound on D, D+X, D+Y, DB-relative X or DB-relative Y can
cover later accesses to the same base. Joins retain the range common
to every predecessor. Index writes invalidate dependent bounds.
Indirect addressing always reloads and checks the referent, even if
the location of the pointer was already checked.

For a graph with invariant addresses and no possible retry after entry,
the helper can validate all arms before the first write and omit the
undo log. A read-only indexed window wholly in the upper ROM half can
then use the normal bus reader, including the platform's ROM pager.
Shadowed ROMs, I/O, SRAM, mixed windows and bank crossings retain the
ordinary path. A conservative entry check can reject a graph because
of an arm the guest would not take. Graphs with speculative effects keep
their per-iteration recovery and stack overlap checks.

With `--loop-region-report`, each selected plan's `Addresses` reports
`IndependentPB`, the original address tests (`Checks`), in-body tests
(`Remaining`) and hoisted windows (`Entry`, with exclusive `End`).
`NoRetry` means zero undo words. `WideUndo` uses two 32-bit words per
logged store to retain all 17 WRAM address bits, width and old value.
Otherwise the log uses one word per store. These are static IR counts
before helper sharing and host optimization. Compare actual helper
outcomes, code size and frame time separately.

## Region exits

Use `-fgraph-state -fregion-exits` in a compact
shipping build to include both local graphs and loops spanning calls.
`region-exits` implies `region-addresses` and `region-state`. Omit
`graph-state` to use only the cross-call plans. Packed and native callers
use the same plan and pin the same guest labels.

The pass shares checks for the machine state and bank contract separately
from each region's address constants. It tracks the minimum and maximum
X and Y displacements along all paths in one iteration. The pass
recognizes unit increments and decrements. It also recognizes a transfer
through A with a constant add or subtract when the transfer widths, binary
mode and incoming carry match the arithmetic. A load or store
can use a prechecked window only if all predecessors prove its range.
Preflight checks include the index width, underflow, overflow and the
last byte of the access. An unproved definition invalidates the displacement.
When only an upper bound is known, adding one consumes one byte of that
bound. Subtracting one can wrap upwards and invalidates it.

A closed iteration checks mutable windows before its first effect.
Failure on a later iteration preserves the earlier iterations. Only an
iteration that cannot fail after these checks may omit its undo log
or use the normal mapper for a proven read-only ROM window.

A balanced branch out of a private loop can resume at an existing label
in the same function, program bank, M/X variant and status-stack context.
An incomplete nested call must first restore its registers, writes and
stack image. Where the caller has a safe checkpoint, the generated code
keeps the completed prefix and resumes at the caller block containing the
call. Liveness includes the saved state even when the successful path
would overwrite it. Without a checkpoint the last loop header remains
the fallback. A zero result can follow multiple completed iterations.
A nonzero result selects a continuation and can include a resumed call.

In `--loop-region-report`, `State[].Recovery.Cuts` records the source
block, branch arm, target and disposition of each speculative branch.
`Restarts` maps a private block index to a one-based index into `Exits`.
`Addresses.Affine` identifies plans using index displacements.
`Iteration` lists the windows checked on each pass. For a biased
window the bounds are relative to the index minus `Bias`. A bounded
window requires the original index to be at most `Upper`. These fields
describe static plans. Count dynamic retries separately from entry
failures and nonzero continuations when profiling.

## Indexed traversals and lookup chains

In a compact shipping build, start with
`-fgraph-state -fregion-traversal` for indexed
loops with direct calls. Replace `region-traversal` with `region-lookups`
to add whole-routine table lookups. The latter implies the former, which
implies `region-exits`. Both can run without `graph-state`. Neither changes
the default compact preset. Add `--loop-region-report loops.json` to
inspect decisions, with or without `-fpacked-flow`.

### Cross-call loops

The compiler follows straight setup blocks and the actual call and
return edges. It accepts a saved status context only at matching local
labels. A callee can temporarily reuse an index if all paths restore
the same bytes. The check includes stack depth and writes that might
alias saved registers or return addresses.

`State[].Traversal` describes plans that can avoid rollback. `Index`
holds the checked header range and stride, when available. A live entry
must satisfy both even when it skips the original setup. Each interval
in `Entry` or `Iteration` has an exclusive `End`. The latter is checked
before the first operation of **each** iteration. A failed check resumes
at the header with earlier iterations committed. If a nested loop needs
rollback or a mapper read could be repeated on failure, this path is
ineligible. Existing regional or ordinary code remains available.

`TableReads` counts high-address read sites, including accesses that
resolve to WRAM in banks `$7E` and `$7F`. Other admitted high reads
use the normal mapper at their original execution point. The compiler
does not hold pointers across paged reads. `InnerCycle` marks nested
backedges covered by the same proof.

### Dependent reads and ordered writes

`region-lookups` handles a narrower class of saved-status routines with
a fixed WRAM bank, a bounded word table, direct-page pointer spills
and a scalar result or a nested scatter loop. It tracks possible bits
in registers and individual direct-page bytes to a fixed point. Both
backedges must preserve the proof. A word may cross from `$7F:FFFF`
into the low WRAM mirror only when both bytes are in WRAM.

`LoweredLookups` lists proven variants by `Owner`. `Guards` contains
direct-page byte offsets whose upper three bits must be clear on entry.
`Helper` identifies the emitted symbol. Several variants can share it.
The runtime also checks native mode, binary arithmetic, direct-page
bounds, the stack and observers before writing anything. The helper
keeps each read and store in guest order, preserves the stack image,
restores status and uses the original return machinery. A guard failure
continues into the original function. Count successful calls separately
from candidates and linked symbols when evaluating a workload.

### Complete memory loops

Select `-fregion-memory` to include
`region-lookups` and its prerequisites. Add `graph-state` for ordinary
graph rewrites and smaller local regions. This experiment is opt-in.
Both compact backends use the same IR proof and helper. No profile
or game-specific addresses enter the analysis.

The compiler first preserves complete lookup functions and loops that
span calls. For each remaining local cycle it tries the outer loop before
its inner loops. It needs one entry, matching register widths and saved
status at every label, explicit local branches and at least one indexed
or indirect access and one store. Every reachable arm must qualify.
The helper keeps the program's branches, byte and word accesses, and
exit labels. For example, it can load a word from a table, conditionally
transform it, scatter to two arrays and advance the source and destination
by different strides. Overlapping arrays retain their original semantics.

The proof can use the full index width, a local masked value, an invariant
index or a checked counter. It recognizes positive steps ending in an
immediate compare and BNE or BCC, and countdowns ending in BPL or BNE.
The entry checks validate the live index, including alignment where
required. A straight loop ending in INC or DEC on a direct-page
counter followed by BNE can use its initial byte or word to bound
forward cursors. An initial zero means a full wrap. Stores must be
disjoint from the counter and the address checks exclude early wrap.
The generated code still executes the counter update and branch. A
second index can advance by a bounded amount on each arm, or count down
no faster than the controlling index. A missing proof leaves the existing
lowering available.

Direct-page pointers must reside in low WRAM. For `(dp)`, `[dp]` and
their Y-indexed forms, the helper checks the entire target range and
excludes stores that could overwrite the address bytes, including the
bank of a long pointer. A read-only pointer can also reference a high
table. For a long pointer, the supported cartridge mappings expose a
full address range in banks `$40–$7D` and `$C0–$FF`. A read may carry
once if the next bank is entirely cartridge space. Carry into WRAM, a
register mirror or past `$FF` declines the helper before any effect.
The original mapper handles every cartridge read in order, including
save data and paged ROM. The helper never retains a host pointer into
a paged ROM. Writes must resolve to WRAM.

A local loop and its exits in one decoded program bank can keep the
actual incoming PB when a ROM mirror is used. The compiler shares this
proof with the region address pass. A long call that must push PB or a
cross-bank continuation cannot use it.

The pass excludes hardware register programming, guest
stack operations and unproven bank crossings. It checks observers and
all address ranges before any store or mapper read. If a check fails,
execution immediately enters the original code. A successful entry
needs neither a per-iteration snapshot nor a store rollback log.

With `--loop-region-report loops.json`, inspect `State[].Memory` for
selected local loops. `Reads` counts explicit read operations and `Stores`
includes read-modify-write operations. `Pointers` lists the direct-page
slots, with an exclusive upper displacement in `End` plus any entry
`Index`. `Descending` identifies a checked second countdown index. `Counter`
gives the optional direct-page counter, change per iteration and
cursor strides.
`Traversal.Entry` records address ranges and `Traversal.Index` the
counter check. `Addresses.NoRetry` records the absence of rollback.
These are static counts per context. In a runtime profile a zero return
from a memory helper means it declined at entry. Positive results choose
the corresponding ordinary exit. Compare successful entries, linked
size, and frame time separately before adopting this pass.

## Algorithm IR

Use `-falgorithm-ir --loop-region-report loops.json`
on a complete compact shipping regeneration to inspect the graph before
selecting helpers. Combine `-falgorithm-ir` with your existing options.
By itself it changes no emitted code.

The optional `Algorithms` section contains the following views.

* `Functions` is keyed by the entry node of each decoder context. `Local`
  summarizes the function body and `Effects` includes transitive callees.
  These are possible reads and writes, including implicit stack effects.
  An unknown transfer can have additional effects. A summary alone cannot
  justify replacing a call or deleting a store.
* `Loops[i]` corresponds to the same index in the outer `Loops` array.
  Header and latch IDs are negative when ambiguous. `Step` describes a
  candidate update. Only `Induction` establishes a recurrence, subject
  to its entry check. `Views` groups related memory operands into fields
  with relative offsets and widths. These layouts may overlap. Pattern
  names identify opportunities and do not establish safety.
* `DeviceLoops` describes ordered effects relative to a retry edge. `Poll`
  identifies the anchor. `Loop` refers to a structured loop and `Exit` to
  the external destination. Each event retains its source node and slot.
  `Reader` describes the matched call, index, wrap arm and return residue.
  This list can be empty even when the graph includes generic waits.
* `Math` summarizes arithmetic within 65C816 blocks. `Blocks` counts
  decoder contexts with matches. `Patterns` counts matched values by kind.
  `NeedsBinary` counts a separate set of matches that require decimal mode
  to be clear. `Examples` lists up to three roots per kind with node,
  instruction index, width in bits and any binary-mode requirement.

`Math.MaxPasses` records the most rounds that changed matches in any
one block. A shift can supply a scale, then a constant addition can turn
that scale into an affine expression. Both values count. A right shift
after doubling can produce a `scaled-extract` through either a left shift
or an addition of the same value to itself. The analysis accepts individual
shifts and fused shift runs. It preserves the high byte of A on a byte
write and keeps separate identities for repeated loads. It follows ADC
with known clear carry and SBC with known set carry. Explicit SED blocks
those matches until binary mode is established again. Opaque operations
cut dependencies. The report does not select replacements or prove that
flags, bus events or intermediate results can be discarded.

Compiler clients can call `Graph.Lift()`, `Program.FunctionViews(owner)`
and `Program.Block(node)`. The latter builds an arithmetic expression DAG
on demand. It keeps widths, carry, accumulator high bytes and ordered bus
effects. The graph retains the original instructions and continuations.

### Missed loop optimizations

For a full compact shipping regeneration, combine `-O2 -falgorithm-ir`
with `--loop-region-report loops.json`. Join `Algorithms.Loops[i]` to
`Loops[i]` by array index within that report. Keep the owner, M/X widths
and node ID when examining a failure. Several contexts may share one PC.

* `Algorithms.Loops[i].InductionMiss` names the first condition that
  prevented an induction proof. A nonzero `Step` alone is only a candidate.
  A loop without a single header or latch need not be a counted loop.
* `Loops[i].Check.Result` describes the call-loop decision or a selected
  memory loop. With `region-memory`, inspect `MemoryMiss` separately.
  For instance, `no-call` can coexist with `bank-range`. Covered headers
  and blocks already belong to other plans. `no-net-writes` means that
  the state planner found too few local writes to justify the live outputs.
* `MemoryBlock` gives the rejected block start when available.
  `MemoryOps` lists the types in the first rejected instruction.
  `MemoryAccess` identifies a failed address check. Its `Extra` is the
  maximum displacement above the entry register named by `Entry`, or
  above zero when that field is empty. A value of 65535 can mean that
  only the index width is known. `Changed` marks a possible earlier
  change of the address base on a path to this operation.
* `Secondary` explains a missing bound for the other index when a
  counter was established. `Advance` sums same-direction updates across
  branches and may overestimate any single lap. Match `Secondary.Index`
  to `MemoryAccess.Index` before attributing an address failure to it.
  Even with a known advance, the trip count can depend on entry state.

These observations explain planning decisions. Other paths can still
use partial regions, promoted code or hardware helpers. A site count
does not establish execution frequency, saved work or a legal rewrite.

### Ordered device loops

Use `-falgorithm-ir --loop-region-report loops.json` for discovery.
Use `-fipl-streams` for byte uploads and `-fword-streams` for word payloads
with separate byte tokens. Both enable algorithm analysis independently
of standard memory-loop selection. Neither is enabled by an optimization level.

An ordinary function summary combines possible effects across branches.
A transaction needs the order of those effects. The compiler anchors one
iteration at a register compare with a retry edge and follows success through
the counter, transfer and next read, including an ordinary matched JSR
and RTS. This works when the count changes away from the latch. The
device summary leaves all existing barriers and fallback code intact.

In a loop report, `Algorithms.DeviceLoops` records the poll, token register,
comparison width, destination addresses and ordered effects of one
successful iteration. Look up node IDs in `Nodes` to recover the original
PCs and decode contexts. A reader can be inline or a matched subroutine.
For example, a word payload can go to one address and an 8-bit token to
another. A memory decrement can control the exit and two index increments
can conditionally advance a pointer. The `step-if-zero` record keeps that
separate memory write visible. A `WordTransfer` summary additionally
requires ordered payload and token stores, a byte cursor, a word count
separate from the pointer, a matching carry and preserved load flags.
Selection retains the owner, the width at the poll and the saved status
stack. A conflicting proof for the same decoder key blocks the offer.

For `-fword-streams`, a taken X8 compare at $2140 can offer a sequence
of A16 stores to $2141 and incremented X tokens to $2140. The runtime
requires compact shipping, platform hooks, remote APU polling and a
compatible packet service. A registered wait handler keeps exclusive
control even when it declines. Unsupported tracing, observers, unsafe
memory, an overlapping countdown or a short range retain normal polling.
A speculative ROM read requires a resident image or a platform with
`SNESRECOMP_ROM_PEEK`. The latter must check the entire requested span
without changing cache state. Batching stops before the final decrement
or cursor rollover. The
original code handles both. Each completed packet restores the equivalent
success-block trace. A short reply commits only its completed prefix,
including any trailing compares. Cached status and live flags can differ.
The `WORD_STREAMS` report counts distinct poll PCs with emitted offers,
independent of packet admission, completion and elapsed time.

The supported IPL protocol uses a token in A.low and data in A.high. After a
successful compare it increments the token, writes a word through
$2140, decrements X and tests for the end. The continuing path exchanges
the two accumulator bytes around a reader through [dp],Y. The reader
advances Y, optionally handling wrap on a separate path. Analysis records
whether a separate compare sets carry, the compare limit and the order of
pointer increment and index reload. For an explicit nonzero CPY limit, the transfer stops before equality
and restores the carry mirror separately from the packed status byte.
Zero limits, limits too small for a batch, and cursors already at or
above the limit keep the scalar path. The pass requires
8-bit A, 16-bit indices, a closed reader, matching return and explicit
cached status updates. A different port, hook boundary, extra side
effect or ambiguous continuation prevents that lowering. The software
addresses, pointer slot and return image come from the decoded program.

The same branch emitter handles native and packed code. A taken retry
offers the existing callback first. When one is installed its decision
is final, including a decline. With no callback the matching runtime can
use the platform's IPL byte transport. This requires platform hooks,
remote APU polling with live scalar reads and packet support, IPL bytes,
the compact shipping stack and
diagnostics profile, latest-block tracing, and no incompatible observers.
Runtime checks include reset-frame timing, interrupts, device mapping,
the stack image, low-WRAM pointer, and a contiguous mapped ROM span.
Transfers stop before the final byte or a wrap. The device service owns
the elapsed port time. A short reply advances only completed bytes and
applies any trailing compare to the live flags. All paths resume at the
original compare. No optimization skips a header, final handshake or
gameplay poll.

`IPL_STREAMS` in `--optimization-report` counts distinct guest poll PCs
where a replacement offer was emitted. Multiple decoder contexts can
share an offer. Linked offers, completed packets and measured savings
require separate observations.

### Experimental algorithm lowering

Use `-falgorithm-loops` to enable this analysis,
graph state elimination, complete memory loops and their prerequisites.
Keep any unrelated passes in the same option. Selection uses decoded
operations and control flow only. Both native and packed entries invoke
the same guarded implementation. The original path remains available.

The compiler can form a complete indexed loop, consecutive calls inside
one loop, a closed table transformation in a child, or repeated direct
calls to a common arithmetic routine. It follows each call to its own
resume and preserves the guest stack bytes. Status changes must agree
with the next block. The generated helper checks the machine mode,
observers, data bank when relevant, direct-page bounds and possible
stack overlaps before committing. High table reads use the mapper.
Closed multiply sequences can forward their product when every use
has a complete definition on every incoming path. The final latch,
product and hardware access count stay visible. A divide or an incomplete
definition retains the ordinary bus operations.

A separate scatter plan can consume a sequence of fixed-size records
terminated by a sentinel. It preserves ordered overlapping writes, the
saved index bytes and the secondary output cursor. On a failed record
guard the original header resumes at that record. Earlier records stay
committed. A zero result here can include such partial progress.

For targets where the mapper can copy a contiguous record more cheaply
than individual word reads, compile the generated `compact_v2.c` with
`-DSNESRECOMP_HAS_ROM_SPAN=1` against the matching runtime. The default
is 0. The span reader checks the mapper, ROM shadowing, guest bank end
and physical extent before copying. Otherwise the helper keeps its
ordinary reads. Measure both choices with identical generated sources.

Two additional passes imply `algorithm-loops` and can be combined.

* `algorithm-fill` lowers an invariant store in a counted traversal.
  The proof includes the initial index, stride, terminal flags and the
  full write window. A little-endian host can select aligned halfword
  stores for an even stride. Odd addresses, other byte orders and
  unsupported targets retain byte stores. Define
  `SNESRECOMP_DISABLE_ALIGNED_FILLS` to force that path.
* `algorithm-dispatch` recovers a finite set of computed near returns
  from masked accumulator arithmetic followed by a direct-page store,
  PEI and RTS. Every command needs a typed destination. The component
  needs one common exit with the original local continuation available
  at the selected entry. The pass verifies stack depth at joins,
  proves that stores cannot clobber guard bytes and enumerates all byte
  values through the mask, shifts and optional binary addition. Entry
  checks validate pointer pages, status, the active paired driver and
  dispatch observers. Only an absent mirror bank with the same canonical
  owner can share its table. Execution keeps the live program bank,
  ordered memory accesses, stack bytes and final dispatch row. Ordinary
  dispatch handles unproved cases. The runtime and generated code must
  be rebuilt together to provide `sr_command_frame`.

The new passes do not turn profiling data into entry lists or
specialization rules. The caller still supplies the ordinary decode
configuration. Existing activation, tracing and observer guards apply.

In `State`, inspect `Kind`, `Algorithm`, `Scatter`, `Fill` or `Dispatch`, the owner, header
and continuation, and the linked `Helper`. A candidate count can include
several decoder contexts sharing one body. Check both link results and
actual entries before interpreting a count as work saved. For a timing
comparison, freeze the inputs, compiler options, hardware model, replay
window and validation criteria. Compare cost per completed update, and
report code size and displayed frame rate separately.

## Graph state elimination

Use `-fgraph-state` with a full compact shipping
regeneration. The pass applies to ordinary routines, including straight
lines, forks, joins and cycles. It needs neither a loop match nor a
profile. Packed and native output use the same analysis before placement.
With both `live` and `graph-state` enabled, one solver attributes first-round
edits to `live` and additional edits to `graph-state`. Running `live` alone
stops after one round of rewrites. Running `graph-state` alone counts all
rounds under that pass. Use [`ir_operations`](BUILD_FLAGS.md) to measure
the combined effect on the final variants.

The shared IR solver unions the requirements of all successors. Each block
adds its own reads and removes only fields it definitely overwrites. The
analysis distinguishes N/Z/C/V mirrors from the corresponding packed P
bits, preserves the high byte of A on narrow writes and keeps the flag
that decides a branch. Unknown instructions, unverified edges, ordinary
calls and observable accesses require the full incoming state at that
point. Polls, hooks and special entries retain conservative boundaries.

Deleting a pure instruction can remove the last read of another value.
The ordinary pass solves again until no further definition disappears.
An erased instruction keeps its slot through the last round. This preserves
a verified fallthrough even when all instructions in the block disappear.
Blocks that started empty or had unknown exits remain conservative.
A rejected rewrite retains its inputs. The pass never erases a memory
access or a public entry label. Instruction pairing runs after convergence.

To try guarded state localization as well, enable both passes.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  --compact-code --profile=shipping -fregion-state -fgraph-state \
  --loop-region-report build/state.json
```

Cross-call loops have first choice. The remaining graph can form
stack-neutral local segments, including call-free loops and multiple
continuations. Each segment stops before an unsupported block and can
resume ordinary execution at that block's original label. Later segments
can start after the observer. Internal cycles that would make the write
log unbounded return through public labels. For each normal exit the
compiler intersects the fields possibly written on incoming paths with
the state needed at the destination. Failed memory checks still roll back
the current iteration and publish the last complete snapshot. The runtime
guards and build requirements in [whole-region state](#whole-region-state)
apply to these helpers as well.

The compiler charges straight-line and branching candidates for guard
setup, field transfers, duplicate instructions and rollback work. This
heuristic does not enforce a memory budget. Guarded code coexists with
the ordinary fallback. Check linked size before deployment.

### Reading the graph report

* `Nodes[].State.In` and `Out` are IR field masks for the ordinary graph.
  `Removed` counts eliminated field definitions, with a packed P update
  counted once and its mirrors separately. `Cross` counts the subset that
  needed successor information. `Cascade` counts removals in later rounds.
  `Erased` counts complete instruction records. Zero counters are omitted.
  These facts describe the discovery graph after variant pruning, before
  final template selection, folding and linking.
* `Loops[].Check.Result` explains the cross-call decision. `Cut` and
  `CutPC` record the first stopped arm and its block address. A sibling
  can still succeed. A `no-call` loop can still get a local helper.
* `Segments` counts local root decisions, including cost rejections.
  Local plans have `Kind` set to `linear`, `branch` or `loop`. For these
  plans the edge value `-2-i` selects `Exits[i]`. Each exit has a node,
  typed key and `Dirty` mask. Helper result zero uses the entry fallback,
  while result `i+1` resumes at that exit.
* Count distinct original node IDs across ordinary rewrites and guarded
  bodies. Adding their field counts can double-count the same guest work.
  Check final definitions and guard sites separately. Static coverage
  alone cannot establish which paths run or how often they complete.

## Reducing repeated generated code

Use `--compact-code` with either `v2regen regen` or `snesbuild regen` to
generate smaller native binaries. The default build keeps its existing code
generation. Build the compact output with the matching snesrecomp-go runtime.

```sh
snesrecomp-go/build/v2regen regen --rom game.sfc --cfg-dir recomp \
  --out-dir build/gen-small --allow-stubs --compact-code
```

Compact mode considers every decoded opcode and factors the larger,
straight-line instruction expansions into shared native helpers. It binds
addresses and immediates as typed operands, keeps decimal arithmetic in
shared helpers, and uses shared width-dispatch tables for eligible direct
calls. It shares equivalent function bodies and terminal blocks, and stores
the differing operands of matching blocks in compact read-only records.
Sibling M/X entries can share a function when the compiled layout agrees.
The entry mode selects only the instruction runs that differ. Each public
entry keeps its identity, and status changes inside the function still use
the existing CPU state and control flow.

Compact mode also builds a typed routine graph before C emission. The graph
records branch destinations, call continuations and return-frame ownership.
Matching closed regions can share one native body even when an owner enters
through several labels. Each entry supplies its stack and return context.
Computed transfers and owner-specific contracts still use the native paths
that handle those cases.

The emitter can use one native call for a frequent three-instruction
template. Typed operand slots carry immediates and directly computed
addresses, while bus operations keep their original order. The local IR
pass also removes N/Z updates overwritten before a bus access or another
observable effect within the same guest block.

For optional instruction packing, supply `compact-hot-pcs.txt` in the
configuration directory. List one six-digit hexadecimal guest block PC per
line, with optional `#` comments. A [static region inventory](#inventorying-code-regions-before-paging)
and `cache-plan` can inform the selection. Replay coverage is optional and
cannot establish that unobserved code is dead. Regenerate with `--compact-code`.
The listed blocks retain native execution. The emitter can store eligible
straight-line runs from other blocks as shared read-only instruction and
operand records, including simple instructions that would otherwise be inlined.
A shared executor applies those records in order and checks the watchdog at
block entry. The call site supplies the guest PC to tracing, so records can
share bytes across addresses. The generator sizes each operand slot by the
values it carries and pools exact records and suffixes. Native code owns
branches, calls and returns. Instructions
with multiple unsequenced indirect bus reads retain their original emission.

Packing adds runtime dispatch work in blocks that the profile missed.
Measure frame times with representative replays, including scenes outside
the profile coverage. Without the optional profile, compact mode uses its
native sharing passes. Authored call-width overrides retain precedence, and
the runtime entry registry still exposes its usual variants.

The flag enables shared return blocks, outlined entries and paired-tail
transfers, block-local call-width pruning, and the sharing passes described
below. A follow-up sharing pass checks the rewritten banks and helpers for
new matches. Compact helpers are shared across banks, so this flag requires
full regeneration. Include the generated `compact_v2.c` in the build along
with the generated bank units. Regenerating the full project with the flag
disabled removes the compact support files.

Measure both linked code size and target runtime speed. Sharing trades some
inlined code for helper calls and read-only operands.

See [IR optimization before packing](IR_BEFORE_PACKING.md) for the opt-in
`-ftuned-ir` and `--experimental-dsp1-projection-ir` experiments.

### Compact shipping profile

Put a JSON string containing `"shipping"` in `compact-code.json` in the
configuration directory to select the shipping profile with `--compact-code`.
The same configuration can still generate a regular build with the flag off.
The profile removes entry and call-site diagnostics
and specializes transfers whose complete 8-bit or 16-bit address range
resolves to WRAM. It retains guest return addresses, dispatch entries and
hard missing-width guards.

The runtime follows the profile where it can. Plain return sites pass no
function name, and with `SNESRECOMP_MINIMAL_ACTIVATION_STACK` the activation
stack records its depth alone, so each function exit is one decrement.

Compile both the generated code and the runtime with
`SNESRECOMP_COMPACT_SHIPPING=1` and tracing disabled. The generated
`compact_v2.h` advertises this requirement with
`SNESRECOMP_COMPACT_SHIPPING_OUTPUT`. Use the profile for ports that do not
read names from the recompiler call stack and do not subscribe to WRAM write
events. The shipping runtime rejects memory subscriptions that could observe
WRAM. Projects that rely on these capabilities can use compact mode without
the profile file.

### Experimental direct-call graphs

Use full regeneration with the compact shipping profile, direct routes and
one cumulative set of semantic passes. All three additions are opt-in.
Each line below supplies arguments for one regeneration.

```text
--compact-code --profile=shipping -fdirect-routes -ffusion -fcalls -fscalars
--compact-code --profile=shipping -fdirect-routes -ffusion -fcalls -fgraphs
--compact-code --profile=shipping -fdirect-routes -ffusion -fcalls -fpartial
```

* `scalars` allows composed register increments and standalone accumulator
  shift runs in the decision and guarded WRAM planners and call summaries.
* `graphs` includes `scalars` and collects summaries for complete acyclic
  routines. `calls` requests actual call helpers. Without it, summaries alone
  do not replace a call.
* `partial` includes `graphs`. If complete coverage fails, it walks local
  predecessors of each literal return. One verified subset can run ahead
  of the ordinary call. It prefers more proven paths and then a shorter
  body, using stable block order to break ties. No replay input is used.

Graphs require a single M/X mode, exact local edges, one return kind and
validated scalar operations. At most eight blocks, twenty body instructions,
sixty-four successful paths and three distinct WRAM bounds are accepted.
Every path carries its own index updates from entry. Branches that rejoin
must pass all incoming address checks. The existing straight-line helper
keeps its eight-step limit. There is no loop unrolling or nested call in
a shortcut. Hooks, observers and unsupported activations keep their original
execution. The graph helpers require latest-block tracing, a fast shipping
WRAM bus and the same reduced activation and diagnostic settings as calls.

The helper checks the dispatch route, live widths, stack, arithmetic mode
and WRAM before any write. It materializes the guest return bytes before
the first read because a direct-page read can alias them. Partial graphs
stage register writes privately and forbid every path from a guest store
to a fallback edge. On fallback they restore the saved return bytes and
restart the ordinary call. On success they publish the final block and
outputs. Full graphs have no post-entry fallback.

The generated header counts distinct guest call PCs under
`SNESRECOMP_SEMANTIC_CALL`, `SNESRECOMP_SEMANTIC_GRAPH_CALL` and
`SNESRECOMP_SEMANTIC_PARTIAL_CALL`. A PC may use different paths at
different widths. Counts overlap and precede linking and runtime checks.
Use the [IR coverage audit](IR_OPERATION_AUDIT.md) to check composition.

### Experimental register and flag liveness

Enable these passes on a full compact shipping regeneration. They are
opt-in. The following command-line fragment combines them with the
direct-call experiments above.

```text
--compact-code --profile=shipping -fdirect-routes -ffusion -fcalls -fpartial -fprofit
```

* `live` propagates register, flag and packed P-bit requirements backwards
  through known local edges to a fixed point. It can omit dead assignments,
  simplify compare, logic and bit tests, and remove an entire pure instruction
  when every result is dead. It preserves the high byte of A during narrow
  writes and keeps the shared binary and decimal ADC/SBC implementations.
  The pass runs on composed IR before native selection and record packing.
  Unproven edges, hooks, polls, stack operations, bus accesses and observable
  stores conservatively expose CPU state.
* `boundaries` includes `live`. A shared region analysis finds which values
  must be available on entry and which fields may have changed on each
  exit. It accounts for alternate entries, joins, local loops and restarts.
  It applies to enabled call helpers, decision graphs, checked WRAM regions
  and native spans. Selected whole runs use the existing locals proof.
  A partial call may defer writing return bytes until after one register-only
  decision when the successful arm cannot subsequently decline. A possible
  stack alias keeps the eager push and rollback. Recurring producer/consumer
  pairs can forward a temporary directly into a consumer in native code or
  a packed handler while retaining any observable register write.
* `profit` includes both passes. This static heuristic charges for input and
  output fields, guards, duplicated code and work before an ordinary-call
  restart. A failed screen keeps the original implementation. It also
  limits extra flag masks and ranks reusable patterns by distinct guest
  instruction addresses per estimated cost. At least twelve sites and twice
  the estimated cost are required. At most three new write patterns and
  three new forwarding patterns share the existing eight-pattern budget.
  When rewrites can expose or displace templates, the compiler repeats
  selection on the transformed IR. Each trial starts from the same input
  with the current selection. Ranking stops once the selection stabilizes.
  From the eighth recount onward, the compiler only drops candidates to
  prevent oscillation. Trial edits stay out of the final counts.
  These are relative costs. No execution counts or target timings are inputs.

The three passes do not request call graphs, WRAM regions or promotion
budgets on their own. Use the existing flags to enable those paths.
The header counters prefixed with `SNESRECOMP_SEMANTIC_STATE_` count distinct
guest PCs. `PACKABLE` and `PAIR_PACKABLE` refer to blocks eligible for packing
before final selection. They cannot measure executed records. `CROSS` counts
rewrites that differ from a block-local proof, `ERASE` counts removed pure
instructions, and the `REJECT` counters describe static filtering. Counts
can overlap across widths. Recheck the linked handler size and record
allocation because a shorter operation can still add a dictionary entry.

### Experimental nested calls, counted loops and private continuations

These switches are opt-in on full compact shipping regenerations. For a
cumulative comparison, start with the same placement and packing settings
and add one `-fNAME` override at a time.

```text
--compact-code --profile=shipping -fdirect-routes -ffusion -fcalls -fpartial -fprofit -fnested -floops -fchains
```

* `nested` implies direct call summaries, scalar graphs, liveness and
  boundary analysis. It also requests `-fdirect-routes`. After variant
  pruning, the compiler resolves direct calls bottom up. Each round reads
  the previous round's immutable summaries. A complete child with matching
  RTS/RTL and stable M/X can resume at a unique matching width at the
  post-call PC. The compiler checks every path in the combined graph again,
  including index changes across a call. It emits the real return bytes at
  their original points, including bank bytes for long calls. A guard
  checks the additional stack depth before any write. Recursion, partial
  children, unsupported effects and uncertain resumes retain runtime calls.
  The combined graph keeps the existing limit of eight blocks and twenty
  scalar instructions. Guest calls use the same boundary at a native site
  and immediately after a packed run.
* `loops` implies scalar analysis. It recognizes an unconditional path
  ending in an X or Y step and BNE, an immediate index comparison and BNE,
  or a downward step and BPL. A counted path covers at most eight blocks
  and 24 body instructions. A guarded native helper can precede a native
  body or its packed fallback. It checks the guest mode, trip count,
  address range, stride and wrap before the first write. It carries scalar
  state across iterations and can set the final index flags once. An
  uninterrupted uniform byte fill with a proven contiguous range becomes
  one `memset`. Other eligible memory operations retain their original order,
  including overlapping reads and writes. Hooks, observable polls, uncertain
  address spaces and unresolved control flow prevent the shortcut. Guard
  failure takes the original path with no partial memory effects.
* `chains` enables packed local flow. The compiler records incoming edges
  during discovery and checks the actual lowered transfers again during
  emission. Both ends of a packed join must have one observed owner
  each. Native helpers can still be shared when every owner agrees on
  the predecessor. A private continuation can contribute its first run, including a
  run ending at a native branch, call or return. Internal branch targets
  are rebased without changing the original record. A pair of native
  instruction helpers can instead share one native call. Both forms keep
  the intermediate block trace and watchdog point. Additional incoming
  edges, exposed entries, width changes, implicit host fall-through and
  inserted hooks block a join. Mixed native and packed boundaries retain
  their existing transfer. Native joins also work without a packing profile.

The guarded loop and nested graph shortcuts require latest-block tracking,
the shipping fast bus and disabled tracing and watchdogs. Nested graphs also
need the existing fast WRAM call configuration. The fallback handles other
runtime configurations. The passes use guest IR and static ownership. No
game identifiers, game addresses or recorded execution counts are needed.

The regeneration log reports how many nested caller variants could be
summarized before the ordinary call cost check. In `compact_v2.h`,
`SNESRECOMP_SEMANTIC_NESTED`, `LOOP_NATIVE`, `LOOP_PACKABLE`, `FILL`,
`CHAIN_NATIVE` and `CHAIN_PACKED` use the same prefix and count distinct
guest PCs before final sharing. Classifications can overlap. Compare
surviving calls, payload sizes and generated objects separately. Guarded
fallbacks remain resident and a joined run can add an entry marker.

### Experimental block entries and nested call diagnostics

Use `-fentries`
for a full compact shipping regeneration. It also works by itself. Keep
`-fpacked-flow` or `chains` to form packed graphs. Neither
the ordinary generator nor `--compact-code` alone enables this pass.

The IR walks backward from mandatory PC updates. A local block can skip
its update when it has no synchronous observer and every path reaches a
later update first. Register operations, direct physical WRAM and checked
local transfers can qualify. Bus accesses, hooks, guest calls, returns,
unknown control flow and unproved cycles keep their anchors. The emitter
checks the lowered transfers, resolves packed offsets after removing
markers and preserves the normal pricing of native code sharing. Every
owner of a shared fragment must permit the same edit. The generated
`SNESRECOMP_SEMANTIC_ENTRY_NATIVE`, `ENTRY_RUN` and `ENTRY_INTERIOR`
counts use the same prefix and record distinct selected guest PCs before
final sharing. Count final markers separately for a size comparison.

The program must only need the latest block at synchronous observation
points. An asynchronous PC sampler can see the previous anchor during a
skipped block. Use `SNESRECOMP_COMPACT_SHIPPING=1`,
`SNESRECOMP_BLOCK_TRACE_MODE=2` (latest) and set `SNESRECOMP_TRACE`,
`SNESRECOMP_TRACE_RECORDER`, `SNESRECOMP_WATCHDOG` and
`SNESRECOMP_COUNT_WATCHDOG_HEADERS` to zero. Regenerate without `entries`
for every-block history, watchdogs or instrumentation. The generated
header rejects incompatible builds because elided records are absent.

With `nested`, the generator reports the first failed proof per remaining
caller after the last bottom-up round. It follows missing children by
exact address and M/X to report terminal obstacles and distinct endpoint
variants. A terminal category describes the first structural obstacle
found. A routine may have several. For example, a child can exceed the
graph budget and contain an unmodeled write. The census neither relaxes
the proof nor predicts the gain from raising a limit.

### Experimental call proofs

Use `-fproofs` during full regeneration with `--compact-code --profile=shipping`.
It requests `-fdirect-routes`.
It includes `nested` and its prerequisites. It can be combined with
`entries`, `profit`, `loops` and `chains`. It does not change the shipping
defaults or use game addresses or execution counts to select patterns.

The callee analysis works on a private copy of the IR. Calls at a native
site and calls after a packed run use the same checked helper. The ordinary
call stays available for guard failures and instrumented builds.

* Follow local REP/SEP changes to M and X only. At a direct call require
  the exact child, a matching frame, and a unique continuation at the
  proved width. Every admitted return restores the entry widths. The
  original dispatch rows and guarded variants remain in place.
* Admit fixed single-block loops with a unique literal index initializer,
  an exact step, a proven exit within 256 iterations and preflighted
  addresses at every step. The loop body is emitted once. The special
  load/compare/store cycle can scan up to 256 elements in ordinary WRAM.
  It declines on wrap, overlap, a missing terminator or an unsafe write.
  The scan sees the guest return images. A failed scan restores them before
  the ordinary call. No earlier guest store may need to be undone.
* Track exact index constants. High absolute accesses require a live
  WRAM data bank ($7E or $7F) and no bank crossing. Direct-page and
  physical WRAM accesses keep their own bounds. Only a uniquely owned
  straight edge inside a guarded copy can share a temporary across blocks.
  In ordinary code, indexed physical read forwarding requires safety for
  the entire index range.
* Balanced, statically sized A/X/Y saves and pulls use actual stack bytes.
  The proof accounts for intervening return images, checks peak depth and
  rejects underflow, divergent depths and unbalanced exits. Changes to
  the data bank, direct page or stack pointer and unproved status restores
  stay on the ordinary path.
* Native templates can include BIT. Whole packed runs can keep the final
  N/Z of a checked INC/DEC in locals. Both bus accesses still observe the
  real CPU, including changes to the index made by a read hook.

The header's `SNESRECOMP_SEMANTIC_PROOF_*` counts are distinct guest call
addresses by feature. One address can satisfy several checks. The nested
log counts caller variants at the end of the fixed point. Neither measure
counts executions or successful runtime guards. Measure generated object
size as well as sites before choosing this option for a constrained build.

### Sharing checked calls

Use `-fshared-calls` for a full compact shipping generation. It implies
`proofs`, `share-call-exits` and their prerequisites, including `direct-routes`.
This option is off by default.

Both native sites and call boundaries after packed runs use the same
checked helpers. Existing eligibility and cost checks run first. No new
packed opcode, runtime switch or game-specific input is required.

* Revisit the composed IR until WRAM forwarding and register and flag
  liveness stop changing it. Keep the original guards. Only cross a
  uniquely owned straight edge for forwarding. Include both successors
  and the branch condition in the backwards proof. Keep the full state
  live at returns, retries, copies, loop boundaries and unknown effects.
* Share the frame check for widths, stack capacity and depth, decimal
  mode, data bank and a simple indexed bound. Additional address checks
  still run locally before the first push. Keep the existing rollback
  or deferred push for helpers that can retry after entry.
* Bind typed immediates, WRAM offsets, frame checks, nested return words
  and final trace PCs. Group exact matches of the parameterized lowering
  after unused helpers have been filtered out. Keep constant fields in
  the body. Fold columns with a constant unsigned difference across
  every member. Pass one varying word directly or use a read-only row
  for several words. Unmatched helpers keep their original call signature.
* The ordinary call remains available on a failed guard. Share the
  exceptional return path after the callee finishes. A negative result
  continues in the caller. A nonnegative result pops one activation and
  propagates the return code.

`SNESRECOMP_SHARED_CALL_MEMBERS` counts the original helpers replaced and
`SNESRECOMP_SHARED_CALL_FAMILIES` counts the resulting shared bodies.
`SNESRECOMP_SEMANTIC_CALL` counts distinct guest PCs. Compare the actual
sites, generated code and read-only data together before measuring speed.

### Experimental indexed call loops

Use `-fcallbacks` for full compact shipping regeneration. It requests
`shared-calls` and its prerequisites, including `direct-routes`. Link
the matching runtime. The generator uses only the typed local graph
and the existing entry and transfer contracts.

* An indexed JSR uses one shared boundary even when the surrounding
  instructions stay packed. Push the return word before reading the live
  PB/X table. Forward the selected leaf through paired dispatch only
  while PC, widths and observer state agree. Preserve missing-target
  diagnostics, return scope ownership, moved returns and parked waits.
* Find same-width components of 2–16 blocks and 5–56 instructions. Cut
  at the indexed calls and require a common restart, all four exact
  post-call landings and an acyclic body with an ordinary exit. An
  unobserved unconditional jump may close the loop. Preserve every
  original entry, poll, hook and alternate decode. Keep the original
  packed or native path for a guard failure.
* Carry scalar registers and flags through the private copy. A path
  containing stores must prove every remaining address up to the call
  before its first write. A wide register transfer can preserve an index
  bound. Reject unproved indices and partial writes. Forward a proven
  repeated WRAM read along a straight path, retaining the guards from
  the original instructions. Commit on every side exit and before the
  call. Reload state and recheck guards on return. After 32 iterations
  resume the original head. This bound limits speculation per entry.
* The loop helper requires fast bus level 2, compact shipping, latest
  block tracing, no watchdog or tracing, native CPU mode and valid
  widths. Arithmetic requires binary mode. Other configurations use
  the original head. No new packed opcode is needed.

`SNESRECOMP_SEMANTIC_INDEXED_CALL` and `SNESRECOMP_SEMANTIC_CALLBACK_LOOP`
count distinct call and loop head PCs. `CALLBACK_PACKABLE` and
`CALLBACK_NATIVE` count member PCs by input policy. `CALLBACK_FORWARD`
counts heads with a forwarded read when any qualify. The counters
measure static opportunities. Check emitted bodies and runtime entries
separately. Exercise the host fixtures with the following commands.

```sh
go test ./internal/ir ./internal/codegen ./internal/emitter -run Callback
cmake -S runtime -B build/callback-tests -DBUILD_TESTING=ON -DCMAKE_C_FLAGS=-DSNESRECOMP_COMPACT_SHIPPING=1
cmake --build build/callback-tests --target snesrecomp_runtime_cpu_infra_test
ctest --test-dir build/callback-tests -R '^snesrecomp_runtime_cpu_infra$' --output-on-failure
```

### Experimental video passes

Use full regeneration, `--compact-code` and the shipping profile. Add
either or both passes with `-fNAME`.
Both default to off. For example, in a configuration with no other passes
use `-fbeam-polls -fppu-writes`. Rebuild the runtime
and generated units together. Neither pass needs a game address list or
a recorded playthrough.

**Beam status polls.** `beam-polls` checks the typed body and the exact
taken edge of a self-loop. Eligible loops test one absolute byte at
`$4212` using `BIT` or `LDA`, optionally masking the load with immediate
`AND` or testing it with immediate `BIT`. The proof includes the fused
load-and-mask form. Guest `-O2` and `-O3` enable this pass for compact
shipping output. A fresh byte load followed by `LSR A` and a carry
branch also qualifies. A rotate consumes the old carry and is excluded.
Promoted local loops may also read through an explicit hardware bank.
Repeating an identical status byte must leave the
same register and flag effects. The first read and the read that can
change the result run through the usual bus.

The runtime can combine intermediate reads strictly before HBlank,
the next line or a change to automatic joypad busy, whichever comes
first. It advances the shared beam and charges every hardware access.
It needs `SNESRECOMP_COMPACT_SHIPPING=1`, latest block tracking, no
tracing or recorder, and both watchdog and header counting off. A
different bank or accumulator width, a hardware read hook or register
or block observers leave the original loop in control. Ordinary code also
declines when checkpoints can run. A local backedge in promoted code has
no checkpoint in latest-block mode. Its guard checks the bank actually
used for the load and rejects nested observers.
This relies on the runtime's synthetic beam model.

**Ordered PPU writes.** `ppu-writes` selects straight-line runs of at
least four accumulator byte loads from low WRAM followed by stores
to fixed PPU ports in `$2101–$2133`. The loads must share a base and
index. Zero stores can occur between or after the pairs. The planner
checks the connections between values, keeps the final accumulator
and status update and stops at control transfers. Selection precedes
native macro and packed run formation. The emitter keeps the original
instructions behind a single guard, using the packed form where possible.

The fast path requires compact shipping, tracing and recorder off,
native CPU mode, an 8-bit accumulator, a mapped data bank and no
conflicting observers. It checks the entire address range before any
write. Every transfer still calls the PPU in program order. Neither
repeated writes nor zero writes are redundant on latch registers.
Display control (`$2100`), audio, DMA and reads from arbitrary bus
locations are excluded.

The `SNESRECOMP_SEMANTIC_BEAM_POLLS` and `SNESRECOMP_SEMANTIC_PPU_WRITES`
definitions in `compact_v2.h` count distinct selected guest sites.
A definition is absent when no site matched. Check the linked code and
benchmark separately to learn whether the guards succeed in practice.
The [video tests](IR_OPERATION_AUDIT.md#guarded-video-operations) cover
both passes.

### Experimental interrupt frames

Use `-finterrupt-frames`
for a full `--compact-code` regeneration with the shipping profile. Rebuild
the runtime too. The pass is off by default. For a configuration using
only the video and interrupt passes, use
`-fbeam-polls -fppu-writes -finterrupt-frames`.

The planner starts at native interrupt vectors. It recognizes a direct
handler, a long jump into another bank and a short wrapper consisting
of a long call followed by RTI. Bank aliases use the same ownership map
as code generation. PHK still pushes the live program bank. The planner
follows local branches and call continuations to compare the register
order and widths at each normal return. An unresolved jump prevents
a complete match. A local save or a separate restore ending in RTI
can still qualify independently.

The emitter groups at least three adjacent stack operations of known
width. It reserves only those spans in the typed IR so packed runs,
native helpers, beam polls and ordered PPU writes can use the rest of
the block. Mode changes stay in place. The pass preserves the real
stack bytes, including changes made inside the handler. It skips
intermediate flag writes only when PLP or RTI overwrites them. Calls,
dispatch, interrupt entry and return bookkeeping remain in effect.

Each group checks the live stack before its first access. It needs
`SNESRECOMP_COMPACT_SHIPPING=1`, native CPU mode, the entire range in
the low WRAM mirror, tracing and recording disabled and no conflicting
observers. The original operations run on a failed check. The save and
restore checks are independent, so a handler can change the stack pointer.

The following definitions in `compact_v2.h` count distinct guest sites.
A zero count omits the definition. They describe static selection and
cannot tell you how often a runtime check succeeds.

| Definition | What it counts |
| --- | --- |
| `SNESRECOMP_SEMANTIC_INTERRUPT_WRAPPERS` | Direct long call followed by RTI at a vector |
| `SNESRECOMP_SEMANTIC_INTERRUPT_PAIRED` | Handler entries whose local normal exits match the saved registers |
| `SNESRECOMP_SEMANTIC_INTERRUPT_SAVES` | Emitted groups of stack saves |
| `SNESRECOMP_SEMANTIC_INTERRUPT_RESTORES` | Emitted groups of stack restores |

See the [composition tests](IR_OPERATION_AUDIT.md#interrupt-frames) for
the guard, return and cross-pass checks.

### Experimental interrupt routes

During a full `--compact-code` regeneration with the shipping profile, add
any of these passes with `-fNAME` and rebuild the runtime.
All are off by default. They support both compact route layouts and native
and packed bodies.

| Pass | What changes |
| --- | --- |
| `interrupt-dispatch` | Exposes a guarded vector lookup to the adapter |
| `interrupt-phases` | Specializes indexed phase tables and fixed low WRAM pointer reads |
| `interrupt-calls` | Specializes eligible direct JSR and JSL sites in handlers and their children |
| `interrupt-routes` | Enables all three above, independently of `interrupt-frames` |

For example, `-fbeam-polls -fppu-writes -finterrupt-frames -finterrupt-routes`
enables both video passes and all interrupt passes. To reuse existing call
helpers, replace `interrupt-routes` with `interrupt-dispatch,interrupt-phases`.

For `interrupt-dispatch`, if an adapter currently calls `cpu_dispatch_pc_from`
to deliver an IRQ or NMI, include `compact_v2.h` and change only that lookup.
Keep interrupt timing, register setup, stack preparation and return handling in place.

```c
#if defined(SNESRECOMP_INTERRUPT_ROUTES)
    return sr_compact_interrupt_from(cpu, vector, stack, source);
#else
    return cpu_dispatch_pc_from(cpu, vector, stack, source);
#endif
```

An adapter that already calls a fixed handler directly can keep doing so.
The generated switch binds exact hardware vectors to public rows. The
runtime rechecks the registry and live M/X slot, respects observers and
pending continuations, and uses the existing dispatcher on a miss. The
selected handler still runs through the usual entry and tail-call logic.

The IR walk follows local continuations and recognized phase tables at the
vector or its wrapper body. One discovery pass also selects direct callees
and table targets for inspection on the next emission. A child can have
ordinary callers, so each specialization keeps its own runtime checks.
Earlier proven call helpers take precedence. An unresolved indirect target
remains dynamic. A fixed low WRAM pointer only simplifies the word read.

For a resolved `JSR (abs,X)` the selector uses the existing two-byte table
convention. Direct JSR and JSL sites keep their return owner. Both paths
check the live width, target slot and stack before writing real return bytes
in low WRAM. Unsupported states use the original helper. Unwinds, parked
waits and tail calls keep their original propagation rules.

The `SNESRECOMP_SEMANTIC_IRQ_` definitions in `compact_v2.h` count selected
guest sites. `VECTOR` counts bound vectors, `PHASE` counts table selectors,
`POINTER` counts fixed pointer reads, and `JSR` and `JSL` count direct call
sites. Zero counts are omitted. Measure dynamic hits and costs separately
before enabling this option on a target.

### Experimental interrupt register programming

Use `--compact-code` with a shipping configuration and the matching runtime.
Enable either pass or both. For example,
`-fppu-writes -finterrupt-frames -finterrupt-dma -finterrupt-registers`
keeps dedicated WRAM-to-PPU groups and interrupt saves in place. The new
passes work independently of `interrupt-routes` and need no adapter changes.
Both default to off.

| Pass | Eligible span | Counter suffix |
| --- | --- | --- |
| `interrupt-dma` | At least two stores with at least two DMA setup bytes in `$43x0` through `$43xA` for channels 0–7. A span can include PPU and timer setup. | `IRQ_DMA` |
| `interrupt-registers` | A pair to the same address or at least three stores to PPU `$2101–$2133` or timers `$4207–$420A`. | `IRQ_REGISTERS` |

The compiler walks resolved direct calls and phase table edges from interrupt
roots after variant selection. It can reach a shared subroutine several calls
deep. This only selects candidates. It makes no assumptions about the
caller, the active DMA channel or the value of a RAM dispatch pointer.
The separate interrupt call pass retains its one-child limit.

Within a basic block the matcher accepts immediate values, register stores
and proven low WRAM sources, including load/store pairs already fused by
an earlier pass. One generated helper checks the live CPU mode, relevant
widths, bank, source ranges and observers before any effect. A failed check
runs the original operations. Native and packed blocks use the same plan.
When an overlapping `gathers` span requires bank `$7E` or `$7F`, the compiler
can keep that path and try the contained register group on a guard miss.
The live bank selects which interpretation is valid.
The fast path requires `SNESRECOMP_COMPACT_SHIPPING=1` with tracing and the
trace recorder off.

Adjacent DMA bytes can share a word write. Original access counts still
drive the runtime clock. PPU latches receive every byte in order, even
when the value repeats. The pass stops before transfer starts (`$420B`,
`$420C`), display control, APU and WRAM ports, or any unsupported access.
A transfer sees the final CPU state and runs through the usual bus path.

Look for `SNESRECOMP_SEMANTIC_IRQ_DMA` and `SNESRECOMP_SEMANTIC_IRQ_REGISTERS`
in `compact_v2.h`. Each counts distinct guest start addresses. A missing
counter means no sites. Check linked size, calls during a representative
run and time per frame before enabling either option. A helper can split
an existing packed run and still leave its fallback in the binary.

### Shared write proofs

Add `-fshared-proofs` to the regeneration command
to reuse checks in `interrupt-dma`, `interrupt-registers` and `ppu-writes`.
The switch enables no other pass. It requires a matching compact shipping
runtime and defaults to off. Both packed and native lowering use the same
typed plans.

The compiler groups consecutive plans in a single entry block. It keeps
the dedicated PPU table, DMA setup, repeated latch writes and timers in
their original order. For reads with the same direct-page and index base,
it checks the most restrictive inclusive limit once. For example, byte
reads from `D+0x20` and `D+0x23` both fit in low WRAM if `D <= 0x1fdc`.
A word at the second address lowers the limit by one. Width checks stay
where an instruction updates a register using its live width.

The proof ends at a control edge, another entry, a hook, an unclaimed
instruction, an incompatible width or a change to an index used by a
later address. It cannot cover a DMA start. All live checks, including the
bank, observer and device checks, precede the first write and clock charge.
A failed check runs the original operations for the group. A full-bank WRAM
gather can still take precedence over an I/O group when the data bank
selects WRAM. The proof never persists across handler calls or frames.

`SHARED_WRITE_GUARD` counts guest starts where two or more plans share
one preflight. `SHARED_SOURCE_BOUNDS` counts starts with fewer dynamic
source checks. Member passes retain their own site counts. A reduction in
checks can still increase linked size or cache misses.

### Optimization effectiveness

Full compact regeneration accepts `--optimization-report FILE` in either
profile. See [hook contexts and locality hints](BUILD_FLAGS.md#guest-pass-overrides-and-evidence)
for the static evidence and its limits.
Use a separate output path for each build. This writes a versioned JSON
file without changing the generated code or collecting guest data.
The `enabled` list includes implied semantic passes. For example,
`shared-calls` includes `share-call-exits` whether the request uses the
legacy semantic list or individual switches. Older reports could omit
prerequisites when only the legacy list was used. Check the optimization
manifest for requested options and skips. Use sites and linked execution
evidence to establish which enabled passes did work.
For example, run these commands in the tool checkout with a shipping
`compact-code.json` in the configuration directory.

```sh
go build -o build/v2regen ./cmd/v2regen
go build -o build/optreport ./cmd/optreport
build/v2regen regen --rom game.sfc --cfg-dir recomp --compact-code \
  --out-dir build/base -finterrupt-dma -finterrupt-registers -fppu-writes \
  --optimization-report build/base.json
build/v2regen regen --rom game.sfc --cfg-dir recomp --compact-code \
  --out-dir build/test -finterrupt-dma -finterrupt-registers -fppu-writes -fshared-proofs \
  --optimization-report build/test.json
build/optreport -report build/base.json -out build/base-static.json
build/optreport -report build/test.json -baseline build/base-static.json \
  -out build/test-static.json
```

The report separates three questions.

1. Which sites were selected? `sites` holds sorted, distinct 24-bit guest
   addresses for each semantic counter in the last emission. Look at
   `change.added` and `change.lost` in the comparison even when counts match.
   `decisions` gives the PC, M/X, lowering context, outcome and any helper for
   guarded gathers, interrupt saves and restores, and register or PPU writes.
   `elided` means that the final support set omitted the helper.
2. What did the compiler pass over? `DMA_STORE` and `REGISTER_STORE` scan
   absolute-bank stores in the relevant address ranges before run selection.
   Reasons include an unsafe port or address, an alternate entry, a disabled
   pass, a missing interrupt path and no eligible span. A store can have both
   a WRAM and an I/O arm. `stores` in the summary counts each PC, M/X and
   lowering once, joining the reasons or owners. An absolute offset alone
   cannot establish the runtime data bank. Packed and native describe the
   surrounding lowering context. A guarded helper can run native code in both.
3. How much ran? With a linked symbol file, `linked` lists guarded functions
   and `unlinked` lists emitted helpers without a matching symbol. Inlining,
   folding, section removal and separate overlays can affect this list.
   Execution counts require an external profile. Without one, `window` is
   absent and zero fields carry no evidence of activity.

For an ARM9 link, keep the exact ELF and its `nm -S` output together.
Use a runner that supports `--profile-returns` and the ARM9 profile CSV
format. The compiler and static comparison do not depend on this runner.

```sh
arm-none-eabi-nm -S build/game.elf > build/game.nm
build/optreport -report build/test.json -nm build/game.nm \
  -watch build/guards.txt -out build/link.json
# Add these options to the existing timed interpreter replay command.
# --arm9-profile build/run --profile-window 1000:2000 --profile-returns build/guards.txt
build/optreport -report build/test.json -nm build/game.nm \
  -profile build/run -out build/measured.json
```

Repeat for the other executable with a fresh symbol file, watch list and
profile directory. Use `-baseline` with its measured summary. Choose the
same input, timing model and guest boundaries. The tool checks matching
windows, symbol addresses and entry counts, but cannot establish that two
runs used the same inputs. Compare the guest state history independently.
Use only an unambiguous address map. Swappable code at one shared address
needs a profile that identifies the active image.

`families` reports linked bytes, active helpers, calls and costs. A one
means the guarded operation succeeded, zero means fallback. Unknown and
unfinished returns remain separate. A helper can serve several sites.
Do not apportion its calls among those sites or count a shared proof
again under each member pass. `successful_guards_avoided` and
`successful_bounds_avoided` multiply proven reductions by completed
successes. They estimate eliminated predicates. Check the instruction counters separately.
`exclusive` counts instructions in the symbol's own range. Inclusive
counts span entry through return and include callees. Adding a guard
to its caller would count that work twice. Use `overall` for the net change
in executed instructions, jumps, modeled cycles and cache misses.

### Experimental cache working set

Use full regeneration with `--compact-code --profile=shipping` and
either a native exception list in `compact-hot-pcs.txt` or `-fpacked-runs`.
Shipping at `-Oz` enables packed flow, families, literals and narrowing.
Use `-fno-NAME` to disable individual passes during comparisons.

- `-fpacked-flow` joins local, same-width control flow into
  one packed stream. The IR finds single-entry regions with one native
  continuation, including conditional back edges. The emitter rechecks
  actual lowered edges and rejects extra landings, hooks and waits. Each
  interior entry retains its block marker. Displacements refer to bytes in
  the final stream, after operand narrowing and span layout. Linked streams
  do not participate in pair fusion or whole-run promotion.
- A smaller list of optional hot PCs trades native bodies for packed data.
  Keep mandatory roots separate. A nonempty list enables record selection.
- `-fpacked-families` shares direct-page and
  data-bank addressing variants of the same typed operation. It keeps
  widths and bus access order, and samples registers at the access.
  Grouping normally precedes the executor split, so changing the cutoff
  preserves ranks and records even with narrow operands and literal helpers.
  An explicit placement file instead protects the first half of the
  configured fast handler count by static record frequency and disables
  automatic splitting. Indirect, site-tagged and direct work RAM accesses
  are ineligible.
- `-fpacked-literals` asks GCC or Clang to construct small
  16-bit helper arguments from two pieces and to share 256-byte bases for
  constant block pointers. Relocatable pointers and unsupported compilers
  retain the original values. Inspect the linked code and data reads.
  A compiler may still load a base from a pool.
- `-fpacked-narrow` shortens escape IDs that fit one extension
  byte, uses signed byte displacements when every use of a branch handler
  fits, and folds small offsets into shared addressing selectors. The
  emitter computes branch targets after choosing the final operand widths.
  Regenerate both records and the executor together.
- `--experimental-packed-line-bytes=N` follows PC ordering and tries to fill
  the space left in each line with one of the next 15 records. Suffixes
  travel with their owners and the image stays the same size. Use a power
  of two from 2 through 4096 with `--experimental-packed-layout=records`
  or `both` and a pool base aligned to that line size.
- `--experimental-packed-tickets` combines a constant block PC and final
  record offset into one argument. A shared entry supplies the remaining
  PC bits and runs the original block entry checks. Dynamic PCs, sparse
  groups and oversized pools retain their ordinary calls. A backend that
  moves records independently must remove the generated definition of
  `SR_COMPACT_RECORD_POOL` and rewrite the fallback calls. A fixed pool
  can instead set the macro to its new base. On targets with a separate
  executor section, define `SNESRECOMP_COMPACT_TICKET_ATTRIBUTES` to
  `SNESRECOMP_COMPACT_RUN_ATTRIBUTES` to place entries with the executor.
  To materialize only a 16-bit offset at each eligible call, define
  `SNESRECOMP_COMPACT_TICKET_OFFSETS=1` consistently in the generated
  translation units. This keeps the PC checks in the caller and selects
  one helper per 64 KiB of the pool. Verify the linked helper placement
  and measure total literal traffic on the target.

The read-only `cache-plan` command automates optional PC selection between
discovery and the final regeneration. Request `--region-report regions.json`
in the discovery run. Make a JSON array with one row per anchored PC, for
example `[{"pc":32768,"bytes":20,"candidate":true},{"pc":32800,"bytes":8}]`.
Sum the unpromoted record sizes across variants at each PC. Only flag
eligible addresses. Provide other record sizes as context for calls and
loop data. Use the same graph and configuration for both passes.

For direct calls with a source block, `cache-plan` charges the callee to that
block's PC. A loop's working set includes calls from its packed blocks
even when only some blocks can be promoted. Width variants of a PC
still share one placement decision.
For older reports without a source block, it charges that call to every
candidate block in the routine. This conservative fallback can overestimate
the working set of a loop.

```sh
go run ./cmd/v2regen cache-plan --regions regions.json --records records.json \
  --instruction-bytes 8192 --data-bytes 4096 --line-bytes 32 \
  --native-scale 6 --record-budget 4000 > plan.json
```

Merge the sorted decimal PCs in `selected` with the required roots, write
six-digit hexadecimal entries to `compact-hot-pcs.txt`, then regenerate.
The example assumes six native bytes per packed byte. Supply a factor for
your target. The global promotion budget uses original record bytes.

Loop members share one decision across overlapping width variants.
A group's instruction estimate includes selected bodies and distinct
direct callees of their enclosing routines. Its data estimate covers
remaining loop records and those callees. Missing sizes cost one line.
The score weights record bytes by a bounded count of direct call sites
and a loop bonus, divided by the sum of the two cache fractions. The
report records both estimates and each decision. These are static
heuristics. They omit unobserved indirect targets, exact linked placement,
cache conflicts and non-record data traffic. No code is pruned. Check
the linked memory limits, handler placement, output equivalence and
elapsed time independently before adopting a plan.

### Experimental local continuations

With the compact shipping profile and tuned IR, pass
`--experimental-decision-graphs=N --experimental-wram-regions=continuations`
to try short local paths in the existing positive graph budget. The default
is unchanged. The fast path requires fast bus level 2, latest-block tracing,
and disabled diagnostics and watchdogs. The generated C retains the ordinary
entry labels and fallback instructions.

The IR checks up to six blocks and twenty instructions with matching M/X
widths. It admits short read-only paths and straight-line continuations
alongside guarded WRAM stores and bounded loops. It stops at calls, returns,
unknown exits, I/O, and polling hooks. Acyclic paths combine invariant
address checks at entry. Checks depending on a modified index stay local.
On a guard miss, code saves only fields that may already have changed and
resumes at the failed block. Earlier WRAM stores must execute exactly once.
A loop carries its changed fields back to the header and exits to the
original code after at most 32 iterations.

Compare at identical graph budgets. A larger set of verified roots alone
says little about executed work or the cost of instruction fetches.

### Experimental shared native continuations

Pass `--experimental-shared-continuations=N` to a full compact shipping
regeneration to allow up to N additional shared native helpers. Zero
disables the pass. This budget is separate from `--experimental-decision-graphs`.
The generated header records a positive budget and the progress log reports
the actual helper, call site, extra entry and exit counts.

The IR looks for repeated regions with at least two distinct local exits.
It compares data operands, effective register widths, branch conditions,
internal edges and repeated destinations. Each caller maps the returned
exit number to its own labels. The emitter checks the original statements
and branch targets again after routine sharing. Alternate entries retain
their own address guards and trace PCs. A failed check commits completed
effects once and runs the original instructions starting at that block.
The same fast bus and diagnostics requirements apply as for local paths.
Selection uses static reuse and region work, independent of replay data.

Measure the generated object size and executed work together. A shared
helper still needs a fallback, an entry stub for each outside landing and
a branch for each continuation. Outlining can increase the code footprint.

### Experimental native spans

Use `--experimental-native-spans=N` with full compact shipping regeneration
to outline up to N recurring sequences inside packed instruction runs.
Zero disables this pass. The two-byte slot format limits it to 65,536
helpers. The generated header reports the number of helpers and insertion
sites in `SNESRECOMP_COMPACT_NATIVE_SPANS` and `SNESRECOMP_COMPACT_SPAN_SITES`.

After existing instruction tuning and optional record pairing, the IR
compares windows of 4 to 24 records. It requires equivalent operation
shapes, register effects, widths and operand layouts, with at least two
disjoint occurrences. It subtracts three records from
each window length for setup and multiplies the result by the number of
static occurrences. Selection uses no replay data. It stops at run
boundaries, calls, unsupported effects and unprovable addresses.

A prefix selects a helper that reads operands from the original records.
With fast bus level 2 and diagnostics off, it preflights the whole sequence,
including mode, decimal arithmetic and indexed WRAM bounds. On success it
applies WRAM accesses in order, keeps intermediate registers and flags in
locals and writes changed fields back once. On a guard miss the ordinary
executor starts at the first original record. The prefix, helper table and
native code cost space even on misses. Compare executed instructions and
resident bytes before enabling this in a memory-constrained build.

### Experimental direct calls for whole packed runs

Use `--experimental-whole-runs=N` with full compact shipping regeneration
to emit at most N shared native helpers for complete instruction runs.
Zero leaves the pass disabled. The budget counts helper bodies. One body
may replace many calls to the packed executor. The generated header reports
`SNESRECOMP_COMPACT_WHOLE_RUNS` and `SNESRECOMP_COMPACT_WHOLE_SITES`.

After routine and block sharing, the pass checks every surviving reference
to a sequence. An escaped address or unrecognized caller keeps that sequence
packed. The IR groups matching straight-line shapes of up to 24 original
records, before any pairing. Each group needs at least two direct call sites.
A fixed operand becomes a constant. Varying operands share a parameter only
if the widths and values agree across every site. The limit is three such
parameters plus the CPU pointer. Groups are ranked by static references,
counting loop sites twice and preferring shorter runs on ties. No execution
profile is required.

Calls preserve block tracing and the watchdog at the original boundary.
The helper executes the same instruction bodies in order on the live CPU,
including stack, decimal and bus handling. Its callers skip record decoding,
dispatch and the stop marker. The packer retains the handler IDs, pair choices
and operand widths established for the full input. It drops the replaced
sequences from the pool before applying any native spans to the remainder.
Check the linked size and total executed instructions together. More direct
calls reduce packed data but can increase resident code and cache misses.

### Experimental packed placement

For a full compact shipping regeneration, pass
`--experimental-packed-placement=placement.json` to `v2regen regen`.
The policy is optional. Omitting it preserves the existing ranking and
handler IDs. An example policy for a build with a direct handler table is

```json
{
  "native_units": 1200,
  "handler_swaps": 4,
  "preferred_pcs": [32768, 32784]
}
```

Use nonnegative integers. At least one budget must be positive. The optional
PCs are 24-bit block starts from a static graph. They only affect ranking.
They never add entry points, exclude variants or relax the existing width,
ownership, control-flow or operand checks. Missing PCs have no effect.

* `native_units` ranks complete, eligible shared runs after the usual binding
  checks and any enabled profitability pass. It counts a helper, argument
  setup at callers, state changes, memory and decimal operations. It favors
  loop blocks, preferred blocks and work outside the direct table. A separate
  positive `--experimental-whole-runs` limit caps the helper count as well.
  With zero units the existing whole-run setting applies unchanged.
* `handler_swaps` must fit `--experimental-packed-fast-count`. It allows
  exchanges after native selection, using the remaining packed operations.
  The first half of the direct table stays fixed. Only short IDs may trade
  places and each selected incoming body must have higher weighted demand
  and no greater estimated size than the displaced one. Control transfers,
  fused pairs and shared addressing families stay in place. Records and
  local branches use the final IDs.

The generated header reports `SNESRECOMP_PLACEMENT_*` counters. Units
estimate relative work and size. Check actual linked bytes and the target's
fast memory budget before use. Count entries at the selected bodies, their
call sites and the remaining executor when measuring a target. A higher
static score can still increase cache traffic.

### Experimental register reuse within whole runs

Add `--experimental-whole-run-locals` to a positive
`--experimental-whole-runs=N` budget to optimize inside the selected
helpers. The option is off by default. It leaves selection, helper
signatures, callers, handler IDs and packed data unchanged. The header
defines `SNESRECOMP_COMPACT_WHOLE_RUN_LOCALS` when enabled.

The IR tracks A, X, Y, packed P and the separate N, Z, C and V mirrors.
A dependency across instructions can keep a field local. An incoming value
is loaded only when needed and changed fields are written back at exit.
Live-width or narrow writes to A preserve its high byte. Narrow index
writes clear the high byte. The arithmetic helpers read carry and decimal
mode, then publish N, Z, C and V. The planner forwards a pending carry to
them and invalidates only the outputs they replace.

Only physical WRAM operations already proven by the IR can retain state
across a memory access. Ordinary bus operations observe the real CPU,
even when an address often resolves to WRAM. Preserve the original
instruction for unknown effects, mode changes, stack operations and bus
callbacks in the middle of an instruction. Reload after a possible
observer. No timing profile, game-specific constant or new runtime guard
is involved.

Measure total instructions and linked size alongside eliminated helper
calls. Expanding flag updates inside a helper can cost more code than a
shared call.

### Sharing across routines and banks

When a region appears in more than one routine, compact mode joins
identical guest states and decoded successors across the ROM and checks the
emitted blocks for exact equality. The original entry labels keep their
activation, and exits can resume at the owning routine's local labels.
This requires matching existing block boundaries. The `--region-report`
field `interior_landings` ranks additional candidates where the same guest
state starts a block in one owner and sits inside a block in another.
Its incoming-site counts describe decoded edges.

Compact mode stores closed, nonterminal indexed dispatches as tables of the
existing live-M/X routes. Exact four-slot vectors can borrow the corresponding
slots from the runtime registry. A shared helper runs the original guest stack setup, index calculation,
bounds check, and target call. The calling function owns its continuation and
handles parked and owned-unwind returns. Open transfers, absolute pointer
dispatches, and fixed-width terminal dispatches retain their existing lowering.
The pass keeps the usual M/X entry demands and safety guards.

Compact mode also shares closed routines across guest entry addresses.
The generator plans matches from
typed IR and verifies that the emitted bodies agree after relocating trace
and return PCs. A second match can carry varying typed operands in a compact
record. Every public entry keeps its original guest PC, M/X, and dispatch
identity. Routines with opaque exits, calls, or native replacements retain
their ordinary lowering. `--region-report` emits analysis independently of sharing.

Use `--ship-hooks` with compact generation to omit optional RTS dispatch
diagnostics. The live-width check and normal return fallback remain active.

Compact mode enables `-fshare-intersections`, `-fshare-resolved-dispatch`,
`-fshare-ir-routines` and `-foutline-tail-transfers` by default. Counted BRK runs retain the trace PC, watchdog check,
and hook call at each guest instruction.

Matching conditional branches can share their private fall-through work
across routines. The helper preserves each guest trace PC and watchdog check.
The caller keeps both exit labels. The pass skips branches with too little
guest work to justify a helper call, and it keeps each M/X entry available
to runtime dispatch.

Use `--rdnmi-read-sites` to pass the guest instruction PC to the RDNMI callback
for fixed-address reads that reach $4210. It works with compact and ordinary
generation. Other reads still use normal bus mapping. A game adapter that
uses this metadata must pass guest PCs for its equivalent native reads and
check the callback struct size before reading the V3 field.

[Native families](CFG_FORMAT.md#native-families)
let a project opt into omitting decoded fallback bodies when its native
replacement covers every reachable entry state. The family manifest lists
the wrappers retained for linking. Prove complete admission and test the
game with the selected family before enabling it in a release build.

## Interpreting comparisons

| Result | Meaning |
|---|---|
| `exact_match` | All modeled semantic fields agree, including a closed target set. |
| `compatible_guard` | The proven continuations fit an authored safety guard; extra guarded cases are not claimed to execute. |
| `partial_match` | Known structure agrees, but some fields remain unresolved. |
| `conflict` | Independently known fields disagree. |
| `authored_only` | The declaration has not been independently proven; it is not necessarily wrong or gameplay-reachable. |
| `automatic` | Analysis found a dispatch fact with no corresponding authored declaration. |

Candidate addresses and runtime observations are not interchangeable with
static proofs. A decoded or configured routine is not necessarily reached in
gameplay, and a matching table address alone does not prove every table entry.
Do not remove configuration solely because a report looks plausible.

## Native command-stream layouts

### Command-owned callback frames (report v31)

Immediate callback prefixes now retain a `native_frame`: command-entry Y
offset, DB provenance, carry/decimal knowledge, and saved bytes in push order.
Saved Y and saved DB are data, not implicit JSR frames. A PEA word retains its
own push site; an opaque caller stack remains below the tracked command bytes.

For an immediate target already read from an independently rooted command
operand, the analyzer can scout a bounded native callback path at M0X0.
`conditional_native_callback_path` records PCs, required branch outcomes,
matched JSR/JSL returns or an exact PEA/RTS continuation, and the final stack,
DB and cursor state (`cursor_known` qualifies the reported cursor offset).
Calls are followed with tagged native return bytes; their stack, Y, DB and
status effects are not assumed to be preserved. Shared cleanup uses the
existing saved data rather than acquiring a new routine frame.

Only `owned_native_refetch` continues a conditional stream walk: an actual
edge must reach the selector's exact fetch with no outstanding call/command
bytes, restored entry DB and a known affine Y. For example, `PLA; INC A; PHA`
can adjust a saved cursor before `PLY`. `CLC; ADC #n` additionally requires
known binary mode; plausible pointer arithmetic does not establish CLD.
Unknown branch outcomes remain separate, conditional paths. A return through
the opaque caller stack ends the query rather than inventing a continuation.

Scout decodes have **no code ownership** and never create production entries,
closed dispatch facts, configuration or HLE replacements. They assume native
memory writes do not alias the tracked stack or change ROM/mapping, and do
not prove branch feasibility, termination, live PB or root reachability.
Authored data/exclusions/body/width overrides, HLE boundaries (including
physical mirrors and known fallback interiors), conflicting decoded/scouted
instruction ownership, unknown widths/status restoration, direct stack-relative
memory, dynamic transfers and unsupported operations stop the query.

Bounds are 256 instructions/path, eight callback alternatives, eight nested
native calls, 64 tracked bytes, and 65,536 total callback instruction queries
per report. Repeated native sites stop conservatively, including repeated
calls to the same routine. The existing 32 stream-step / 16 stream-path limits
also apply. Budget exits leave work unknown; they never certify a closed set.

### Conditional data arms (report v30)

`native_data_paths` describes the non-negative arm of a recognized tagged-word
fetch. The bounded native query keeps conditional branches separate, recording
their instruction PC, taken/not-taken outcome, successor, M/X context and
native instruction path. Unknown object values and flags do not select a
canonical branch. These alternatives are not a proof of path feasibility.

A path reaching the exact decoded fetch records its adjustment relative to
fetch-entry Y. The stream walker may follow that conditional edge. `STY` or
`TYA; ...; STA` into an indexed field instead records a point-in-time
`conditional_cursor_publications` value. Saving a cursor does **not** prove
that a later invocation reads it: aliases, object lifetime, intervening native
callbacks and host/interrupt behavior remain unresolved. Such publications
never create a resumed walk by themselves.

The query examines at most 64 instructions per native path and eight native
alternatives. Stream walks retain at most 16 alternative paths per selector
and starting position, with 32 command/data steps per path. Loop detection
carries across tagged/data boundaries. A budget stop explicitly leaves the
remaining alternatives unknown; no convenient prefix is selected as complete.
Calls, status/bank/stack/cursor clobbers, missing or pruned edges, HLE/body
overrides and unsupported memory effects remain barriers.

Walk data steps use `kind: untagged_data` and include their
`conditional_native_data_path`. The ordinary text summary separates path
counts, distinct selector/start pairs, raw operand emissions, unique native
load/ROM-source pairs and distinct candidate addresses. Repeated branch
histories are not new source sites. Shared-cleanup addresses may be candidates
too; an address reference does not authorize treating a continuation as an
ordinary routine.

No production roots, configuration entries or closed dispatch facts are
created. The static database's proof requirements and generated behavior are
unchanged.

### Rooted command walks (report v29)

`command_stream_walks` joins existing `command_stream_roots` references with
native command-prefix operands. It starts exactly at each independently
identified first-fetch address; it does not scan adjacent bytes for tags or
accept census targets as stream roots. `root_references` indexes the root and
reference records in this same report, retaining their input-path provenance.
Repeated origins share one walk without being counted as new source sites.

Each step records the actual ROM command word, selected native handler and any
immediate/deferred callback operand's source address and value. Matching native
consumers supply **open candidate addresses** in their decoded PB and M/X
contexts. The live PB may be a mirror, and matching object-field offsets still
does not establish object identity or lifetime. These are conditional ROM
references, not gameplay reachability, closed target sets, or proven entries.
They are not imported by regeneration or the proven analysis database.

Commands also expose `native_refetch_paths`: at most 64 already-decoded,
single-successor instructions from the command entry back to the recognized
fetch. A `linear_native_refetch` records the complete Y adjustment for that
native path, including any decrement immediately before the next fetch. It
does not assume the command length equals its prefix's operand size. A
separately owned fetch can be reached through its actual decoded direct edge;
the query never concatenates owner prologues or decodes through missing code.

A walk continues only when all available native refetch summaries agree.
Unknown calls, conditional branches, Y/DB/status/stack changes, unsupported
memory effects, HLE/body overrides, and missing/ambiguous command bodies stop
it. Report v30 separately handles bounded data-arm alternatives as described
above. Cursor cycles and a 32-step budget terminate it deterministically.
Indexed-read/bank boundary crossings
are conservatively rejected, not truncated or assumed physically contiguous.
Native field writes remain conditional on ordinary RAM/ROM ownership and no
I/O, mapping, asynchronous, or host interference.

Verbose text uses `[COMMAND-WALK]` and `native-refetch` lines; ordinary text
reports the conditional walk count. A stopped walk may contain a useful
operand reference without proving the callback's return or subsequent cursor.
No function/configuration entry is created, and no HLE is removed.

### Deferred field callbacks (report v28)

`deferred_field_dispatches` identifies the native pattern
`LDA field,X; ...; STA scratch; ...; JMP (scratch)` at a known 16-bit
accumulator width. Each record retains the load/store/jump PCs, native path,
M/X, addressing mode, field offset, decoded program bank and the D required
for the scratch spelling to alias the bank-zero jump pointer. The target bank
remains live PB. The bounded predecessor query stops at ambiguous joins,
external entry boundaries, calls, unknown writes/clobbers and status changes.
Branch paths and potential stack/scratch aliases remain conditional.

A command prefix that loads a stream word and stores it into an indexed field
now reports `deferred_field_operand` and stops at `deferred_field_store`.
Matching field-mode/offset consumer records appear under
`conditional_consumers`. This distinguishes a deferred callback from an
immediate scratch dispatch, but does **not** establish object identity, D/DB/X
aliasing, intervening writes, stream roots, command length, callback values or
return ownership. Different address modes/offsets are not joined. Neither these
relationships nor their command prefixes become proven database facts.

Verbose output uses `[DEFERRED-FIELD]` and `deferred-field` lines. Independently,
the optional stored-target generator can inventory literal word writes to such
fields as open cold-AOT candidates; see
[experimental cold entries](EXPERIMENTAL_STORED_TARGETS.md). Data-derived stream
operands are never converted into literal roots by that inventory.

Report v20 adds `command_streams` (JSON) and `[COMMAND-STREAM]` records
(`--verbose`). This first increment recognizes a word fetch through Y whose
high byte selects a native command using `BMI`, `XBA`, a mask, a word-table
index, and `JMP (table,X)`. Addresses, masks, slots, and bank values come from
decoded instructions; no game-specific command numbers are built in.

Each command record describes at most 64 already-decoded instructions before
its first unsupported operation or control transfer. Callback-operand records
include the load and scratch-store PCs, offset relative to command-entry Y,
cursor advance, bank provenance, and indirect-jump site. Indexed cursor saves
are retained as **conditional** writes, not assumed nonaliasing stores. A PEA
word still on top of the symbolic stack is reported as a pushed word, never
automatically as a return PC or a call contract. The eventual target uses live
PB; the decoded program bank is only contextual evidence.

Sibling command bodies can be joined only when their exact M0X0 entry is
already decoded. Unknown calls, changed widths, cursor clobbers, unmodeled
writes, ambiguous branches, cycles, and ownership boundaries stop the prefix.
Shared native handlers retain each command index. Repeated caller contexts are
deduplicated without discarding different prefix interpretations.

**Layout records alone do not walk script data or add AOT roots.** A selector mask is not
a valid-table-length proof, cursor advance before a callback is not the entire
command length, and a callback may alter the saved cursor or choose shared
cleanup. Independent stream roots, ROM ownership/bank state, scratch aliases,
complete command successors, and live-M/X/return contracts remain explicit
proof obligations. No command-layout evidence enters `--out-analysis` facts or
removes authored HLE/configuration.

The query uses the normal shadow-analysis entry closure. It does not import
experimental regeneration roots or runtime observations automatically. A study
seeded at a known interpreter entry validates its layout only, not automatic
discovery or reachability of that interpreter. Existing v17–v19 proven-fact
databases remain supported; v20 adds report-only evidence, not new fact rules.

## Call inputs and ROM stream references

Report v21 adds `command_stream_roots` and `[COMMAND-ROOT-INPUT]` records. These
describe **ROM data references**, not generated function roots. The query joins
a pointer-table read to a direct `TAY`/command-fetch path, then follows literal
arguments through decoded direct calls, tail jumps, and external block edges.
Each reference preserves the literal definition/value, every caller and passed
register value, the callee's transformed table index, the pointer-word read,
and the resulting stream/first-fetch addresses. An input ID is never confused
with its scaled table index.

Call destinations may join through mapper-equivalent ROM addresses only with
matching decoded M/X. This does not substitute canonical PB for live PB. The
table-read bank and the bank at cursor use are recovered separately, including
literal stack-based DB setup; a long pointer-table read may use another bank
entirely. Pointer words and initial fetches must be ROM-mapped. This increment
rejects bank-boundary arithmetic instead of silently truncating addresses.

Limits are four caller levels, 128 input-query steps, and 128 references per
initializer. Recursion, ambiguous predecessors, unknown calls, width changes,
mutable-memory arguments, unknown banks, and exhausted budgets remain explicit
issues. This first query does not turn masks on unknown inputs, same-spelling
memory writers, or neighboring table records into literal inputs. Results are
conditional on decoded call paths; they do not prove gameplay reachability or
the complete input domain. They never enter the proven-fact database, regenerate
code, or remove authored HLE/configuration. v17–v20 databases remain supported.

Report v22 extends this query to **ROM-derived inputs**. A word loaded by
absolute, long, absolute-indexed, or long-X addressing can supply an ID or an
index to another ROM read. The index must resolve to a literal or another
concrete ROM word along a decoded input path; masking an unknown value does
not authorize enumerating neighboring records. Up to four nested reads per
local expression are supported within the existing shared input-query budget.

`rom_input_reads` preserves each load PC/M/X, addressing mode, bank evidence,
index, effective ROM address and loaded word, in dependency order. The seed
literal (if any), values passed through wrappers, and final pointer-table index
remain separate. A fixed ROM load has no invented `literal_value` or
`literal_definition_pc`. Successful ROM-derived references have status
`ROM_data_call_path_stream_reference`; literal-only references retain their
v21 status and fields. Verbose output includes `ROM-input` lines.

Banks must be locally constant at each load. Entry DB, DB after unknown calls,
and `PHK`-derived DB are not guessed: live PB can differ from a decoded owner's
bank through a mirror. Each byte uses the cartridge mapper, including HiROM
ROM data below `$8000`. WRAM/hardware/unmapped addresses, bank crossings, narrow
loads, ambiguous indices and read-depth exhaustion stop the query explicitly.
This is still conditional ROM evidence, not proof of cartridge-write behavior,
reachable streams, command grammar, or executable callbacks. No new facts are
exported to the generation database; v17–v21 fact databases remain supported.

Report v23 adds a narrow **local WRAM store-to-load query**, recorded in
`local_wram_inputs` and verbose `local-WRAM` lines. Both accessed byte addresses
must be known on the decoded path. It supports scalar and indexed DP, absolute,
and long forms, requiring proven D/DB and locally literal index expressions.
WRAM mirrors are normalized by byte address, so a long store through bank `$7E`
can match a load through bank-zero low WRAM without equating every `$offset,X`
in the game. Different indices, D values, or banks are never silently merged.

The nearest overlapping write must be a full-word STA/STX/STY or STZ. Partial
overwrites, RMW aliases, unknown writes, hardware/DMA writes, calls, stack
operations, ambiguous paths and external entry boundaries stop the query.
Known disjoint WRAM writes may be crossed and are retained as proof witnesses.
A loop backedge cannot supply the first invocation's store or address setup.
The search is limited to 64 predecessor instructions; local and ROM dependencies
share the four-read depth limit and existing 128-step input budget.

The stored word may resolve through literal/direct-caller values, ROM reads,
or another bounded local store. The address may not come from a guessed object
allocation or a Cartesian product of callers. Successful records have status
`local_WRAM_call_path_stream_reference` and retain store/load PCs and M/X,
both bus address expressions, normalized WRAM offsets, disjoint writes and
the substituted word. STZ is not mislabeled as a literal-load definition.

These are still **conditional local dependencies**, not whole-game reaching
definitions: interrupt/HLE/external-write noninterference and cross-call object
lifetimes are not proven. No such dependency becomes a dispatch fact, changes
generated C, or removes an authored HLE. v17–v22 fact databases remain supported.

Report v24 adds `conditional_input_paths` to root initializers. A bounded query
can follow distinct decoded predecessors through a merge instead of discarding
every value at that merge. Each expression retains its required predecessor
edges (PC, M/X, opcode and operand); resulting references copy those choices in
`required_input_edges`. These are conditional paths, **not proven branch
outcomes**. Paths are never combined into a canonical input or a closed domain.
Verbose output shows `conditional-input` and `requires-edge` lines.

This specialized query supports native word INC/DEC and index increments, plus
immediate ADC/SBC only with proven local carry and binary (decimal-clear) state.
Unknown carry/decimal flags and explicit decimal mode stay unresolved; neither
ROM plausibility nor an observed target selects a binary interpretation. Flag
evidence remains on the operation in the expression. External entries cannot
borrow a later loop iteration's value or flag setup. Other call-input, table,
generation, and HLE policies retain their existing rules.

Limits are eight alternative histories, 64 query expansions and 16 recursive
levels, alongside the existing input/reference budgets. Exhaustion marks the
root truncated. A report can contain both recovered conditional references and
unresolved paths; the former do not establish completeness. No conditional
path becomes a generation fact. v17–v23 fact databases remain supported.

Report v25 applies the same bounded expression query to direct call, tail and
decoded-boundary inputs of stream initializers. It carries each argument's
predecessor choices in `calls[].required_input_edges` and native C/D evidence
in `native_flags_before_transfer`, with exact call M/X. An entry-preserved flag
can resolve only through the **same argument call chain**, joined by mapper
identity and M/X, never by combining independent callers' value/flag sets.
Successful ADC/SBC substitutions retain `arithmetic_evidence`, including the
operation context, flag values and their definition PCs. Verbose output adds
`caller-requires-edge` and `arithmetic` lines.

An unknown callee, PLP/RTI or other status barrier cannot supply a flag summary.
Explicit decimal mode and unknown flags remain unresolved; a rejected caller
does not erase another caller's independently supported reference. If a literal
argument has no correlated incoming call chain, an unknown entry flag stays
unknown. External-entry backedges cannot supply first-invocation flags or
values, even when the first native instruction is arithmetic. This does not
prove branch feasibility, native/HLE equivalence, all callers, or whole-stream
ownership. The existing depth/path/input bounds still apply; path exhaustion
is reported as `caller_input_path_budget`. Generation and HLE policy are
unchanged, and v17–v24 fact databases remain supported.

Report v26 can cross a native direct call while tracing C/D when its bounded
decoded body supplies a compatible summary. `native_call_dependency` retains
the caller context, call PC/target, entry M/X, decoded continuations, the flag
before the call, and the callee summary. A summary reports C/D as `preserve`,
`clear`, `set`, or `unknown`, together with return PCs/M/X and nested direct-call
dependencies. `entry_flag_source` retains the correlated caller evidence when
an entry flag is substituted. Verbose output includes `native-status` lines.

The summary uses a finite symbolic fixed point over local CFG paths; conflicting
exits are joined, not selected. Direct acyclic call summaries compose only when
RTS/RTL and every returned M/X are covered by the decoded continuation states.
Known push/pull widths must leave a balanced stack depth at return and agree
at joins. Limits are 256 instructions per body, 4,096 worklist steps per summary
request, eight nested bodies, and 32 tracked stack bytes. Recursion, absent or
ambiguous mapper-equivalent bodies, pruned/computed control flow, external
boundaries, HLE replacements (including conditional hooks), SP assignment,
PHP/PLP, RTI, waits and unsupported effects remain explicit barriers. PHP/PLP
preservation is deliberately not inferred from mere textual balance.

These summaries are conditional on ordinary native matched returns, native
instruction ownership, and no stack/control aliasing or asynchronous/HLE
interference. They do not prove termination, branch feasibility, reachable code,
or a production return contract. A caller argument is still not propagated
through a callee merely because its C/D summary is known. No generated code,
dispatch fact, authored override or HLE definition is changed. v17–v25 fact
databases remain supported.

Report v27 composes native status summaries across direct long jumps and
decoded ownership boundaries, including shared tails and separately decoded
call continuations. These dependencies have `transfer: JML` or
`transfer: decoded_boundary`; they retain the active routine's return kind,
not a synthetic new call frame. Returned M/X is propagated to the enclosing
summary. Every local or shared exit contributes to its C/D join.

Composition requires zero live tracked stack bytes and no saved-status history
at the boundary. A cross-bank long tail cannot use an RTS frame, because RTS
does not restore PB. Unknown target bodies, HLE/alias conflicts, mismatched
returns, cycles and budgets remain barriers. No neighboring bytes are decoded
to fill a missing body. This is still conditional native status evidence only;
it does not change generated control flow or export code roots. v17–v26 fact
databases remain supported.

The next proof obligation is the complete command grammar: operand lengths,
data records, cursor changes, script branches, and callback continuation
effects. A valid stream reference alone does not authorize searching adjacent
bytes for code-looking words or treating an observed callback as a static fact.

## Materializing a reduced configuration

To export a usable reduced configuration, choose a new, isolated output
directory whose parent already exists:

```sh
snesrecomp-go/build/snesbuild materialize --root . --rom game.sfc \
  --out-dir build/static-bundle --jobs 8 --allow-stubs
```

`v2regen materialize` accepts the same options. The command writes `recomp/`,
`analysis-db.json`, and `gen/` only after the full and reduced configurations
produce byte-identical C and headers in proven-analysis mode. It preserves
HLE definitions and overrides and does not edit the source configuration.

Keep the database with the reduced configuration: generation validates its
schema, ROM identity, and static evidence. Speculative findings and runtime-only
observations are not exportable replacement facts. A single-bank report cannot
serve as a whole-ROM database.

`--allow-stubs` permits existing diagnostics; it does not bypass the equality
check or establish gameplay coverage. Test the exported project before adopting
it as your working configuration.

See [project integration](PROJECT_INTEGRATION.md) for generation/build options
and [configuration syntax](CFG_FORMAT.md) for authored directives.

## Shared facts and optional specialization

The compiler separates typed instruction semantics, graph legality, selection
and lowering. Target-specific observations can influence selection only.
The following boundaries describe the current migration.

| Phase | Shared fact or decision | Consumers and limits |
| --- | --- | --- |
| 2. Value facts | `ir/value.Bounds` tracks an unsigned interval, low-bit congruence and one excluded gap. `ir.MemoryOperand` and `ir.IndexDelta` read typed operations. | Promotion, structural discovery and region analysis. Implicit stack, device and call effects still need the corresponding effect analysis. |
| 3. Induction | `regions.proveInduction` derives the legal entry progression for compare and countdown latches. | Structured loops, traversals and memory loops check control flow and loop-invariant inputs separately. |
| 4. Memory | `ir.DisjointBytes` checks distances within a validated common address space. Stack depth must agree at joins. Each live stack byte must be separate from data. | Forwarding, lookup spills and pointer protection share the range test. Different bank views can alias. Preflight checks the live bases and mappings. |
| 5. Predicates | `ir.NormalizeBeam` represents a byte test as masked equality or inequality using the images of zero and all ones. | Ordinary and promoted self-loops retain the device read, arithmetic, branch, mode and bank guards. |
| 6. Selection | `regions.Profile` ranks already legal additional plans. | A second planning pass leaves the ordinary lowering available for unselected sites. |
| 7. Bounded search | `ir.SearchLogic` synthesizes immediate masks over AND, OR and XOR. | Search consumes at most six same-width instructions. It tries one and two operations, in that order, with at most 42 immediate-bit assignments covering all bit positions in parallel. It preserves the final flag producer and rejects dispatch boundaries. |
| 8. Local scheduling | `-fsemantic-rounds` tries two orders on an immutable block and accepts strict reductions. | Search, fusion and forwarding run inside the loop. Library pairing and state analysis operate on the winner. |
| 9. Late compaction | `-fsemantic-compact` shares dependency and template checks. | Native helper discovery and packed handler selection have separate costs and budgets. |
| 10. Migration inventory | `go run ./cmd/semanticaudit` reports source evidence. Add `-passes` for dependencies and profiles. | Direct syntax and calls are review leads. See [the audit guide](IR_OPERATION_AUDIT.md#semantic-migration-inventory). |
| 11. Instruction facts | Load, store, compare, immediate ALU, shift, bit test, branch and poll facts bind SSA operands within an instruction. | Consumers prove eligibility across instructions, modes, memory spaces and CFG edges. |
| 12. Graph rounds | A reverse worklist invalidates predecessor facts on accepted changes. `-fsemantic-rounds` also revisits private state regions when region planning is enabled. | Calls, retries, restarts and public exits retain their own observation contracts. |
| 13. Selection | `internal/ir/cost` shares scoring, ranking and admission across native plans, packed templates and promotion. | Resource units and legal fallbacks are specific to each decision. |
| 14. Register writes | `ir.WriteFacts` and `ir.TransferFacts` give the bytes a write or transfer delivers and whether B survives. `ir.FieldEffects` lists uses and definitions with one field for each accumulator byte. `value.Word` and `Bounds.High` pack and split B:A. `ir.ValueUses` lists the low bytes of each temporary an operation consumes. | Promotion, lookup identity and possible bits, expression blocks, selector, clock, callback and compact-state facts, and scalar and region liveness. Each keeps its own domain and rejection rules. |
| 15. Stack and bases | `ir.StackEffect` gives the direction and byte count of register, address, call, return and interrupt traffic. `value.Stack` holds proved bytes and joins them only on full agreement. `ir.CallFrameAt`, `ir.ReturnTarget` and `ir.ReturnWord` define a return image. `ir.AddressChanges` reports DB, D and S replacement. `ir.WorkRAMBank` maps a constant bank to its work RAM window. `ir.ImplicitRead` and `ir.IndirectPointer` describe PEI and pointer fetches. | Promotion, region and dispatch planners, interrupt and nested call analysis, effect inventory and the emitters that build a frame. Depth limits, stack buffers, entry guards and observers stay with the consumer. |
| 16. Control flow | `ir.FlagSource` records the register behind the live N, Z and C. Its `Refine` gives what each branch edge proves. `Bounds.Widen` and `Bounds.Interval` are the loop join. `value.Possible`, `ir.PossibleBits` and `ir.PossibleShift` evaluate possible one bits. `ir.ModularCarry` and `ImmediateFact.Displacement` describe binary ADC and SBC steps. `ir.ReplacesPackedNZ` names the writers of packed N and Z. | Promotion branches and joins, `IndexBounds`, lookup proofs, scatter translation, affine steps and script status. The owner decides when to widen and which operations it admits. |

For `-fregion-countdown`, the maximum number of backedges before a memory
access is `(counter - minimum) / decrement`. BNE requires a nonzero aligned
entry and uses the decrement as its minimum. BPL includes zero and excludes
negative entries. The advance bound sums nonnegative updates across all arms
of an acyclic lap. The guard rejects overflow before execution. A cursor use
after an unproven change cannot use this header bound.

For `-fregion-stack`, each block must restore the accumulator width. Index
width stays fixed. Every normal exit returns to the original stack depth.
Indirect pointers and mutable memory counters remain excluded when there
are stack saves. For `-fregion-multi-exit`, each continuation needs its own
owner, saved status, width and empty guest call-stack proof. A failed guard
takes the original entry and each completed exit observes the changed CPU state.

### Measuring profitability

Pass `--region-profile profile.json` alongside at least one of the three
region extensions. The example shows a single entry with illustrative counts.
Use the lowercase SHA-256 of the exact file passed to `--rom`.

```json
{
  "version": 1,
  "rom_sha256": "<64 lowercase hexadecimal digits>",
  "limit": 8,
  "sites": [{"pc": 32768, "m": 1, "x": 0, "hits": 124}]
}
```

Each site is a unique 24-bit guest PC and M/X pair. Count entry attempts
for that exact variant. Host cycles, samples inside an instruction and total
loop iterations have different meanings. A positive 32-bit count is required.
Keep separate profiles for different workloads or sum matching counts
explicitly. With no profile, all enabled proofs are eligible.

The loop report's `Profit` rows show exact keys, hits, estimated cost and
selection. Cost adds one unit per plan, block, guest instruction and exit,
plus the stack depth in bytes, aggregated across clones of a key. Selection
orders hits per cost by integer cross-products, then PC, M and X. The limit
counts distinct keys. Unobserved extensions stay cold. Compare the final
helper list, linked size, headroom, replay state and frame times independently.
A selected key can still be eliminated by a later lowering or linker decision.

### Existing optimizations and pass order

The phases above have working consumers. Migration of older analyses is
incremental. The following inventory distinguishes reused facts from policy
and remaining independent matchers.

| Existing consumer | Shared today | Still decided locally |
| --- | --- | --- |
| Promotion | Shared arithmetic and comparison bounds, index deltas, status effects, indexed reads, address changes, stores, weighted work and budget accounting. Since phases 14 to 16 also register writes and B:A packing, field uses and definitions, stack traffic and pushed bytes, return targets, bank windows, branch refinement and the join of bases. | Stack depth and buffer policy, the number of visits before widening, object and bank guesses, record layout, activation cost and call eligibility |
| Callback loops and threaded handlers | `RoutineFlow.speculativeBody` validates a span and summarizes reads, ordinary stores and binary arithmetic. | Continuation ownership, rollback protocol, store buffering and address preflight |
| Interrupt and display writes | `StackFacts`, `StatusFacts` and `StoredValueFacts` identify stack traffic, masked mode changes and direct, split or fused stores. | Restore matching, hardware register ranges, latch order and observer gates |
| Algorithm and region discovery | `ir.MemoryOperand` feeds effects, layout and window analysis. Copy and counted loops use instruction facts for loads, stores and comparisons. Fixed trip counts share the width mask and literal proof. Lookup, expression, scatter and affine analysis share write, transfer, flag, carry and possible-bit facts. | Path coverage, loop shape and register preservation. Lookup payload identity, scatter guards and signed affine offsets are symbolic and stay local. |
| Stores and loads | Same-base disjointness for WRAM forwarding, lookup spills and pointer slots | Mapping, width and observation checks. Scatter, device and call guards retain their own semantics. |
| Beam and peripheral polling | Shared beam predicates and typed bit, shift and APU poll facts. | Device mapping, upload contracts, scheduling boundaries and control edges. |
| Fusion and search | Both use the same typed SSA matcher and bitwise evaluator. | Fusion chooses adjacent pairs. Search synthesizes shorter pure logic windows. |
| Template selection | Existing semantic pairs use the same read and write summaries as the late compactor. Native macros and packed pairs share the savings model. | Body weights, handler limits, linked run handling and backend emission. |
| Indexed transfers | `ir.SelectorBounds` reuses width, mask, range and stride facts for the program report. | Discovery and dispatch admission remain separate. A plausible probe alone cannot add a target. |
| Region planning | Existing state, recovery and address proofs are reused for the additional candidates. | Dispatch, fill and lookup paths retain distinct legality checks. The profile ranks only the three new region families. |

Independent flags select a set through the prerequisite resolver. The last
override of a single flag wins. Explicitly requesting a pass while disabling
its prerequisite fails in either order. These options do not rearrange the
implementation. See `TestSemanticOverridePermutations`.

Without the rounds option, search precedes fusion, then library pairing
and forwarding. Fusion already revisits the newly exposed pair. In
`TestSearchBeforeLoadFusion`, search followed by fusion leaves two
instructions. Reversing them leaves three, even after a further round.
A seven-instruction pure logic chain separately reduces to three, then one,
then stays at one when search is explicitly repeated in the test.

Only the three local rewrites participate in repeated scheduling. A consumer
can use shared semantic facts while requiring a separate phase. For example,
motion across control flow needs graph liveness and device polling requires
hardware observation guards. See the [workbench](WORKBENCH.md) to inspect
the actual block sequences.

The opt-in `-fsemantic-rounds` pass tries search, fusion and forwarding
in both orders from the same typed block. Each order stops after four
rounds or the first round without a strict decrease in IR operations.
Ties prefer fewer instructions, then the search-first order. Only the
winning trial contributes counters. CFG and liveness analysis see the
winning block. `SEMANTIC_ROUND` identifies successful sites and
`SEMANTIC_REVISIT` identifies wins needing multiple rounds. This is a
local search with no global iteration in the shipping pipeline.

### Late compaction

The opt-in `-fsemantic-compact` pass uses the shared IR sequence checks
to select repeated native templates and packed pairs. It leaves existing
specializations first in line. Compare linked memory, paged records and
replay time separately. Reducing one can increase either of the others.

The compact pipeline already has three useful mechanisms. The semantic
template library can reprice exposed pairs after selection. Under its
boundary and profitability options, `CompactCatalog.ResolvePatterns`
allows eight rounds of re-ranking, then only removes patterns until stable.
`StatePlan.WorthCloning` compares cross-block savings against local cloning
and recovery costs. `share-region-bodies` normalizes local names and reuses
identical implementations. The latter two are part of compact shipping O2.

A broader compactor belongs after simplification and region planning, while
the compiler can still see typed operands, live flags, alias guards, stack
state and continuation ownership. Canonicalize equivalent cold bodies,
separate constants into parameters when that pays, and compare sharing,
packing and keeping the native body. Preserve observable memory order,
hardware timing boundaries, live widths, return identity and fallback paths.
Existing dispatch ABIs remain a constraint. Price headers, wrapper calls,
guards, literal pools and alignment as well as body size. Verify each choice
against linked sections, heap headroom, cache effects and replay timing.

## Graph and region rounds

The local scheduler and the state solver operate at different scopes.
`-fgraph-state` retains its existing iterative policy. On an accepted edit,
only changed blocks rebuild their transfer functions. The solver resets
their transitive predecessors to the original lattice bound before solving
again. This matters when a cycle loses its last consumer. Rebuild the solver
after any change to the graph's edges.

With `-fsemantic-rounds`, enabled state-region planners can erase another
whole pure instruction after its consumer disappears. A private region
uses the least solution seeded by its explicit observations. The ordinary
graph starts fully live. Each successful private wave erases at least one
instruction and preserves the guest slots. The final pass applies partial
flag rewrites. Reads, writes, stack actions, mode changes and recovery masks
remain visible. Enabling rounds alone does not enable region planning.

## Comparing legal alternatives

The common estimate prices saved work minus setup and retry per use.
Static code growth is charged once. Shared templates measure the difference
between inlining and calling at the surviving sites, then deduct the body.
The profile and pattern selectors compare benefit per growth using full
integer products. Promotion uses fractional execution estimates per guest
instruction. A failed reservation leaves the remaining budget intact.
Required promotions can overdraw it. The settled plan still has to account
for shared code and any extra continuations.

Each planner retains its thresholds and units. A profile hit, a guest
instruction and a linked byte cannot be added into one score. The model
does not infer target cycle counts, change optimization levels or relax
proofs. Verify linked size and runtime behavior separately.

## Shared arithmetic and memory proofs

The promotion interpreter and expression regions use `ir.ArithmeticBounds`,
`ir.ShiftBounds` and `ir.CompareBounds`. Selector analysis shares the logic
and shift queries. A carry input of -1 means both values are possible.
ADC and SBC require binary arithmetic. If decimal mode is possible, their
result covers the entire width. `ALUFacts` describes the flags produced by
the original operation. A consumer that supports dead-flag annotations
applies the omission mask after obtaining these facts.

The interval implementation retains endpoints if the whole interval wraps
by the same number of moduli. For a word, shifting [0x8000, 0x8002] left
once gives [0, 4] with an even low bit. When only one endpoint wraps,
the interval widens. Region joins project onto endpoints and retain their
existing widening rule. Promotion can also use congruence and exclusion
facts. An address range alone never proves that a bus access is safe.

`IndexedBankRead` checks the displacement, width, index and site annotations
of an explicit DB-relative read. `AddressChanges` identifies register or
mapping changes that can invalidate a saved record. To reuse a record the
consumer still checks the physical mapping, index stability, predecessor
agreement and intervening memory operations. Lookup analysis also checks
each access against the full bank or direct-page window using widened
address arithmetic.

A split load and store use different instruction-local SSA namespaces.
`StoredValueFacts` connects them through a single matching register and
width. In a fused operation the store must consume the actual loaded value.
The PPU table planner retains its slot and last-flag constraints. The
register program can accept fused forms. Neither proof permits a DMA
start, an observer, or a branch into a combined write span.

## Shared register, stack and control-flow facts

These producers hold the 65C816 rules that several analyses used to state
separately. A consumer supplies its own abstract value and keeps its own
acceptance tests. Pass a mode above one for a width that is not established.

**Register writes.** `WriteFacts` resolves an explicit width or the live
one. A byte written to A keeps B. A byte written to X or Y clears the high
byte, so the result is the whole register. `TransferFacts` adds the source.
The destination width selects the bytes that move: TAX with a wide X reads
B even when M is set, and TCD, TCS, TDC and TSC move a word in every mode.
An unknown live width is rejected. It is never taken for a word.

`FieldEffects` has separate fields for the two accumulator bytes. `Def`
lists the bytes certainly replaced. `Maybe` adds those replaced at one of
two unknown widths, and both index registers for PLP, whose restored X
flag can clear their high bytes. Whole-register liveness projects it: a write that may keep
one accumulator byte also reads the register. `ValueUses` gives the low
bytes of each temporary an operation consumes. Width zero means the whole
value must be kept.

Promotion packs B:A with `value.Word(hi, lo)`, which keeps both byte
ranges. After `LDA #0`, `XBA`, an 8-bit load and `TAX` with a wide X the
index is at most 255. The earlier promotion rule kept only the low-bit
congruence of that word. An indexed access behind such a transfer can now
be shown to stay away from the next bank and needs no index test.

**Stack and bases.** `StackEffect` covers PHx and PLx, PEA, PEI and PER,
calls, returns, BRK and COP. The width is zero when it depends on a mode
that is not established. A word goes on the stack high byte first, which
`PushedByte` and `value.Stack` encode once. `value.Stack` never changes a
stack in place and joins two of them only if every byte agrees. A partial
match could pair the halves of two addresses. `CallFrameAt` gives the
image a JSR or JSL pushes. `ReturnTarget` adds one inside the bank, and
`ReturnWord` is its inverse for code that builds a return by hand.

`AddressChanges` reports a new DB, D or S and the cases that invalidate a
saved record. `WorkRAMBank` returns the base and the limit of a constant
bank in the 128 KiB array: all of $7E and $7F, and $0000 to $1FFF of a bank
with bit 6 clear. An access must end below the limit. The window says
nothing about an observer, a dynamic DB or an address that wraps.
`ImplicitRead` is the direct-page word PEI fetches. `IndirectPointer` is
the operand that holds the pointer of an indirect access.

**Control flow.** `FlagSource` names the register and width that the live
N, Z and C describe, with the compared constant or the value before a
decrement. `Refine` applies `CompareBounds` or the wrapped-decrement rule
to one branch edge. The owner drops the source at a write of that register
or of a flag, at a join and at a width change. In promotion the source is
part of the block facts that decide whether a block is visited again.
A block reached by two paths therefore never keeps the comparison of one.

`Bounds.Widen` is a join in which a moving endpoint goes to the machine
limit. `Bounds.Interval` drops congruence and exclusions. When to widen
remains policy: `IndexBounds` widens on every revisit and promotion after
a fixed number of visits. `value.Possible` holds the bits that any path
may set. `PossibleBits` and `PossibleShift` evaluate AND, OR, ADC and
shifts on it. `ModularCarry` is the carry input that makes a binary ADC or
SBC a plain sum or difference. `ShiftCarry` is the bit one shift moves
into C. `ReplacesPackedNZ` is true for the two operations that write N
and Z into packed P together with the mirrors.

The promotion trace asks whether code sets a width before anything
depends on it, and follows a call into the first block of its target.
It keeps the questions that are still open. Meeting one again means a
call cycle that never sets the width, and the answer is unknown.

**What stays local.** Lookup payload identity and its pending-load serial,
the scale and offset algebra of a lookup index, guarded scatter stores,
signed affine offsets, device order, checkpoint ownership and continuation
eligibility are symbolic or structural. The clock guard keeps a bound that
names the entry register it came from, which `value.Bounds` cannot express.
A numeric bound alone never authorizes a bus access.

Three status updates outside the IR still decode REP and SEP from decoded
instructions before lowering: `emitter/interrupt.go`,
`emitter/clock_window.go` and `regen/clock_report.go`. They repeat one
rule. A shared form belongs in `internal/cpu65816`.

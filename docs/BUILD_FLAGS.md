# Runtime and auxiliary build flags

The [main flag reference](../README.md#build-and-optimization-flags) covers
`v2regen regen` and `snesbuild regen`, `configure`, `build` and `all`.
This guide covers the companion commands, runtime build settings and
target-specific compiler hooks. Check `COMMAND -h` for the local defaults.
Paths for `snesbuild` are relative to `--root` unless stated otherwise.

## Guest pass overrides and evidence

Both regeneration drivers support the [guest presets](../README.md#guest-optimization-levels).
Existing standalone switches still work. Use `-fNAME` or `-fno-NAME`
to change one pass independently of the selected level. Repeat for more
overrides. Use the diagnostic profile if a port observes WRAM writes,
names or block history.

| Pass names | Requirements |
| --- | --- |
| `prune-proven-call-mx`, `outline-function-entry`, `share-return-blocks`, `dead-nz` | Available in ordinary or compact output. `dead-nz` controls the standalone block pass. |
| `outline-tail-transfers`, `share-intersections`, `share-ir-routines`, `share-resolved-dispatch`, `tuned-ir`, `composed-ir` | Compact output. `share-ir-routines` requires `outline-function-entry`. Composed tuning needs `tuned-ir` and `dead-nz`. |
| `native-relocated-loops` | Compact output, packed runs and at least one [declared copy](#cpu-code-copied-to-wram). Keep cyclic blocks from those copies in native C. |
| `packed-runs` | Compact output. Preserve native exceptions in `compact-hot-pcs.txt` if supplied. With no list this packs eligible blocks except for any static native selections. Use `-fno-packed-runs` to force native emission. |
| `packed-flow`, `packed-narrow`, `packed-families`, `packed-literals` | Packed runs and the shipping profile. `packed-flow` also requires `outline-function-entry`. |
| `region-profit` | Requires `graph-state` and `region-state`. Check whether the extra work saved across blocks justifies an additional guarded copy of a local path. |
| `share-region-bodies` | Requires `region-state`. Normalize instruction-local names before sharing otherwise identical implementations. |
| `share-call-exits` | Requires `direct-routes`. Share the activation pop and return on exceptional call exits. Also part of `shared-calls`. |
| `promote-state` | Enabled by `-O2` and `-O3` in ordinary and compact output. Disable with `-fno-promote-state`. Requires `outline-function-entry` and a full regeneration. Gives each routine that the trace of the whole program reaches a second C body with registers and flags in locals, direct work RAM access and direct calls. Anything it cannot prove continues in the ordinary body. See [promoted code](PROMOTED_CODE.md). |
| `drop-unreached` | Explicit opt-in at every level. Requires `promote-state`. Leaves out the width variants that trace never enters, where it enters the same routine at other widths. A transfer that gets there anyway reports the missing variant. |
| `beam-polls` | Guest `-O2` and `-O3` in compact shipping builds. Combine identical reads inside proven HVBJOY self-loops in ordinary and promoted code. |
| `promote-dispatch` | Guest `-O2` and `-O3`. Prefer shared indexed tail dispatchers in unused promotion space and guard a predicted first target with the live pointer. |
| `promote-leaves` | Guest `-O2` and `-O3`. Inline small closed leaves in loops. |
| `promote-returns` | Guest `-O3`. Try read-only paths to an early RTS before opening a call. |
| `promote-records` | Guest `-O2` and `-O3`. Read bounded, immutable indexed records together when resident. Requires `promote-state`, as do the three switches above. |
| `promote-loop-records` | Guest `-O2` and `-O3`. Share a resident ROM check across proven fixed-stride loop iterations. Requires `promote-leaves` and `promote-records`. |
| `promote-check` | Requires `promote-state`. Marks in the ordinary bodies where the host can look, so `runtime/tests/promoted` can play the host there. Not for shipping. |
| `direct-wram` | Enabled by compact shipping. Replace provably in-range long-address transfers with direct WRAM operations. Disabling this pass leaves guarded region helpers independent. |
| `ipl-streams` | Compact shipping, opt-in at every level. Enables `algorithm-ir` and [guarded startup sound transfers](ANALYSIS_USAGE.md#ordered-device-loops). Retains scalar polling on unsupported runtimes. |
| `word-streams` | Opt-in. Enables `algorithm-ir` for [X-token word transfers](ANALYSIS_USAGE.md#ordered-device-loops). Requires compact shipping and remote packet support to batch. Independent of `ipl-streams`. |
| `direct-routes` and the [semantic passes](../README.md#experimental-optimizations) | Compact shipping output. The preset resolver expands prerequisite passes. For example, `-falgorithm-dispatch` adds the algorithm loop analysis, graph state and region memory chain. No preset selects this dispatch experiment. |

The resolver adds pass dependencies and respects explicit exclusions.
It never selects the shipping profile or changes a native build to packed
records just to satisfy another pass.

- `summaries`, `loops`, `chains` and `entries` require `outline-function-entry`.
  With packing enabled, `chains` also requires `packed-flow`.
- `calls` and `share-call-exits` require `direct-routes`. Check your
  dispatch ABI before selecting these passes or their dependents.
- `-fprofit` enables `boundaries` and `live`. This is separate from
  `region-profit`, which limits duplicate native paths. Neither `-O2` nor
  `-O3` requests the `profit` chain. To compare the combined state rewrites,
  add `-fprofit` to `-O3 --compact-code --profile=shipping`.
- `-fno-NAME` disables a prerequisite even if a preset requested it.
  Preset dependents are skipped. An explicit dependent such as
  `-fprofit -fno-live` produces an error.

Full regeneration creates the automatic manifest when a preset, profile
or override is requested. A later full run refreshes that file even when
the switches are omitted. `--rom-read-hints-only` produces no manifest.
A partial bank regeneration leaves the full manifest alone.
Supply a separate `--optimization-manifest FILE` to report
only the selected banks. The `selected_banks` field identifies this scope.
The `other_settings` field includes nonzero standalone switches and budgets.

In compact shipping builds `-O2` and `-O3` request `region-profit` and
`share-region-bodies`. They also select `share-call-exits` when the port
explicitly requests direct routes.
The numeric level leaves the call dispatch ABI alone. The standalone
`-fshare-call-exits` override also requests its direct-route prerequisite.

The region cost check runs before label pinning for both packed and native
code. It can decline a second copy of a straight or branching path. The
original graph keeps its state rewrites. Loops, cross-call regions and
specialized algorithm helpers remain eligible. The check uses static IR
facts only. To isolate the effect of these three choices, add
`-fno-region-profit -fno-share-region-bodies -fno-share-call-exits` to
a speed preset without `shared-calls`.

The manifest includes a row for every requested pass and its reached
dependencies. `requested_by` records origins, `requires` lists prerequisites,
and `skipped` records the first reason a pass could not run.
`static_count` counts transformations where a counter exists. Counts may be
sites, roots, helpers, records or removed operations. Zero means a measured
pass did no work. An absent count means that pass lacks a counter. Totals
overlap. `static_events` also includes rejected candidates.
For `region-profit`, the count is the number of distinct guest roots
where the compiler avoided at least one extra copy. For `share-region-bodies`
it counts extra plans using a retained state helper, including bodies
that were already identical. For `share-call-exits` it counts surviving
direct call site records. These counts measure generated code. Use the
linked image and a replay to measure memory use and time.

With both `live` and `graph-state`, `live` counts the first round and
`graph-state` counts additional rewrites in later rounds. Alone,
`graph-state` counts all its edits. A zero for the later rounds can mean
the first round already removed all eligible writes.

Use `ir_operations` to measure the combined static effect. Compact
manifests, optimization reports and `optreport` summaries provide
`before`, `after` and signed `net_removed` (before minus after) across
the semantic block rewrites, state elimination and instruction pairing.
The totals count top-level IR operations after initial lowering and
tuning, before choosing packed or native code. `variants` counts final
routine variants with measured IR, including distinct M/X variants.
Discovery, discarded wrappers, stubs and retries of the emitter contribute
no extra copies. An operation that omits a flag update may still count
as one operation. Use a replay for executed costs.

With `-baseline`, `change.ir_operations` reports current minus baseline
for each field when both summaries have measurements. Compare the same
inputs and variant sets before attributing a change to optimization.

`semantic_sha256` identifies the semantic source before final sharing.
`generated_sha256` covers the final emitted C and header units by sorted
filename and contents. Compare linked image sizes and timings separately.

The optional `--optimization-report` works with both diagnostic and
shipping compact profiles during full regeneration. The diagnostic
profile keeps its normal tracing and entry behavior. Reporting does
not switch profiles or enable a pass. The report includes the following
evidence before linking.

- `game_hooks` counts effective parsed declarations in `authored` and
  lists `kept` and `suppressed` separately. Each entry records its
  directive, bank, target or site when present, implementation and
  predicate when applicable, and final graph `contexts` with numeric
  24-bit PC and M/X bits. A context can describe a decoded entry or
  instruction, a stub, a garbage trap or a missing graph. Empty contexts
  mean no exact match survived. The compiler cannot see arbitrary target
  C rewrites or know that a retained callback ran.
- `shared_helper_dependencies` maps a defined compact helper to the
  sorted names of distinct surviving helpers that directly require it.
  Fewer than two referrers omit the entry. This is a dependency list.
  It omits calls outside that graph, including calls from bank bodies.
- `shared_bank_references` maps compact support symbols to the distinct
  final generated bank source files that mention them. Only symbols
  referenced by two or more such files are included. The file count is
  sensitive to bank splitting. It does not measure call frequency or
  count references from the central compact unit.
- `shared_script_routes` describes the final checked routing table for
  automatic script calls when available. `readers` are the runtime entry
  points that can use the table on the fast path. `table_slots` includes
  empty hash slots. `destinations`, `continuations` and `public_bindings`
  list distinct numeric 24-bit PCs. Binding keeps the public predicate
  and fallback. A missing wide row can prevent table emission.

Use these optional locality hints to propose groups for a linker
experiment. Verify the final symbol map and linked sizes. A compiler
may inline or discard functions. A high number of static references
does not establish frequent execution. Keep the same generated input
when testing layout alone. Record hardware and compiler changes separately.

`exercised` starts as JSON null. To annotate it, generate a compact shipping
build with both `--optimization-report build/sites.json` and
`--optimization-manifest build/passes.json`. Supply symbols from the exact
linked build and collect a matching external profile with the same watch list.

```sh
go run ./cmd/optreport -report build/sites.json -manifest build/passes.json \
  -nm build/game.nm -watch build/watch.txt -out build/linked.json
# Collect profile.csv, sites.csv and returns.csv for the watched addresses.
go run ./cmd/optreport -report build/sites.json -manifest build/passes.json \
  -nm build/game.nm -profile build/profile -out build/measured.json
```

The measured summary embeds `optimization_manifest`. A successful watched
helper return sets `exercised` to true. A fully measured family with no
successes reports false. Untracked, inline or inconclusive paths remain
null. Shared helpers are counted by family. The report and manifest hashes
must match. Keep the symbol table and profile from the same executable.
The reporting tool runs separately and profiles never select compiler passes.

## Compatibility switches

Use the `-f` column for new builds. Both drivers accept these pass overrides.
Only the first four older spellings work in `snesbuild`. The remaining
older switches apply to `v2regen regen`. They are grouped at the end of
the command's help so older build scripts can migrate independently.

| Older spelling | Current form |
| --- | --- |
| `--prune-proven-call-mx` | `-fprune-proven-call-mx` |
| `--outline-function-entry` | `-foutline-function-entry` |
| `--share-return-blocks` | `-fshare-return-blocks` |
| `--outline-tail-transfers` | `-foutline-tail-transfers` |
| `--share-intersections` | `-fshare-intersections` |
| `--share-ir-routines` | `-fshare-ir-routines` |
| `--share-resolved-dispatch` | `-fshare-resolved-dispatch` |
| `--experimental-tuned-ir` | `-ftuned-ir` |
| `--experimental-composed-ir` | `-fcomposed-ir` |
| `--experimental-direct-routes` | `-fdirect-routes` |
| `--experimental-packed-flow` | `-fpacked-flow` |
| `--experimental-packed-narrow` | `-fpacked-narrow` |
| `--experimental-packed-families` | `-fpacked-families` |
| `--experimental-packed-literals` | `-fpacked-literals` |
| `--experimental-semantic-ir=graph-state,region-memory` | `-fgraph-state -fregion-memory`. Use one override per list item. |
| `--prefix TEXT` | Remove from `v2regen regen`. This deprecated argument has no effect there. |

Check three differences before migrating a script.

1. An older boolean with `=false` withdraws that request. Use `-fno-NAME`
   to veto a pass included by a preset or compact mode.
2. The old semantic list requires explicit direct routes for call passes.
   The new overrides resolve that prerequisite. Keep `-fdirect-routes`
   explicit when comparing the same dispatch configuration across builds.
3. The old packed format switches can be inert in a native compact shipping
   build. Explicit `-fpacked-flow`, `-fpacked-narrow`, `-fpacked-families`
   and `-fpacked-literals` require an active packed backend. Preserve an
   existing native exception list, or omit those options for native output.
   Use `-fpacked-runs` without a list to pack eligible runs.
   Add `-fnative-relocated-loops` to exclude cycles inside declared code copies.

The remaining `--experimental-*` controls have distinct behavior. For example,
`--experimental-exact-direct-call-mx` uses global inference, whereas
`-fprune-proven-call-mx` uses a local proof. Keep the former isolated.

For additional indirect entries, `v2regen regen` accepts
`--experimental-pushed-tables`, `--experimental-callback-records` and
`--experimental-command-streams`. Review the [candidate report and source
filters](EXPERIMENTAL_STORED_TARGETS.md#reviewing-the-inventory) before
enabling them. `--experimental-direct-width-demand` independently restricts
variant discovery while keeping live dispatch. It is mutually exclusive
with `--experimental-exact-direct-call-mx`. All four options are off by default.

### Sparse dispatch

`v2regen regen --experimental-sparse-dispatch` selects a smaller public
dispatch table. Use a full regeneration in a separate directory. Define
`SNESRECOMP_SPARSE_DISPATCH=1` for **all** generated, runtime and integration
translation units and rebuild any precompiled runtime. The default layout
remains dense. The sparse registry uses separate linker symbols, and the
generated sources check the macro.

The row keeps the 24-bit PC and a mask of occupied slots. A pointer
selects its run in a shared array of function pointers in M0X0, M0X1,
M1X0, M1X1 order. Use `sr_dispatch_variant(row, mx)` in consumers of
either layout. An absent width still yields a null pointer. Vector row
numbers and direct routes retain their existing meaning. A private
four-slot call vector cannot borrow a sparse array as a dense vector.

This switch changes storage only. It never removes a variant. It can save
space when many entries have one populated width. Dense tables can be
smaller for programs with all four widths per entry. Measure the linked
image and runtime cost before adopting the layout.

## Runner CMake options

Pass the following to CMake as `-DNAME=VALUE`, or repeat
`--cmake-arg=-DNAME=VALUE` on a driver build. A consuming CMake project
must include [runner.cmake](../runtime/runner.cmake) or propagate the options
to its runtime build. Prebuilt archives retain their original settings.

| Variable | Default | Result |
| --- | --- | --- |
| `CMAKE_BUILD_TYPE` | Generator dependent | Select the configuration on single-configuration generators. Use `--config` at build time for multi-configuration generators. |
| `BUILD_TESTING` | ON in the standalone runner | Build runtime tests. Turn off when embedding the standalone project without its tests. |
| `SNESRECOMP_ENABLE_SIMD` | ON | Enable target-supported SIMD. OFF selects scalar fallbacks. |
| `SNESRECOMP_ENABLE_IPO` | ON | Enable interprocedural optimization in supported release builds. |
| `SNESRECOMP_PPU_BIT_WORD_BITS` | `auto` | Choose native pointer width or force `32` or `64` for PPU bitsets. |
| `SNESRECOMP_ENABLE_TRACE` | OFF | Enable deep tracing and its recorder. |
| `SNESRECOMP_ENABLE_TRACE_RECORDER` | OFF | Include the selectable watch and JSONL recorder independently of deep tracing. |
| `SNESRECOMP_BUILD_DOCS` | OFF | Build the API reference with Doxygen. |

## Target compiler definitions

Supply the following as **compiler definitions** in the target build or a
shared forced-include header. They are separate from CMake cache variables.
Keep ABI, observability, memory and CPU layout settings consistent across the
runtime, game adapter and generated units. Rebuild affected archives when
those settings change. Defaults live in
[`runtime_config.h`](../runtime/include/snesrecomp/runtime_config.h).

| CPU state and diagnostics | Default and effect |
| --- | --- |
| `SNESRECOMP_COMPACT_SHIPPING` | Off. Set to `1` for the compact shipping profile with tracing disabled. The adapter must tolerate omitted names and unavailable WRAM observers. |
| `SNESRECOMP_TRACE`, `SNESRECOMP_TRACE_RECORDER` | Normally selected by CMake. Deep tracing takes precedence over reduced block tracking. |
| `SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS` | `0`. Disable optional entry checks when the recorder is off. |
| `SNESRECOMP_MINIMAL_ACTIVATION_STACK` | `0`. Skip boundary auditing. Shipping builds can retain depth only. |
| `SNESRECOMP_WATCHDOG`, `SNESRECOMP_COUNT_WATCHDOG_HEADERS` | Watchdog defaults off, header counting on. Set both to `0` when no counters or watchdog service are needed. |
| `SNESRECOMP_BLOCK_CLOCK_WINDOWS` | Default `0`. Opt in to the [branching clock window API](../runtime/docs/API_REFERENCE.md#clock-windows-across-branches) with `--clock-windows`, full history, inline checkpoint hints and an adapter implementing `SR_DEFINE_CLOCK_WINDOW`. |
| `SNESRECOMP_BLOCK_CLOCK_HINTS` | Default `0`. With `1` and the full block hook, exposes [timing tokens](ANALYSIS_USAGE.md#checkpoint-clock-hints) via `g_sr_clock_token` during a checkpoint or nested observer. Pair `--clock-hints` with the matching `--clock-header` output. |
| `SNESRECOMP_BLOCK_CLOCK_VRAM` | Default `0`. With `--clock-counters` and `SNESRECOMP_BLOCK_CLOCK_LOOPS=1`, allow [guarded video stores](ANALYSIS_USAGE.md#clocked-loop-prefixes) only under a scheduler that stops before scanout, HDMA and other observers. Define consistently across the runtime, generated code and adapter. |
| `SNESRECOMP_BLOCK_CLOCK_LOOPS` | Default `0`. Opt in to [clocked loop prefixes](ANALYSIS_USAGE.md#clocked-loop-prefixes) with `-floops`, clock hints, the inline checkpoint and PC-only full history. The adapter supplies `SR_DEFINE_CLOCK_LOOP`. Set the flag consistently in generated units, the runtime and the adapter. |
| `SNESRECOMP_BLOCK_CLOCK_INLINE` | Default `0`. With clock hints, full block callbacks and tracing off, a port can [provide a guarded fast checkpoint](../runtime/docs/API_REFERENCE.md) in the translation unit owning the ordinary callback. Use the same setting in the runtime and adapter. |
| `SNESRECOMP_BLOCK_TRACE_MODE` | `0` full records, `1` PC ring, `2` latest PC only. Check host dependencies on block history before reducing it. |
| `SNESRECOMP_BLOCK_TRACE_AUX` | `1`. When full block callbacks are enabled and deep tracing is off, set to `0` to keep PC history, checkpoints and live observer events but omit historical X, M/X and stack data. Deep tracing forces the extra fields on. |
| `SNESRECOMP_BLOCK_TRACE_CAPACITY`, `SNESRECOMP_COLD_BLOCK_HISTORY` | Capacity defaults to 1024 and must be a positive power of two. Cold history defaults off and allows relocating unused ring storage in latest-PC mode. |
| `SNESRECOMP_EDGE_DIGEST_BUFFER_BYTES` | 65536 bytes for execution-edge digest buffering. |
| `SNESRECOMP_SEMANTIC_DISPATCH_TRACE` | Off. Opt in to semantic dispatch tracing for comparisons between lowering strategies. |
| `SNESRECOMP_DISPATCH_CACHE` | 256 entries, two per set. Use zero to disable or a power of two of at least two. |

| Bus, audio and scanlines | Default and effect |
| --- | --- |
| `SNESRECOMP_FAST_BUS` | `0` general bus, `1` specialized bank-zero calls, `2` inline eligible low RAM reads and shipping stores. Measure the instruction footprint. |
| `SNESRECOMP_SHARED_BUS` | `0`. At bus level 2 in a shipping build, outline mapped access and observer paths. Split executors with separate secondary calls can also share repeated primary memory operations. Check the linked size and timing together. |
| `SNESRECOMP_FAST_BUS_HIROM_SIZE` | Unset. Supply a verified power-of-two image size in bytes for direct upper-half HiROM mapping at bus level 2. |
| `SNESRECOMP_FAST_BUS_DSP1_WORDS` | Defaults on with a known HiROM size, off otherwise. Coalesce eligible DSP-1 register transfers. With promoted bodies and verified command HLE, also [batch four-word raster streams](IR_BEFORE_PACKING.md#whole-command-dsp-1-math). |
| `SNESRECOMP_FAST_WRAM_CALLS` | `0`. Combine supported dispatch calls for unobserved low-WRAM frames in shipping builds. |
| `SNESRECOMP_PROMOTED` | `1`. Include the runtime of [promoted code](PROMOTED_CODE.md). Set `0` for `call_boundary.c` in a port that generates none. |
| `SNESRECOMP_PROMOTED_PORTABLE` | `0`. Use C that does not depend on the byte order in promoted code even where the host's order is known to match. For tests. |
| `SNESRECOMP_PROMOTED_COUNTS` | Unset. A power of two above the number of promoted bodies counts how often each one runs. For measurements. |
| `SNESRECOMP_ROM_PEEK` | Off by default. A paged platform may supply `sr_platform_rom_peek` to copy resident bytes without I/O, eviction, recency or observer changes. A miss leaves the destination untouched. Speculative word uploads retain scalar polling if a span is unavailable. |
| `SNESRECOMP_ROM_PAGING`, `SNESRECOMP_ROM_WORD_ACCESS`, `SNESRECOMP_ROM_SHADOW` | Platform-specific ROM access. Word reads default off and need the platform read16 hook. Shadow checks retain observed access. |
| `SNESRECOMP_HDMA_WORD_WRITES` | `1`. Combine unobserved paired register writes. Zero retains byte writes. |
| `SNESRECOMP_HDMA_REPEAT_FAST` | `0`. Reuse an active descriptor for eligible repeated WRAM transfers. With platform hooks, `sr_ppu_line_generation()` discounts identical HDMA window bounds and unchanged, unobserved BG2 horizontal scroll pairs. `sr_ppu_line_register_generation()` tracks the non-window portion independently. The raw write counters and latch updates are preserved. |
| `SNESRECOMP_HDMA_STABLE_SPANS` | Off. Let a [read-only scanline sink](PROJECT_INTEGRATION.md#scanline-and-hdma-cost) consume unchanged rows, including repeated direct WRAM window and BG2 scroll pairs. Requires platform hooks, fast repeats and paired writes. Independent of the matrix options. |
| `SNESRECOMP_HDMA_MATRIX_SPANS`, `SNESRECOMP_HDMA_MATRIX_PLAN` | Both off. Allow a synchronous scanline sink to consume matrix runs. Modes 3/7 support paired, interleaved WRAM streams in spans of up to 32 rows. |
| `SNESRECOMP_BATCH_APU_POLLS` | `1`. Set to zero for individually timed polling. Check the audio backend before changing this. |
| `SNESRECOMP_COALESCE_EXTERNAL_APU` | `0`. With platform hooks, an external backend that queues advances may accept up to 32,768 cycles per frame-end call. A port-write callback or active port-apply tracing keeps the 256-cycle limit. This does not batch port accesses. |
| `SNESRECOMP_LOCAL_DSP` | `1`. Disable local audio DSP clocking only if a host implements it. |
| `SNESRECOMP_EXTERNAL_SPC_PC_HISTOGRAM` | `0`. Omit built-in SPC counter storage when the host provides it. |
| `SNESRECOMP_DSP1_DIRECT_PROJECTION` | Enable the cartridge projection API for the guarded projection IR path with a compatible native program. |
| `SNESRECOMP_PPU_HARDWARE_ONLY` | `0`. With platform hooks, the platform draws every scanline from PPU state: `ppu_runLine` forwards to the scanout hook and there is no CPU line renderer (`ppu_renderPlatformLine` is absent). `struct Ppu` then omits the renderer's workspace (about 40 KB on a 32-bit target) and keeps one decoded-row entry. Explicit background views, guards, OBJ parts and capture aprons still use the CPU sampler. Every translation unit that includes `ppu.h` must use the same setting. |

Placement macros default to ordinary placement or inherit their category.
The port supplies section attributes and a matching linker layout.

- `SNESRECOMP_HOT_CODE`, `SNESRECOMP_HOT_TRANSFER`, `SNESRECOMP_HOT_DISPATCH`
  and `SNESRECOMP_HOT_PACKED_HELPER` select function placement.
- `SNESRECOMP_HOT_VIDEO` and `SNESRECOMP_HOT_VIDEO_DISPATCH` select video code.
  With shared bus placement, general register reads use the latter class and
  guarded script returns use the transfer class. A port can check
  `SNESRECOMP_HAS_SHARED_BUS` after including the runtime configuration
  header. Match the runtime and generator before budgeting the saved space.
- `SNESRECOMP_HOT_DSP1_MATH(name)` places just the generated projection
  arithmetic. `SNESRECOMP_HOT_DSP1_PROJECTION(name)` takes precedence and
  also places the scalar projection reader. `SNESRECOMP_DSP1_FAST_STORAGE`
  gives one native DSP instance a dedicated writable region. Other instances
  and interpreter checks keep their normal allocation. These macros are
  optional. No firmware or guest address is inferred from their presence.
- `SNESRECOMP_HOT_BSS`, `SNESRECOMP_HOT_DATA`, `SNESRECOMP_HOT_DISPATCH_BSS`
  and `SNESRECOMP_HOT_DISPATCH_DATA` select state placement.
- `SNESRECOMP_COMPACT_OPERATIONS_O2=1` selects scoped GCC `-O2` for shared
  opcode and macro helpers. Check size after linking.
- [Packed layout](IR_BEFORE_PACKING.md#packed-code-and-data-layout) and
  [cache experiments](ANALYSIS_USAGE.md#experimental-cache-working-set)
  describe the generated executor, handler and ticket placement hooks.

## CPU code copied to WRAM

These switches belong to `v2regen regen`. Supply bank configurations at
the addresses where the CPU executes the code. For example, if a startup
routine copies 512 bytes from `$03:9000` to `$7E:3400`, use

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/gen \
  --relocate 03:9000,7E:3400,0x200
```

| Flag | Meaning |
| --- | --- |
| `--relocate SRC,DST,SIZE` | Repeatable. Source and destination are hexadecimal CPU addresses in `BB:AAAA` form. Size is a byte count in decimal or with a `0x` prefix. Each range must fit one bank. The destination must be WRAM or a low WRAM mirror. |
| `--superfx` | Accept a type `$13` Super FX image for 65816 regeneration and use its half-bank and linear CPU ROM windows. Build the GSU separately and enable `SNESRECOMP_SUPERFX` throughout the runtime and port. |

With packed CPU runs, `-fnative-relocated-loops` keeps loops wholly inside
declared copy destinations in generated C. It requires compact mode, packing
and at least one `--relocate` declaration. The decoder finds strongly
connected components, including self loops, using the full instruction
address and decoding state. Only decoded local edges count. A selected
PC stays unpacked for every width. This selection combines with any
`compact-hot-pcs.txt` exceptions. Neither the original ROM source nor
straight-line initialization outside the loop is selected by the copy.
Measure the final linked size and startup heap on small systems.

Each relocation is a promise made by the port. The original startup copy
must run before entry. Instructions and embedded jump tables in the mapped
range must match the supplied ROM bytes whenever executed. Data accesses
still use live memory. Declare each execution alias explicitly. Runtime code
patches and overlays that replace the same address require a separate port
strategy. The switch works independently of the cartridge type.

## Static Super FX translation

```sh
v2regen gsu --rom game.sfc --out build/program.c --report build/gsu.json
```

| Flag | Meaning |
| --- | --- |
| `--rom FILE` | Read a 32 KiB to 2 MiB power-of-two image, removing an optional 512-byte copier header. The GSU code comes from this image. No separate firmware file is needed. |
| `--out FILE` | Write C11 defining `g_sr_gsu_program`. Use `-` for stdout. |
| `--report FILE` | Write a JSON inventory with CPU launch evidence, deduplicated entries, normalized SHA-256, translated instructions, 256-byte code pages, [native regions, RAM groups and direct edges](PROJECT_INTEGRATION.md#compiled-gsu-regions), counted loop tails, fill, pixel and restoring division loops, Q15 fusion sites, selected indirect transfers and [static per-routine cost hints](PROJECT_INTEGRATION.md#compiled-gsu-regions) (`routines`). At least one output is required. |
| `--entry BB:AAAA` | Select a hexadecimal entry in ROM banks 00–5F. Repeat for multiple roots. An explicit list replaces automatic discovery. |
| `--exclude-entry BB:AAAA` | Remove a discovered or explicit launch root replaced by the host. Repeatable. Code reachable from retained roots is still translated. |
| `--experimental-even-ram` | Off. Use guarded [even-addressed RAM words](PROJECT_INTEGRATION.md#super-fx-graph-experiments) in loops. Unproven accesses keep the two byte lanes. |
| `--experimental-dead-pixel-reads` | Off. Keep the pixel-cache flush but omit a pixel read if its destination and flags are provably dead before any observer. |
| `--hook BB:AAAA` | Offer an existing decoded label to a [host region hook](PROJECT_INTEGRATION.md#optional-gsu-region-hooks). Repeat for multiple labels. Preserves launch discovery and records the chosen addresses under `program.hooks`. |
| `--max-instructions N` | Limit graph growth to N unique instruction addresses, default 65536. Overflow fails the translation. |
| `--experimental-guarded-loops` | Off. Combine [counted Super FX memory loops](PROJECT_INTEGRATION.md#compiled-gsu-regions) across blocks, including arithmetic, paired transfers and conditional exits. Sequential ROM inputs need a resident image or a side-effect-free pager peek. |
| `--experimental-mask-loops` | Off. Fold complete bit selection, conditional PLOT and counter loops under the original credit limit. |
| `--experimental-paired-branches` | Off. Select the required credit from the captured branch direction when both successors have compatible flag proofs. |
| `--experimental-loop-components` | Off. Move closed Super FX loop graphs into separate native functions. The page retains short grants, hooks and scalar restarts. |
| `--experimental-edge-locals` | Off. Forward register values between [native Super FX regions](PROJECT_INTEGRATION.md#compiled-gsu-regions) under the original execution credit check. Report eligible definitions and links separately. |
| `--experimental-page-clusters` | Off. Let two [GSU dispatch slots](PROJECT_INTEGRATION.md#compiled-gsu-regions) share one C function when static control flow connects them. Retains the original slot index. Compare code size, instruction misses and total elapsed time. |
| `--experimental-math` | Off. [Combine fixed-point math](PROJECT_INTEGRATION.md#composing-fixed-point-math) across ordinary Super FX region boundaries and report selected reductions in `program.math`. |
| `--experimental-region-layout` | Off. Try [256-byte dispatch slots and guarded LINK returns](PROJECT_INTEGRATION.md#super-fx-graph-experiments). The compiler keeps the previous layout when the new grouping fails its size or graph checks. Guarded returns can still apply. |
| `--experimental-rom-streams` | Off. Generate bounded [ROM stream loops](PROJECT_INTEGRATION.md#compiled-gsu-regions) for fixed sequences of R14 increments. This can increase code size and instruction misses. Compare linked size and timing on your target. |
| `SNESRECOMP_GSU_ALIGNED_RAM` | Off. Set to `1` when compiling the generated Super FX program if its work RAM is at least two-byte aligned. `sr_gsu_init` checks the requirement. See [compiled GSU regions](PROJECT_INTEGRATION.md#compiled-gsu-regions). |
| `SNESRECOMP_GSU_PROFILE` | Off. Set to `1` when compiling both the generated GSU C and `gsu.c`. Supply [a diagnostic sink](PROJECT_INTEGRATION.md#profiling-gsu-work) to count guest work by launch and PC. Leave off when timing the target. |
| `SNESRECOMP_SUPERFX` | Runtime CMake option, default OFF. Set ON to build the board and propagate the compile definition to consumers. For custom builds include `runtime/src/snes/gsu.c` and define `SNESRECOMP_SUPERFX=1` consistently across all units that use the runtime. |

The [integration guide](PROJECT_INTEGRATION.md#super-fx-cartridges) describes
scheduling, address mapping and the limits of the experimental backend.
GSU region formation, local linking and loop fusion run automatically.
They use the decoded GSU program and hook boundaries, independently of
the 65C816 optimization level.

## DSP-1 translation

```sh
v2regen dsp1 --firmware dsp1.bin --out build/dsp1_program.c --native-commands
```

| Flags | Use |
| --- | --- |
| `--firmware FILE`, `--out FILE`, `--layout MODE` | Read an 8192-byte image and write C. Word order defaults to `detect` and accepts `little` or `big`. |
| `--native-commands` | Specialize statically proven wait-to-wait phases on supported firmware. |
| `--experimental-phase-liveness` | Omit overwritten stack and flag writes in proven phases. Requires native commands. |
| `--experimental-extra-phase-limit N` | Try additional phases with a per-body graph limit up to 512 nodes. Zero keeps the original selection. Requires native commands. |
| `--experimental-projection-math` | Use verified fixed-point math for the DSP-1 `$06` phase. Requires native commands. |
| `--experimental-dsp1-hle` | Implement all verified command phases using fixed-point math for the supported firmware. Requires native commands. |

The guest-side `--experimental-dsp1-projection-ir` and firmware-side switches
act on different programs. See [DSP-1 integration](PROJECT_INTEGRATION.md#dsp-1-cartridges)
and [firmware verification](IR_BEFORE_PACKING.md#dsp-firmware-graph).
Keep both firmware and translated output local.

## Static analysis and code placement

| Command | Flags |
| --- | --- |
| `v2regen analyze`, `snesbuild analyze` | Select `--rom`, `--cfg-dir`, optional hexadecimal `--bank` and `--jobs`. Use `--format text` or `json`, `--verbose` (or `--v`), `--compare-authored` and `--strict` for reporting and conflict checks. `--no-write` preserves authored inputs. The driver adds `--root` and `--dry-run`. |
| `analyze` evidence | `--dispatch-analysis FILE` reads observed targets. `--out-analysis FILE` explicitly exports a deterministic database. See the [mapper restrictions](../README.md#cartridge-support). |
| `v2regen materialize`, `snesbuild materialize` | Provide `--root`, `--rom`, `--cfg-dir`, `--jobs` and a new `--out-dir`. `--allow-stubs` permits existing traps while preserving the equivalence gate. `--experimental-exact-direct-call-mx` selects the experimental width policy. |
| `v2regen cache-plan` | Supply `--regions FILE` and `--records FILE`, usable `--instruction-bytes` and `--data-bytes`, cache `--line-bytes` and estimated `--native-scale`. `--record-budget` limits original packed bytes selected for promotion. The default `-1` leaves that budget uncapped. |
| `v2regen emit-function` | Choose `--rom`, `--cfg-dir`, `--bank`, `--start`, `--m`, `--x` and optional `--name`. `--allow-unresolved` emits traps for unresolved indirect sites. |
| `v2regen sync-funcs`, `v2regen metadata` | Select `--cfg-dir`, `--gen-dir` and `--out` for declarations or metadata. For declarations only, `--gen-dir ''` reads configuration without inspecting generated exports. |

See the [region inventory](ANALYSIS_USAGE.md#inventorying-code-regions-before-paging)
and [cache-plan example](ANALYSIS_USAGE.md#experimental-cache-working-set)
before using a report as a placement input.

## Toolchains, SDKs and installation

| Command | Flags |
| --- | --- |
| `snesbuild doctor` | Inspect `--root`, `--rom`, `--toolchain-dir` and `--cmake`. Use `--require-build` to require native build tools. |
| `snesbuild runtime archive` | Select `--runtime-dir`, `--target`, `--output`, `--cache-dir`, `--jobs`, `--zig` and `--optimize` (default `-O2`). `--portable` disables target SIMD. `--private-module` builds a PIC archive for isolated native modules. `--verbose` lists compiled sources. |
| `snesbuild toolchain` | `--root`, `--cache-dir` and `--event-format` select paths and reporting. Use `--goos` and `--goarch` for pin or trim operations. `--dir` identifies an extracted release for in-place trimming. |
| `snesbuild toolchain pin` | Choose `--sdl`, `--sdl-ttf`, `--steam-deck-sdl` or `--steam-deck-sdl-ttf` to report the corresponding library pins. |
| `snesbuild sdl stage` | Set `--root`, `--target`, `--build-dir`, download `--cache-dir` and staging `--dir`. |
| `snesbuild sdl resolve` | Use `--goos`, `--goarch`, `--sdl-version` and `--ttf-version` for selection, or `--lock FILE` to reuse a resolved SDK offline. |
| `snesbuild install` | Set `--root`, `--binary`, `--rom` and `--destination`. `--event-format` selects human or JSONL output. Place the project root and ROM inside the destination tree. The launcher references that ROM. Adjacent SDL3 libraries and `<name>-native` modules with the host extension are copied alongside the executable. |

## Replay benchmarks

`snesbuild replay-bench` reads `--suite` (default `replay-bench.json`)
relative to `--root`. Set `--binary`, `--rom`, `--config`, optional `--save`
and repeat `--workload` to select cases. `--warmups` defaults to 1 and
`--runs` to 7. Use `--label` and `--output` to save a result, `--compare`
for a prior report or `--reference-binary` for adjacent paired runs.
`--max-regression-percent` defaults to 5 per workload and
`--max-suite-regression-percent` to 3 for the suite geometric mean.

### Opt-in semantic extensions

These switches use the normal guest pass resolver. Each stays opt-in at all
optimization levels. Use the corresponding `-fno-` form to disable a pass.

| Pass | Scope |
| --- | --- |
| `region-countdown` | Extend region-memory to a descending counter and a second advancing cursor. Guard the complete address window before executing. |
| `region-stack` | Allow balanced local register saves and temporary accumulator widths in region-memory with stack separation checks. |
| `region-multi-exit` | Allow several independently checked continuations for returning call loops with region-exits. |
| `predicate-ir` | Extend beam-polls with normalized byte logic predicates on the same polling edge. |
| `search-logic` | Search short immediate logic sequences independently of fusion and keep only strictly shorter equivalents. |

With one or more of the first three passes, `v2regen regen --region-profile FILE`
limits the additional specializations by measured guest header counts. See
[Analysis and configuration export](ANALYSIS_USAGE.md) for the format and
how to audit the decision in `--loop-region-report`.

| Additional opt-in pass | Scope |
| --- | --- |
| `semantic-rounds` | Compare two orders of search-logic, fusion and forward, retaining only strictly smaller local IR. |
| `semantic-compact` | Select recurring native templates and price dependent pairs for a packed executor. Explicit packed-pairs retains its own selector. |

### Interactive inspection

Use `v2regen regen --ir-report blocks.jsonl` to export typed operations
before and after the semantic passes. Combine with `--program-report` for
physical ROM ranges and indexed transfer evidence. The [local workbench](WORKBENCH.md)
runs these reports from `v2regen serve`. Use `--root` for another folder
or `--projects games.json` for an optional project catalog.

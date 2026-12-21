# snesrecomp-go

**snesrecomp-go is a static recompiler for SNES LoROM and HiROM games.**
It translates configured 65816 code into C and provides a portable runner
with a C11 API. Your project supplies the ROM, bank configuration, frame
loop and frontend.

[Compiler workbench](docs/WORKBENCH.md) · [Project goals](#project-goals) · [Choosing a toolchain](#choosing-a-toolchain) ·
[F-Zero benchmarks](docs/COMPARISON.md) · [Quick start](#quick-start) ·
[Cartridge support](#cartridge-support) ·
[Build and optimization flags](#build-and-optimization-flags) ·
[Runtime and toolchain settings](docs/BUILD_FLAGS.md) ·
[Command examples](docs/WORKFLOWS.md) · [Runner SDK](runtime/docs/README.md)

## Project goals

- **Tune performance for the target hardware.** Compile the generated C
  to native code for a PC port. On systems with tighter memory budgets, use
  [compact code generation](#build-and-optimization-flags) to share repeated
  code and measure the trade-off between size and speed. Experimental
  Nintendo DS ports use [platform hooks](runtime/include/snesrecomp/platform_hooks.h)
  to run audio on a second CPU and feed scanlines to a hardware renderer.
- **Keep the design of the port in your hands.** The toolchain focuses on
  recompilation, SNES hardware, builds and testing. You decide how to design
  a launcher, add multiplayer or [enhance graphics and audio](runtime/docs/GAME_ENHANCEMENT_INTEGRATION.md).
  You can replace individual routines with hand-written C as the port evolves.
- **Keep execution costs explicit.** The runner has no general 65816
  interpreter fallback, so it never silently switches to interpreting a
  routine the recompiler missed. A missing jump target can break a scene
  or stop the game.
  Check [dispatch reports](docs/WORKFLOWS.md#diagnose-dispatch-and-control-flow)
  and test paths such as loading a save, opening an optional menu or
  reaching an ending.

The optional packed executor runs only sequences selected at build time.
Packing can save memory at the cost of extra dispatch work. Use
[replay benchmarks](docs/BUILD_FLAGS.md#replay-benchmarks) and test on your
target hardware to check frame times.

## Choosing a toolchain

| What you want to build | Where to start |
| --- | --- |
| A custom port with control over generated code, memory use and the frontend | **snesrecomp-go** gives you the C generator, runner and tools to [measure your changes](docs/OPTIMIZATION_HANDOVER.md). |
| A port with more of the application set up for you | [RetroPortingToolKit/SNESRecomp](https://github.com/RetroPortingToolKit/snesrecomp) offers [project scaffolding](https://github.com/RetroPortingToolKit/snesrecomp/blob/main/docs/GETTING_STARTED.md), [shared launcher support](https://github.com/RetroPortingToolKit/snesrecomp/blob/main/docs/LAUNCHER_DESIGN.md) and an [interpreter fallback](https://github.com/RetroPortingToolKit/snesrecomp/blob/main/docs/MULTI_TIER.md) while you expand coverage. Features such as rollback multiplayer still need game-specific integration. |
| A hardware backend for game code you already write or generate | [sp00nznet/snesrecomp](https://github.com/sp00nznet/snesrecomp) provides a linkable C library with SNES hardware emulation and 65816 helpers. |

The [F-Zero benchmarks](docs/COMPARISON.md) compare `snesrecomp-go` and
RetroPortingToolKit (RPTK) on the same attract race. In a 4 MiB DS
emulator, 11 compiled routines cost an estimated **18,413 ARM9 cycles
per frame** with our generic settings and **96,621** with RPTK's lean
settings. Two map routines dominated the sample. The DS test used a
substitute runtime for RPTK. The report also compares complete desktop
programs on an Apple M2.

## What's included

| Component | What it does |
| --- | --- |
| `snesbuild` | Drives regeneration, analysis, CMake and hermetic builds, toolchain staging, installation and replay benchmarks from a project root. |
| `v2regen` | Exposes individual decoder, analysis, generation, optimization and verification steps. Use this for custom pipelines and experiments. |
| [`runtime/`](runtime/README.md) | Provides the generated-code ABI, CPU state and dispatch, cartridge and memory bus, DMA/HDMA, PPU, SPC700 and S-DSP, input, save states, diagnostics and host APIs. |

## Quick start

Build from this repository's root with Go 1.27.4 or newer. The tools use the
Go standard library and this module. A built CLI does not require Go or Python.

```sh
mkdir -p build
go build -o build/v2regen ./cmd/v2regen
go build -o build/snesbuild ./cmd/snesbuild
export PATH="$PWD/build:$PATH"
v2regen --version
snesbuild --version
v2regen help
snesbuild help
```

Both tools read their version and Git revision from the Go build metadata.
`version` and `--version` also show the target OS and architecture, and
mark a modified checkout as `dirty`. If the metadata is missing, the tools
report `dev` for the version and `unknown` for the revision. When building
from a source archive, pass `-ldflags "-X main.version=$VERSION -X main.revision=$REVISION"`
to `go build` to supply those values.

The full test suite compiles native fixtures. Use CMake 3.20 or newer, C11
and C++20 compilers, and a native build tool. The standalone runner requires
CMake 3.16 or newer. These checks use synthetic inputs and need no game ROM,
SDL installation or DSP firmware. Tests for optional tools and local
firmware run when those inputs are available.

```sh
go test ./...
cmake -S runtime -B build/runtime -DCMAKE_BUILD_TYPE=Release
cmake --build build/runtime --config Release
(cd build/runtime && ctest -C Release --output-on-failure)
```

### Run the counter example

The [counter example](examples/counter/README.md) generates a synthetic
32 KiB LoROM, recompiles one 65816 routine and links the generated C with
the runner. The test calls the routine three times and checks that work RAM
at `$0020` holds `1`, `2` and `3` in order. No game files are needed.

```sh
cmake -S examples/counter -B build/counter -DCMAKE_BUILD_TYPE=Release
cmake --build build/counter --config Release
ctest --test-dir build/counter -C Release -V
```

Add `-DCOMPACT_CODE=ON` to the first command to try compact generation.

### Explore a ROM in the browser

Run `v2regen serve` from any directory. Open the printed local URL to
pick a cartridge, inspect IR and ROM coverage, and export an editable C
starter project. No catalog is needed. See the [workbench guide](docs/WORKBENCH.md)
for folder discovery and configuration.

### Generate a game project

Keep game files in a separate directory. Pin this toolchain and its runner
together in the consuming project. A checkout at `snesrecomp-go/` is the
driver default. Use `--toolchain-dir` for another location.

```text
MyGame/
├── game.sfc                 local ROM
├── recomp/bank00.cfg        authored entry points, widths and dispatch rules
├── src/main.c               frontend, input and presentation
├── src/game_runtime.c       RtlGameModule, interrupts, hooks and frame loop
├── CMakeLists.txt           for CMake builds
└── snesbuild.ini            for manifest-driven builds
```

From the game directory, inspect the cartridge and decode a known address.
Here `00:8000` and the initial M/X flags are examples. Use the program bank,
address and live register widths that match your input.

```sh
v2regen rom-info --rom game.sfc
v2regen disasm 00:8000 --rom game.sfc --mx 1,1 --until-flow --raw
```

For a routine at that address, a minimal `recomp/bank00.cfg` is

```text
bank = 00
func Example 8000 entry_mx:1,1
```

`M` controls accumulator width and `X` controls index width. A set bit selects
8 bits. Add roots for other routines, `auto_vectors` for interrupt and reset
entries, and explicit dispatch, data or high-level emulation (HLE) rules as
needed. See the [bank format](docs/CFG_FORMAT.md) and
[project integration guide](docs/PROJECT_INTEGRATION.md).

```sh
snesbuild analyze --root . --rom game.sfc
snesbuild regen --root . --rom game.sfc
```

The driver writes `src/gen/*.c`, `recomp/funcs.h`, metadata and census
reports. Resolve unexpected control-flow traps before using the output.
`--allow-stubs` is useful during investigation. It leaves traps in place.
A clean census alone cannot prove every indirect target is covered.

Compile the generated units with your adapter and the matching runner.
For a configured CMake project use `snesbuild build --root . --config Release`.
`snesbuild all` combines regeneration and compilation. A manifest-driven
`snesbuild build --hermetic` uses Zig and the frontend libraries you supply
or stage. The [minimal runner example](runtime/examples/minimal_game/README.md)
shows how to consume the library without a ROM.

## Cartridge support

| Input | Scope |
| --- | --- |
| LoROM | The decoder maps the upper 32 KiB of each ROM bank. |
| HiROM | The decoder supports ROM windows in system banks and full cartridge banks, including addresses below `$8000` such as `C0:0100`. Keep the original CPU bank in the configuration. |
| Copier headers | The loader removes a 512-byte copier header when the file size matches that layout. `rom-info` reports the raw size, normalized identity, header and vectors. |
| ExHiROM | Header recognition is available. Recompilation rejects this mapper. |
| DSP-1 | Supports [HiROM boards and LoROM boards up to 1 MiB](docs/PROJECT_INTEGRATION.md#dsp-1-cartridges). Interpret or translate a separately supplied 8,192-byte firmware image. Large LoROM DSP-1 and DSP-2/3/4 boards remain unsupported. |
| Super FX | Experimental [static GSU translation](docs/PROJECT_INTEGRATION.md#super-fx-cartridges) from cartridge ROM with `v2regen gsu`. Opt in to the board runtime with `SNESRECOMP_SUPERFX`. Use `v2regen regen --superfx` for the type `$13` CPU program and `--relocate` for immutable code copied to WRAM. |

`rts-webs` and [saved analysis databases](docs/ANALYSIS_USAGE.md) support
both LoROM and HiROM. Whole-image scans visit each physical bank once.
HiROM scans use the full `C0–FF` banks. Pass `--bank 00` to `rts-webs`
to inspect just the upper-half mirror visible in CPU bank `00`.

## Build and optimization flags

### Guest optimization levels

`snesbuild regen`, `snesbuild all` and `v2regen regen` use the same guest
optimization levels. Omitting the level preserves the previous generator
settings. The C compiler has its own options. For example,
`snesbuild all -O1 --optimize=-O2` selects guest level 1 and host level 2
when using the hermetic build.

| Level | Generation policy |
| --- | --- |
| `-O0` | Reference output. Adds no passes. Explicit flags and project settings still apply. |
| `-O1` | Prove direct-call M/X widths locally, outline function entry bookkeeping, share matching return blocks and eliminate overwritten N/Z writes. |
| `-O2` | Level 1 plus guarded register and flag promotion for full native and compact builds. Specializes shared indexed dispatch, small loop callees and resident ROM record streams. Compact shipping builds also accelerate proven beam status polls. Also enables graph state elimination, guarded memory and lookup loops, exit and address optimizations, region sharing and a cost check on duplicate paths in compact shipping builds. Shares exceptional returns when direct routes are active. |
| `-O3` | Level 2 plus higher-level loop recognition, nested lookup and scatter, guarded fills and short guarded paths to RTS. Additional helpers can increase code size. Command dispatch remains a separate experiment. |
| `-Os` | Select the existing `--compact-code` policy. Includes level 1 passes and shares helpers, paired tails, IR routines, intersections and resolved dispatch. |
| `-Oz` | Size-first alternative to `-Os`. Pack eligible runs even without a native exception list. Shipping also enables narrower operands, handler families, literal sharing and packed flow. Measure final size and speed on the target. |

Choose one level. The last `-O` option wins. To combine speed passes with
compact code, use `-O2 --compact-code` or `-O3 --compact-code`.
Numeric levels leave the output representation and runtime contract alone.
Use `--compact-code --profile=shipping` to opt into whole-region passes.
Ordinary diagnostic builds at levels 2 and 3 include promotion and report
which compact-only passes were skipped. All compact generation requires
a full rebuild. Compact already includes the level 1 passes, so
`-O0 --compact-code`, `-O1 --compact-code` and `-Os` share a policy.
For a plain reference build, omit compact mode and use a clean output folder.

```sh
snesbuild regen -O1
snesbuild regen -O2 --compact-code --profile=shipping
snesbuild regen -O3 --compact-code --profile=shipping -fprofit
v2regen regen -O3 --compact-code --profile=shipping -fno-algorithm-fill \
  --out-dir build/test --funcs-out build/funcs.h \
  --optimization-manifest build/passes.json --optimization-report build/sites.json
v2regen regen -Oz --profile=shipping --out-dir build/small --funcs-out build/small.h
```

`--profile=shipping` requires compact generation and matching runtime
definitions. It removes diagnostic state and enables guarded WRAM access.
Even with `snesbuild all`, supply the matching shipping runtime settings
listed [below](#compact-representation).
`--profile=diagnostic` overrides a shipping setting in `compact-code.json`.
Without a profile argument, compact mode reads the project setting as before.
Use `-fNAME` and `-fno-NAME` for individual overrides, also spelled
`--f=NAME` and `--f=no-NAME`. The last setting for a name wins.
A disabled prerequisite blocks dependent passes. An explicit positive
override with unsatisfied prerequisites produces an error.

**Whole-program promotion** runs at `-O2` and `-O3`. Eligible routines get a
second C body that keeps registers and flags in locals. Guesses about guest
state are guarded, with a return to ordinary code on a miss. Use
`-fno-promote-state` for a comparison or a single-bank rebuild. Other levels
can request `-fpromote-state` explicitly. The pass works with packed and
native output and requires full regeneration.

**Width pruning** remains an explicit port choice at every level. Add
`-fdrop-unreached` only after checking indirect entry points and listing host
sources with `--host-source`. A missing variant has no ordinary fallback.
See [promoted code](docs/PROMOTED_CODE.md) for validation and size limits.

```sh
snesbuild regen -O2 --program-report build/program.json
snesbuild regen -O2 --compact-code -fdrop-unreached --host-source src/port \
  --promoted-report build/promoted.json --program-report build/program.json
```

The [program report](docs/PROGRAM_REPORT.md) contains static estimates for
platform tools such as [snesds fit](https://github.com/DerrickGold/snesrecomp-nds).
The platform chooses memory placement. Generating the report requires no replay.

Run `snesbuild regen -h` or `v2regen regen -h` for the current pass names.
Both accept the same `-f` options. Older scripts can keep using the
[compatibility switches](docs/BUILD_FLAGS.md#compatibility-switches).

Full regeneration writes `optimization-manifest.json` in the output
directory when a level, profile or override is supplied. Select a path with
`--optimization-manifest FILE`. See [the override list and coverage guide](docs/BUILD_FLAGS.md#guest-pass-overrides-and-evidence)
for dependencies and measured fast-path use.

### Compact representation

`--compact-code` is **opt-in**. Start with normal generation, then compare
the same inputs in an isolated output directory. From the game directory run

```sh
mkdir -p build
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/compact \
  --funcs-out build/funcs.h --compact-code --region-report build/regions.json \
  --region-root start=00:8000 --rom-read-hints build/reads.json
```

Include every generated C unit, including `compact_v2.c`. Use the matching
generated header and runtime. Measure the linked code, read-only data, RAM
and frame time separately. A smaller output can execute more dispatches.

| Selection | Effect |
| --- | --- |
| Regular generation | Emits native C with the normal diagnostics and live M/X dispatch. No compact configuration is required. |
| `--compact-code` | Shares native helpers, operands, equivalent routines, overlapping regions, dispatch and returns across banks. Requires full regeneration. |
| `recomp/compact-hot-pcs.txt` with compact mode | Lists one hexadecimal guest block PC per line to keep native. Eligible unlisted instruction runs can become packed records executed by shared handlers. This is a separate size/speed trade-off. |
| `recomp/compact-code.json` containing the JSON string `"shipping"` with compact mode | Strips entry names and optional dispatch diagnostics, and specializes proven WRAM accesses. Compile both generated code and runtime with `SNESRECOMP_COMPACT_SHIPPING=1` and tracing off. Avoid this profile if you require function names or WRAM observers. |
| `--experimental-*` | Individual opt-ins. Enabling compact mode alone does not request the experimental passes. |

### Regeneration and analysis

The following switches are shared by `snesbuild regen`, `snesbuild all` and
`v2regen regen` unless a specific command is named. Paths for the driver
are relative to `--root`. The low-level CLI uses the current directory.

| Flags | Use |
| --- | --- |
| `--rom FILE`, `--cfg-dir DIR`, `--out-dir DIR` | Set the ROM, bank configuration and generated C directory. Defaults are `game.sfc`, `recomp` and `src/gen`. |
| `--funcs-out FILE` | Write the generated declarations. The driver defaults to `recomp/funcs.h`. The low-level command omits this step unless requested. |
| `--jobs N`, `--max-unit-kib N` | Select parallel generation workers and split large C units between functions. The default split threshold is 4096 KiB. Zero disables it. |
| `--allow-stubs` | Let generation succeed with unresolved traps for investigation. |
| `--compact-code` | Enable the full-bank sharing and proof passes above. |
| `-fprune-proven-call-mx` | Eliminate impossible direct-call width cases using block-local proofs. Enabled by compact mode. |
| `-foutline-function-entry`, `-fshare-return-blocks` | Share entry bookkeeping and equivalent terminal blocks. Both are enabled by compact mode. |
| `-foutline-tail-transfers` | Share paired tail transfers. Requires compact mode and is included in it. |
| `-fshare-intersections`, `-fshare-ir-routines`, `-fshare-resolved-dispatch` | Share overlapping entry regions, closed routine bodies and resolved jump tables. All three require compact mode and are included in it. |
| `--rdnmi-read-sites` | Pass guest PCs for fixed RDNMI reads to the runtime. |
| `--no-hle-hooks` | [Measure generated game routines](#testing-without-game-hooks) without conditional replacement callbacks. Requires full regeneration and a decoded fallback for every replacement. |
| `--ship-hooks` | Strip optional RTS diagnostics. Requires compact mode and is automatic with the shipping profile. |
| `--analysis-db FILE`, `--experimental-proven-analysis` | Apply a ROM-bound database or derive closed dispatch and continuation facts during generation. Choose one. |
| `--experimental-exact-direct-call-mx` | Apply globally inferred call widths. These lack per-call proof. |
| `--experimental-sparse-dispatch` | [Store only populated width slots](docs/BUILD_FLAGS.md#sparse-dispatch) with the matching runtime layout. |
| `--experimental-direct-width-demand` | [Reduce direct-call and closed jump-table variants](docs/ANALYSIS_USAGE.md) while retaining live-width dispatch. Use isolated output. |
| `--experimental-pushed-tables`, `--experimental-callback-records`, `--experimental-command-streams` | Discover [indirect entries](docs/EXPERIMENTAL_STORED_TARGETS.md#pushed-tables-callback-records-and-command-bytes) from return tables, stored pointers and script commands. Available in `v2regen regen`. |
| `--indirect-target-report FILE`, `--indirect-source-range BB:AAAA-BB:AAAA` | Report evidence and optionally limit discovery to specified source ranges. |
| `--experimental-internal-tails` | Expose existing decoded internal tail destinations as resumable entries. |
| `--experimental-stored-targets` | Add candidate literal handler-slot targets as cold roots. The inventory can be incomplete. |

Generation workers share a read-only snapshot of the entry addresses in
each bank. Each worker decodes its own function and the compiler combines
the results in a stable order. Increasing `--jobs` does not run dependent
optimization passes out of order. To measure the entry scan on a synthetic
bank, run `go test ./internal/regen -run '^$' -bench '^BenchmarkRegenerateSharedBank$' -benchmem`.

Use an isolated `--out-dir` for experimental target and analysis passes.
See [analysis and materialization](docs/ANALYSIS_USAGE.md) for the rules on
configuration reduction, ROM identity and proof boundaries.

### Testing without game hooks

A port can use a conditional C replacement for speed, compatibility or
instrumentation. Normally the generated entry calls its predicate and
runs the guest body when the predicate declines. To test the generated
code alone, add `--no-hle-hooks` to `snesbuild regen`, `snesbuild all` or
`v2regen regen`. For example, compare these builds from the game root.

```sh
snesbuild all --compact-code --no-hle-hooks
# Run the same checks and record the results before rebuilding.
snesbuild all --compact-code
```

The switch removes `hle_func_if` rules in memory before graph discovery.
Authored function roots and widths remain. The next ordinary regeneration
restores the hooks without a configuration edit. The separate `--ship-hooks`
option controls RTS diagnostics. Device emulation, including DSP settings,
is unchanged. Disable any replacements registered directly by the port
(such as an interrupt callback) in the port's build as well.

Use a full regeneration with no external analysis facts. In `v2regen`,
omit the script option or use `--experimental-script-calls auto`. Explicit
script contracts can refer to disabled hooks. The audit rejects `hle_func`,
`hle_dispatch`, `hle_spc_upload` and `cop_dispatch` because they lack a
guaranteed decoded fallback. Check behavior before interpreting timings,
especially when a callback normally fixes device synchronization.

### Low-level generation and reports

These flags are available in `v2regen regen`. The project driver also accepts
`--optimization-report`, `--program-report`, `--promoted-report`, `--host-source`,
`--promote-budget` and `--promote-list` on `snesbuild regen` and `snesbuild all`.
The project driver resolves these paths relative to `--root`.

Clock optimizations are opt-in. No optimization level or compact profile
enables them. Ports with a scheduler can start with [clock hints](docs/ANALYSIS_USAGE.md#checkpoint-clock-hints)
and select individual refinements below. The reporting flags work independently.

| Flags | Use |
| --- | --- |
| `--banks LIST` | Limit regular generation to comma-separated hexadecimal banks. Incompatible with compact generation. |
| `--bank-chunk-threshold-kib N`, `--bank-chunk-pc-span N` | Set the size threshold and stable PC span for bank splitting. Defaults are 4096 KiB and 2048 address units. |
| `--clock-header FILE.h` | Generate a standalone [C11 clock lookup](docs/ANALYSIS_USAGE.md#c11-clock-lookup) from the same rows as `--clock-report`. Use `sr_clock_estimate` directly or `sr_clock_estimate_cached` with a caller-owned cache. Requires full regeneration. |
| `--clock-windows` | Experimentally lower branching WRAM loops into [resumable clock windows](docs/ANALYSIS_USAGE.md#resumable-clock-windows). Requires compact shipping, `-floops`, `--clock-hints`, a matching clock header and an adapter that can grant a bounded interval. |
| `--clock-hints` | Add [checkpoint clock hints](docs/ANALYSIS_USAGE.md#checkpoint-clock-hints) to literal native and packed block entries. Requires `--clock-header`. Enable `SNESRECOMP_BLOCK_CLOCK_HINTS=1` in the runtime and port to consume them. |
| `--clock-coarse` | Experimental. Make the clock hints [a constant block cost and an exact-checkpoint bit](docs/ANALYSIS_USAGE.md#coarse-clock-hints) instead of a timing row. Requires `--clock-hints`; not with `--clock-windows`. |
| `--clock-guards` | Refine [coarse device checks](docs/ANALYSIS_USAGE.md#guarded-and-shared-checkpoints) with IR bounds and live register guards on native and packed entries. Requires `--clock-coarse`. |
| `--clock-shared` | Use a constant checkpoint cost in a shared compact helper only when all callers agree with the full estimator. Requires compact code and `--clock-coarse`. |
| `--clock-wide` | Add the optional `sr_clock_wide_cost` retirement lookup for long blocks. Requires `--clock-coarse`. |
| `--clock-counters` | Batch [countdowns, shifts and video stores](docs/ANALYSIS_USAGE.md#clocked-loop-prefixes) within a scheduler grant. Requires compact code, `-floops`, `--clock-hints` and full block history (`-fno-entries`). |
| `--effect-report FILE` | Export [routine, loop and interrupt effects](docs/ANALYSIS_USAGE.md#routine-loop-and-interrupt-effects) and cost formulas for a full generation. |
| `--clock-report FILE` | Export [estimated 65C816 block costs](docs/ANALYSIS_USAGE.md#guest-clock-estimates) to JSON for a full regeneration. Diagnostic only. |
| `--loop-region-report FILE` | Write the [cross-function loop graph](docs/ANALYSIS_USAGE.md#cross-function-loops) as JSON for a full regeneration. Works with native and packed bodies. |
| `--optimization-report FILE` | Record compact sites, guard decisions, effective hook contexts and advisory [locality hints](docs/BUILD_FLAGS.md#guest-pass-overrides-and-evidence) in JSON. Requires full compact regeneration with either profile. |
| `--program-report FILE` | Describe the game for platform tooling: what runs when and how often, calls, helpers, memory. See [the program report](docs/PROGRAM_REPORT.md). |
| `--promote-budget N`, `--promote-list FILE` | Limit or name the routines that get a fast body. See [promoted code](docs/PROMOTED_CODE.md#choose-the-routines). |
| `--promoted-report FILE` | Write what became of every routine under [`-fpromote-state`](docs/PROMOTED_CODE.md), and why a block stays ordinary, in JSON. |
| `--host-source PATH` | Name a C file or folder of the port. `-fdrop-unreached` keeps every width variant that it calls. Repeat as needed. |
| `--region-report FILE` | Write JSON describing lowered regions and known paths. |
| `--region-root GROUP=BB:AAAA`, `--region-selector BB:AAAA`, `--region-dispatch GROUP=SITE,TARGET` | Assign a root, derive groups from a selector, or supply a group-specific dispatch assumption. Repeat as needed with the report. |
| `--rom-read-hints FILE`, `--rom-read-hints-only` | Report indexed reads that may identify reusable ROM data. The second flag stops before C emission. |
| `--experimental-parked-waits` | Park closed WAI loops in isolated output. Requires a host adapter that handles `RECOMP_RETURN_PARKED_WAIT` and resumes execution on the correct interrupt. |
| `--experimental-threaded-targets` | Add candidate handlers from threaded scripts, bounded threshold tables and call-through helpers. Keep the live dispatch check. Use isolated output. [Details](docs/EXPERIMENTAL_STORED_TARGETS.md#threaded-code). |
| `--experimental-threaded-continuations` | Group ROM-linked indexed jump handlers and guard direct branches with the live target, widths and return owner. Requires `--experimental-threaded-targets` and full compact shipping output. The fast path uses `SNESRECOMP_MINIMAL_ACTIVATION_STACK=1`. [Details](docs/EXPERIMENTAL_STORED_TARGETS.md#threaded-continuations). |
| `--experimental-script-calls auto`, `--experimental-script-calls PATH` | Specialize indexed short calls during full compact shipping generation. `auto` discovers public handlers from the final graph and ROM, preserves C wrappers and emits the adapter with compact code. A file specifies a bank, sites and explicit hook contracts. [Requirements and report](docs/EXPERIMENTAL_STORED_TARGETS.md#script-calls). |
| `--observed-dispatches FILE` | Supply repeatable, ROM-hashed dispatch observations as candidate roots in isolated output. They do not prove reachability is complete. |

### Experimental optimizations

Both regeneration drivers accept the `-f` options. The remaining
`--experimental-*` switches in these tables belong to `v2regen regen`.
Pass `--compact-code` and regenerate all banks. A positive count sets a budget. Zero leaves a budgeted pass off.
For ordering and proof requirements see [IR before packing](docs/IR_BEFORE_PACKING.md)
and [operation coverage](docs/IR_OPERATION_AUDIT.md).

| IR and native code | Use |
| --- | --- |
| `-ftuned-ir` | Specialize width-proven register writes and WRAM accesses, then fuse eligible register operations before choosing native or packed output. |
| `-fcomposed-ir` | Implies tuned IR. Propagate register and flag facts through intermediate rewrites before fusion. |
| `--experimental-dsp1-projection-ir` | Recognize guarded DSP-1 projection transactions before packing. Requires a matching DSP runtime and program. |
| `--experimental-native-hotpaths` | Specialize native blocks and outline indirect tails. |
| `--experimental-native-regions N` | Compile up to N recurring straight-line templates as native regions before packing. |
| `--experimental-native-short-runs` | Keep single-instruction runs native. |
| `--experimental-compact-alu packed` or `both` | Share ADC/SBC arithmetic in packed handlers or in both paths. |
| `--experimental-compact-nz` | Share live negative and zero flag updates in compact handlers. |

| Packed dispatch and locality | Use |
| --- | --- |
| `-fnative-relocated-loops` | Keep cycles in [declared WRAM code copies](docs/BUILD_FLAGS.md#cpu-code-copied-to-wram) native when other runs are packed. |
| `--experimental-packed-layout MODE` | Order `handlers`, `records` or `both` for locality. |
| `--experimental-packed-pairs` | Combine repeated adjacent instruction pairs. |
| `--experimental-inline-packed-dispatch` | Inline GCC threaded dispatch at each site. |
| `--experimental-packed-fast-count N` | Separate the first 1–253 frequency-ranked handlers for placement. |
| `--experimental-packed-secondary-calls` | Call separate secondary handlers. Requires a positive fast count. |
| `--experimental-packed-secondary-split N` | Separate the first 1–65534 secondary pointers. Requires secondary calls. |

The next group additionally requires the **shipping profile**. Packed
overrides such as `-fpacked-flow` require `-Oz`, `-fpacked-runs` or a
`compact-hot-pcs.txt` selection. Use `-fno-packed-runs` to compare with
native output. [Collect hot PCs](docs/HOT_BLOCKS.md) to keep busy blocks native.
Packing without a list produces a warning.

| Shipping experiment | Use |
| --- | --- |
| `-fdirect-routes` | Let calls use exact dispatch rows directly. |
| `-fNAME` | Select one semantic pass from the list below. Repeat to compose passes, e.g. `-fgraph-state -fregion-memory`. |
| `--experimental-decision-graphs N` | Compile bounded native decision graphs. |
| `--experimental-wram-regions MODE` | Extend a positive graph budget to checked `stores`, bounded `loops` or local scalar `continuations`. |
| `--experimental-native-select` | Specialize proven two-cursor selections. |
| `--experimental-shared-continuations N` | Share native helpers with multiple local exits. |
| `--experimental-native-spans N` | Compile shared arithmetic and WRAM spans within packed runs. |
| `--experimental-whole-runs N`, `--experimental-whole-run-locals` | Compile whole runs as direct native helpers. The locals pass needs a positive run budget and keeps proven CPU state local. |
| `-fpacked-flow` | Chain closed local branches and loops within one stream. |
| `-fpacked-narrow` | Shorten proven branches, handler IDs and shared address operands. |
| `-fpacked-families` | Parameterize related memory operations. |
| `-fpacked-literals` | Share high bits of literals and record pointers. |
| `--experimental-packed-tickets` | Combine a constant guest PC and a resident record offset in one argument. |
| `--experimental-packed-line-bytes N` | Group records by cache line. Requires a power of two from 2 through 4096 and layout `records` or `both`. |
| `--experimental-packed-placement FILE` | Read a JSON native budget, preferred block PCs and direct handler exchanges. |

The semantic pass names are `fusion`, `summaries`, `calls`, `library`,
`forward`, `scalars`, `graphs`, `partial`, `live`, `boundaries`, `profit`,
`nested`, `loops`, `chains`, `entries`, `proofs`, `shared-calls`, `callbacks`,
`gathers`, `beam-polls`, `ppu-writes`, `interrupt-frames`, `interrupt-dispatch`,
`interrupt-phases`, `interrupt-calls`, `interrupt-routes`, `interrupt-dma`,
`interrupt-registers`, `shared-proofs`, `region-state`, `graph-state`,
`region-profit`, `share-region-bodies`, `share-call-exits`,
`region-addresses`, `region-exits`, `region-traversal`, `region-lookups`,
`region-memory`, `algorithm-ir`, `ipl-streams`, `word-streams`, `algorithm-loops`, `algorithm-fill` and
`algorithm-dispatch`.

[Algorithm IR](docs/ANALYSIS_USAGE.md#algorithm-ir) adds typed expressions,
field layouts, induction variables and transitive function effects to the
guest graph. Use `algorithm-ir` for analysis only. The
`algorithm-loops` pass includes graph state and memory lowering and can
specialize complete traversals, nested calls, repeated arithmetic and
record scatter for either compact backend. Two additional choices build
on that pass. `algorithm-fill` specializes counted strided stores and
`algorithm-dispatch` recovers closed loops that use computed near returns.
Compact shipping at `-O3` selects loops and fills. Dispatch requires
`-falgorithm-dispatch`. Both need a matching runtime. See the
[lowering and guard rules](docs/ANALYSIS_USAGE.md#experimental-algorithm-lowering)
for runtime settings and fallback behavior.

The opt-in [IPL stream pass](docs/ANALYSIS_USAGE.md#ordered-device-loops)
uses the algorithm IR to identify token-polled sound uploads, including
the byte reader across a call. Use `-fipl-streams` with compact shipping
and a matching runtime. The runtime can batch a proven startup transfer
when the platform already provides a compatible packet service. Existing
packet callbacks keep exclusive control.

The independent `-fword-streams` pass covers a word payload and a separate
byte token. It uses the same owner and saved-status checks and requires
remote APU polling with packet transport. Both passes are opt-in.

[Graph state elimination](docs/ANALYSIS_USAGE.md#graph-state-elimination)
drops dead register and flag definitions in ordinary control flow before
packed or native placement. When combined with `live`, both passes use
one solver. The compiler keeps block edges until the rewrites stabilize,
then pairs instructions. Use [`ir_operations`](docs/BUILD_FLAGS.md)
to compare combined savings across builds without adding overlapping pass
counts. Graph state elimination works alone without cloning code. Combining
`-fgraph-state -fregion-state` also enables guarded local loops and subgraphs
with multiple exits. The
[whole-region state pass](docs/ANALYSIS_USAGE.md#whole-region-state) carries
registers and flags through loops with nested calls. It adds guarded native
helpers to compact native and packed builds. The optional
[region address analysis](docs/ANALYSIS_USAGE.md#region-address-analysis)
reuses bank and range checks across those helpers’ blocks and nested calls.
It implies `region-state` and composes with `graph-state`.
The [region exit pass](docs/ANALYSIS_USAGE.md#region-exits) adds checked index
steps, shared entry checks and safe continuations to `region-addresses`.
[Indexed traversals and lookup chains](docs/ANALYSIS_USAGE.md#indexed-traversals-and-lookup-chains)
can move bounds checks outside nested calls and generate shared code for
dependent WRAM reads and ordered writes. Both work with packed and native
compact output and keep the original code available on a guard failure.
[Complete memory loops](docs/ANALYSIS_USAGE.md#complete-memory-loops)
extend those passes to local loops with indexed loads, transforms and
stores. Use `-fgraph-state -fregion-memory` in a
compact shipping build to enable the memory passes.
Measure linked size and replay performance on the target before enabling
these experiments. The two
[video passes](docs/ANALYSIS_USAGE.md#experimental-video-passes) coalesce
unchanged `$4212` status reads and group ordered WRAM-to-PPU byte writes.
The [interrupt frame pass](docs/ANALYSIS_USAGE.md#experimental-interrupt-frames)
groups register saves and restores while leaving the handler body available
to the other passes. [Interrupt routes](docs/ANALYSIS_USAGE.md#experimental-interrupt-routes)
specialize hardware vector lookup, phase selection and nested calls.
Select them independently or use `interrupt-routes` for all three.
Two additional [interrupt passes](docs/ANALYSIS_USAGE.md#experimental-interrupt-register-programming)
group DMA channel setup (`interrupt-dma`) and ordered PPU or timer writes
(`interrupt-registers`). Both preserve transfer starts and repeated latch writes.
Add `shared-proofs` to share checks between adjacent write groups and
combine limits on reads from the same WRAM base. It does not enable other
passes. These passes support native and packed code and need the matching runtime.

Use [optimization reports](docs/ANALYSIS_USAGE.md#optimization-effectiveness)
to see which passes claimed each hardware store and compare site sets.
`go run ./cmd/optreport -h` shows how to join a report with linked symbol
sizes and optional external ARM9 execution counts. Reporting adds no guest
instrumentation.

The opt-in `gathers` pass groups indirect reads, direct-page
operations and self-contained hardware multiplies. It needs a compact
shipping runtime with `SNESRECOMP_FAST_BUS=2` and tracing disabled for the
fast path. The regular instructions remain available if the live bank,
indices, flags, direct page or observers make a group unsafe.

Selecting `calls`, `nested`, `proofs`, `share-call-exits`, `shared-calls` or
`callbacks` via `-fNAME` requests direct routes automatically. The `entries`
pass requires latest-block tracking with watchdogs off. Read the
[pass-specific prerequisites](docs/ANALYSIS_USAGE.md#experimental-direct-call-graphs)
before combining them.

### Project builds

`snesbuild regen` and `snesbuild all` share the driver settings below.
`snesbuild configure`, `build` and `all` also accept native build options.
Generation and compilation are separate steps. When changing output paths,
point the build at the same generated units and declarations.

| Flags | Use |
| --- | --- |
| `--root DIR`, `--toolchain-dir DIR` | Set the game root and toolchain checkout. Defaults are `.` and `snesrecomp-go`. |
| `--metadata-out FILE`, `--rts-report FILE`, `--rts-previous FILE` | Choose metadata and current/previous RTS census outputs. Defaults are under `saves/`. |
| `--run-tests`, `--go-command PATH`, `--no-tests` | Request Go tests after regeneration, select the Go executable or override a wrapper that requests tests. |
| `--event-format human` or `jsonl` | Select terminal or machine-readable output on `regen` and `build`. `all` has no event-format option. |
| `--generated-dir DIR`, `--funcs-header FILE` | Select generated compiler inputs. Defaults are `src/gen` and `recomp/funcs.h`. |
| `--build-dir DIR`, `--jobs N`, `--build-jobs N` | Select build output and parallelism. On `all`, `--jobs` controls generation and `--build-jobs` controls compilation. |
| `--cmake PATH`, `--generator NAME`, `--config NAME` | Select CMake, its generator and build configuration. The driver defaults to `RelWithDebInfo`. |
| `--cmake-arg ARG`, `--prefix-path DIR`, `--build-only` | Repeat extra configure arguments, set the package search prefix or reuse a configured build. |
| `--hermetic`, `--zig PATH`, `--manifest FILE` | Compile with Zig using the chosen executable and project manifest. Zig lookup checks `SNESBUILD_ZIG`, the project cache and `PATH`. |
| `--optimize LEVEL`, `--memory-budget SIZE` | Hermetic compilation defaults to `-O2`. Limit concurrent estimated memory with `auto` (half physical memory), `off` or a size such as `6GiB`. The jobs limit still applies. |
| `--target TRIPLE`, `--android-sysroot DIR` | Cross-compile to a Zig target and provide the NDK sysroot for Android. |
| `--sdl-include DIR`, `--sdl-lib DIR` | Supply SDL3 headers and libraries for a frontend that uses them. |
| `--input-id ID`, `--verbose` | Provide a verified immutable input identity for caching, or print hermetic compile commands. |

See the [runtime, SDK and auxiliary flags](docs/BUILD_FLAGS.md) for CMake
options, preprocessor definitions, DSP-1 translation, `cache-plan`, analysis,
SDK staging, installation and benchmarking. Use `v2regen regen -h` and
`snesbuild build -h` to check the exact switches in a local binary.

## Analysis and validation

| Task | Commands |
| --- | --- |
| Inspect ROM, code, data and call sites | `rom-info`, `disasm`, `xref`, `inspect`, `emit-function`, `chr-render` |
| Investigate dispatch and waits | `analyze`, `poll-census`, `rts-webs`, `dispatch-census`, `link-audit`, `stub-census` |
| Export verified configuration or generated declarations | `materialize`, `sync-funcs`, `metadata` |
| Investigate audio and coprocessors | `spc-disasm`, `apu-audit`, `dsp1`, `gsu` |
| Check execution and state | `trace-inspect`, `trace-diff`, `wram`, `mx-diff`, `opcode-diff` |
| Merge [hot block counts](docs/HOT_BLOCKS.md) into a sorted list of guest PCs. Set the minimum peak executions per tick with `--rate` and omit individual PCs or ranges with repeatable `--exclude`. | `hot-blocks` |
| Compare generation and performance | `baseline capture`, `baseline verify`, `cache-plan`, `replay-bench` |

[Command examples](docs/WORKFLOWS.md) cover tracing, audio capture, replay
gates and cross-compilation. The [optimization guide](docs/OPTIMIZATION_HANDOVER.md)
describes a static-first workflow. The [runner API](runtime/docs/API_REFERENCE.md)
and [enhancement guide](runtime/docs/GAME_ENHANCEMENT_INTEGRATION.md) cover
native hooks, graphics layers, extended audio and host integration.

## License and credits

The original toolchain and runner code use the [MIT license](LICENSE).
This Go port builds on Matthew Stanley's Python `snesrecomp` and the work
of its contributors. Eric Tomasso's Snaggletooth supplies the attributed
S-DSP and uPD77C25 components. See [attribution](ATTRIBUTION.md),
[third-party notices](THIRD_PARTY_NOTICES.md), [runtime provenance](runtime/PROVENANCE.md)
and [license scope](LICENSE_SCOPE.md).

Keep game ROMs, cartridge firmware, ROM-derived C, translated firmware,
extracted assets and gameplay captures in your own project. The toolchain
license does not grant rights to those materials.

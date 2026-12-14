# Runtime and auxiliary build flags

The [main flag reference](../README.md#build-and-optimization-flags) covers
`v2regen regen` and `snesbuild regen`, `configure`, `build` and `all`.
This guide covers the companion commands, runtime build settings and
target-specific compiler hooks. Check `COMMAND -h` for the local defaults.
Paths for `snesbuild` are relative to `--root` unless stated otherwise.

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
| `SNESRECOMP_BLOCK_TRACE_MODE` | `0` full records, `1` PC ring, `2` latest PC only. Check host dependencies on block history before reducing it. |
| `SNESRECOMP_BLOCK_TRACE_CAPACITY`, `SNESRECOMP_COLD_BLOCK_HISTORY` | Capacity defaults to 1024 and must be a positive power of two. Cold history defaults off and allows relocating unused ring storage in latest-PC mode. |
| `SNESRECOMP_EDGE_DIGEST_BUFFER_BYTES` | 65536 bytes for execution-edge digest buffering. |
| `SNESRECOMP_SEMANTIC_DISPATCH_TRACE` | Off. Opt in to semantic dispatch tracing for comparisons between lowering strategies. |
| `SNESRECOMP_DISPATCH_CACHE` | 256 entries, two per set. Use zero to disable or a power of two of at least two. |

| Bus, audio and scanlines | Default and effect |
| --- | --- |
| `SNESRECOMP_FAST_BUS` | `0` general bus, `1` specialized bank-zero calls, `2` inline eligible low RAM reads and shipping stores. Measure the instruction footprint. |
| `SNESRECOMP_FAST_BUS_HIROM_SIZE` | Unset. Supply a verified power-of-two image size in bytes for direct upper-half HiROM mapping at bus level 2. |
| `SNESRECOMP_FAST_BUS_DSP1_WORDS` | Defaults on with a known HiROM size, off otherwise. Coalesce eligible DSP-1 register transfers. |
| `SNESRECOMP_FAST_WRAM_CALLS` | `0`. Combine supported dispatch calls for unobserved low-WRAM frames in shipping builds. |
| `SNESRECOMP_ROM_PAGING`, `SNESRECOMP_ROM_WORD_ACCESS`, `SNESRECOMP_ROM_SHADOW` | Platform-specific ROM access. Word reads default off and need the platform read16 hook. Shadow checks retain observed access. |
| `SNESRECOMP_HDMA_WORD_WRITES` | `1`. Combine unobserved paired register writes. Zero retains byte writes. |
| `SNESRECOMP_HDMA_REPEAT_FAST` | `0`. Reuse an active descriptor for eligible repeated WRAM transfers. |
| `SNESRECOMP_HDMA_MATRIX_SPANS`, `SNESRECOMP_HDMA_MATRIX_PLAN` | Both off. Allow a compatible read-only scanline sink to consume matrix runs under the runtime's safety checks. |
| `SNESRECOMP_BATCH_APU_POLLS` | `1`. Set to zero for individually timed polling. Check the audio backend before changing this. |
| `SNESRECOMP_COALESCE_EXTERNAL_APU` | `0`. With platform hooks, an external backend that queues advances may accept up to 32,768 cycles per frame-end call. A port-write callback or active port-apply tracing keeps the 256-cycle limit. This does not batch port accesses. |
| `SNESRECOMP_LOCAL_DSP` | `1`. Disable local audio DSP clocking only if a host implements it. |
| `SNESRECOMP_EXTERNAL_SPC_PC_HISTOGRAM` | `0`. Omit built-in SPC counter storage when the host provides it. |
| `SNESRECOMP_DSP1_DIRECT_PROJECTION` | Enable the cartridge projection API for the guarded projection IR path with a compatible native program. |

Placement macros default to ordinary placement or inherit their category.
The port supplies section attributes and a matching linker layout.

- `SNESRECOMP_HOT_CODE`, `SNESRECOMP_HOT_TRANSFER`, `SNESRECOMP_HOT_DISPATCH`
  and `SNESRECOMP_HOT_PACKED_HELPER` select function placement.
- `SNESRECOMP_HOT_VIDEO` and `SNESRECOMP_HOT_VIDEO_DISPATCH` select video code.
- `SNESRECOMP_HOT_BSS`, `SNESRECOMP_HOT_DATA`, `SNESRECOMP_HOT_DISPATCH_BSS`
  and `SNESRECOMP_HOT_DISPATCH_DATA` select state placement.
- `SNESRECOMP_COMPACT_OPERATIONS_O2=1` selects scoped GCC `-O2` for shared
  opcode and macro helpers. Check size after linking.
- [Packed layout](IR_BEFORE_PACKING.md#packed-code-and-data-layout) and
  [cache experiments](ANALYSIS_USAGE.md#experimental-cache-working-set)
  describe the generated executor, handler and ticket placement hooks.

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

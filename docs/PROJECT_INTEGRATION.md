# Project integration

This guide describes the contract between the shared `snesrecomp-go` module
and a per-game project. The toolchain is game-agnostic; ROM knowledge, authored
configuration, frontend code, and game-specific runtime policy stay in the
game repository.

For the graphics-producer, widescreen, separated-layer, and enhanced-audio
workflow, continue with
[`GAME_ENHANCEMENT_INTEGRATION.md`](../runtime/docs/GAME_ENHANCEMENT_INTEGRATION.md).

## Recommended layout

```text
MyGameRecomp/
├── CMakeLists.txt
├── game.sfc                    # user supplied; never committed
├── recomp/
│   ├── bank00.cfg              # one per configured LoROM or HiROM bank
│   ├── bank01.cfg
│   └── funcs.h                 # generated; never committed
├── src/
│   ├── gen/                    # generated C; never committed
│   ├── main.c                  # host frontend and ROM verification
│   ├── config.h                # optional project/frontend configuration
│   ├── config.c
│   ├── game_cpu_infra.c        # RtlGameModule registration
│   └── game_rtl.c              # frame loop, interrupts, HLE hooks
└── snesrecomp-go/              # this module
```

The module may instead be a sibling checkout or submodule. Do not rely on a
particular relative path: set `SNESRECOMP_GO_ROOT` in CMake and pass explicit
CLI paths so either arrangement works.

## Generation pipeline

For end users and cross-platform automation, `snesbuild` owns the ordered
pipeline and all sidecars:

```sh
snesbuild regen --root . --rom game.sfc
snesbuild build --root .
# or: snesbuild all --root . --rom game.sfc
```

This path uses no shell utilities. A downloaded `snesbuild` binary also needs
no Go installation. The individual `v2regen` commands below remain useful for
CI composition and recompiler development.

Build one binary and reuse it for every stage:

```sh
mkdir -p build
(cd snesrecomp-go && go build -o ../build/v2regen ./cmd/v2regen)

build/v2regen regen \
  --rom game.sfc \
  --cfg-dir recomp \
  --out-dir src/gen \
  --funcs-out recomp/funcs.h \
  --jobs 8

build/v2regen stub-census --gen-dir src/gen
```

## Optional native modules

An authored manifest with `module = true` builds a desktop shared library
instead of an executable. Pass it to `snesbuild build --hermetic --manifest
path/to/module.ini`, with separate `--generated-dir`, `--funcs-header` and
`--build-dir` paths. Source and include entries remain relative to the project
root. A module is reported as the `game-binary` artifact, using the target's
`.dll`, `.dylib` or `.so` extension and no `lib` prefix.

For automatic installation, give each sidecar a `<name>-native` manifest
name and place it next to the game executable. `snesbuild install` copies
matching host-format sidecars and SDL3 libraries. Keep unrelated modules
in a separate build directory.

Modules use PIC and hidden symbols. The game must explicitly export its host
ABI and implement `sr_native_module_abort` for the module's generated/runtime
abort boundary. Linux also binds internal references locally. Keep runtime
objects and generated symbols private: sharing the executable's mutable
runtime state would mix the two games.

Private builds force-include `snesrecomp/support/native_module.h` to declare
the abort hook with C linkage before C++ standard headers import it. The hook
does not return; a C++ implementation must also be `noexcept`.

Binary SDK distributions must also include the runtime archive produced by
`snesbuild runtime archive --private-module`; its filename has `_module`
before the archive extension. A module never links the ordinary executable
runtime archive. Development builds can fall back to runtime sources, but a
source-free SDK needs this separate private archive and the public headers.

The experimental `regen` flags `--experimental-proven-analysis`,
`--experimental-stored-targets` and `--experimental-internal-tails` are
available for isolated module generation. They require a generated output
directory separate from the canonical `src/gen`; established game generation
does not opt into them automatically.

## Machine process contract

External project installers must request `--event-format jsonl` on `regen`,
`build`, `toolchain`, and `install`. In that mode stdout contains exactly one
JSON object per line; human and child-process output is carried inside escaped
`diagnostic` events. Exit status remains authoritative.

Every object has `"schema":"snesbuild-event"` and `"version":1`. Version 1
defines `phase`, `progress`, `artifact`, and `diagnostic` event types. Progress
events include a phase plus completed/total units. Artifact events include a
kind and absolute path; hermetic builds report `game-binary`, and install
reports the installed `game-binary`, `launcher`, and any `shared-library`
artifacts.

```sh
snesbuild regen --root . --rom game.sfc --event-format jsonl
snesbuild toolchain fetch --root . --event-format jsonl
snesbuild build --root . --hermetic --event-format jsonl
snesbuild install --root . --binary /absolute/build/MyGame \
  --rom /absolute/game.sfc --destination /absolute/playable \
  --event-format jsonl
```

Consumers must reject an unknown schema or version and must not infer artifact
paths or progress from diagnostics. Cancellation should terminate the
`snesbuild` process tree so compiler children do not survive their orchestrator.

`regen` writes bank translation units, `dispatch_v2.c`, and
`unresolved_stubs_v2.c`. It converges cross-bank discovery and variant routing
before replacing output, preserves deterministic source order across workers,
and removes stale bank parts when the translation-unit split changes.

A bank of 4 MiB or more of generated source is split into stable $800-byte PC
chunks (`bankXX_partNN_v2.c`). A chunk whose function source exceeds the unit
limit (`--max-unit-kib`, default 4096, `0` to disable) is divided further. Its
PC range is halved at fixed, aligned points until each piece fits, giving
`bankXX_partNN_PPPP_v2.c` units named by their first PC. Aligned boundaries
mean an edit rarely moves one. Division moves whole definitions and nothing
else: every member of a resumable region stays with its private body, and
bodies, aliases, dispatch registration, M/X routing and continuations are
unchanged. A single function or region larger than the limit stays whole, and
regen names it in its output. Direct
`v2regen regen` keeps header output opt-in; pass `--funcs-out` as above to emit
the matching declaration header in the same command. When omitted, it prints
the exact `sync-funcs` next step rather than leaving the later missing-header
failure unexplained. The higher-level `snesbuild regen` always synchronizes the
header.

`stub-census` covers unresolved gotos, dispatch bounds, unresolved indirect
jumps, inline invalid-target traps, and target bodies in
`unresolved_stubs_v2.c`; it collapses M/X variants to logical sites/targets.
`link-audit` answers a different question: it follows generated/source
references and reports trap-containing functions as live or orphan. Its trap
classification covers unresolved gotos, computed indirect jumps, dispatch
bounds, and unresolved target stubs. Function counts can exceed the logical
site count when multiple reachable M/X variants contain the same trap. Missing
exact-M/X guards are reported on a separate line: they are fail-closed width
safety checks, not additional unresolved-control-flow sites. A reachable guard
still requires replay coverage, and `[missing-mx-variant]` belongs in every
release replay manifest's hard-diagnostic list.

Use strict `regen` and `stub-census` in CI. During initial bring-up,
`regen --allow-stubs` writes all output while reporting unresolved control flow;
that flag is a diagnostic escape hatch, not a release mode.

Recommended additional gates are:

```sh
go -C snesrecomp-go test ./...
build/v2regen link-audit --gen-dir src/gen --src-dir src \
  --runtime-dir snesrecomp-go/runtime/src
build/v2regen rts-webs --rom game.sfc --cfg-dir recomp --suggest
```

## CMake integration

`runtime/runner.cmake` exports a source list, two include classifications, and
a target configuration helper:

- `SNESRECOMP_RUNNER_SOURCES`: shared C11 runtime sources plus the private
  C++20 audio and cartridge DSP translation units.
- `SNESRECOMP_RUNNER_PUBLIC_INCLUDE_DIRS`: supported namespaced SDK headers.
- `SNESRECOMP_RUNNER_PRIVATE_INCLUDE_DIRS`: runner implementation headers.
- `snesrecomp_configure_runtime_target(target)`: applies the public/private
  boundary, public C11/private C++20 requirements, SIMD selection, and bitset
  configuration.

Ordinary optimized builds retain the supported runner event/audio observer
services. The project-owned runtime JSONL/watch consumer is optional:
`SNESRECOMP_ENABLE_TRACE_RECORDER=ON` compiles it and enables the
`SNESRECOMP_TRACE_FILE`, `SNESRECOMP_TRACE_WATCH_FILE`, and
`SNESRECOMP_TRACE_CHANNELS` controls. Leave it off in play and packaged builds
to remove its formatter, ring, and generated entry/call probes.
`SNESRECOMP_ENABLE_TRACE=ON` adds deep generated-CPU opcode/boundary
instrumentation, local trace rings, and a link stub, and implies the runtime
recorder. The historical TCP debug server was intentionally not carried into
the independent runner.

```cmake
cmake_minimum_required(VERSION 3.16)
project(MyGameRecomp LANGUAGES C CXX)
set(CMAKE_C_STANDARD 11)

set(SNESRECOMP_GO_ROOT "${CMAKE_SOURCE_DIR}/snesrecomp-go")
include("${SNESRECOMP_GO_ROOT}/runtime/runner.cmake")

find_package(SDL3 CONFIG REQUIRED)
file(GLOB GAME_GEN_SOURCES CONFIGURE_DEPENDS
     "${CMAKE_SOURCE_DIR}/src/gen/*.c")
if(NOT GAME_GEN_SOURCES)
  message(FATAL_ERROR "Run the project regeneration script before building")
endif()

add_library(snesrecomp_runtime STATIC
  ${SNESRECOMP_RUNNER_SOURCES})
snesrecomp_configure_runtime_target(snesrecomp_runtime)
add_library(snesrecomp::runtime ALIAS snesrecomp_runtime)

add_executable(MyGame
  ${GAME_GEN_SOURCES}
  src/main.c
  src/config.c
  src/game_cpu_infra.c
  src/game_rtl.c)

target_include_directories(MyGame PRIVATE
  "${CMAKE_SOURCE_DIR}/src"
  "${CMAKE_SOURCE_DIR}/recomp")

target_compile_definitions(MyGame PRIVATE
  SNESRECOMP_TRACE=$<BOOL:${SNESRECOMP_ENABLE_TRACE}>
  SNESRECOMP_REVERSE_DEBUG=0)
target_link_libraries(MyGame PRIVATE
  snesrecomp::runtime SDL3::SDL3)
```

The runner must be its own static-library target. Game and generated
translation units compile against public headers only; they do not compile or
reference runner implementation objects. With an installed or vended SDK, use
the equivalent package target:

```cmake
find_package(snesrecomp-runtime CONFIG REQUIRED)
target_link_libraries(MyGame PRIVATE snesrecomp::runtime)
```

The example uses SDL3 for the frontend. Projects using another host can
omit the SDL3 package lookup and link their own frontend dependencies.

## Required project layer

The shared runtime supplies CPU state, LoROM and HiROM memory routing, PPU/APU/DSP/SPC,
DMA, save-state primitives, tracing hooks, and generated dispatch support. It
does not supply a complete application. A game project owns:

1. **ROM handling.** Resolve a user-provided path, verify the expected
   checksum/region/revision, then pass the bytes to `SnesInit`. Never compile or
   package the ROM into the executable.
2. **Frontend.** Create the window/audio device, map input, present the PPU
   framebuffer, and drive `RtlRunFrame` or the project's equivalent loop.
3. **Project configuration.** Define any config types, files, and settings the
   chosen frontend needs. The shared runtime does not impose a config schema.
4. **Game registration.** Define one immutable, versioned `RtlGameModule`, call
   `RtlRegisterGame(&game_module)` before `SnesInit`, require
   `SR_RESULT_OK`, and keep the module and every referenced table alive for the
   process lifetime. Registration is rejected while a runner exists.
5. **Frame/interrupt policy.** Supply `run_frame`, optional `draw_ppu_frame`,
   reset entry, NMI/IRQ invocation, any coroutine/yield policy, and the
   recovered ordering of body slices, interrupt handlers, and scanout. A host
   tick is not a universal hardware phase; record the evidence for the chosen
   cyclic boundary in the project.
   Stack-preserving coroutines must switch to the host through
   `cpu_yield_execution(callback, context)`, including native VBlank waits
   outside optional block checkpoints. This retains compiled return scopes
   and flat-tail ownership across the next host tick. The callback returns to
   the same activation; it does not authorize reset, state replacement, or
   abandonment followed by resumption. Games using ordinary frame returns
   need no wrapper. Terminal shutdown still clears abandoned contexts.
6. **HLE hooks and required symbols.** Every C symbol named by `hle_func`,
   `hle_func_if`, or `hle_dispatch` in a cfg must be implemented by the game
   project with the generated `CpuState *` ABI. `snesrecomp/game/required_symbols.h`
   collects the non-cfg symbols the runner references but does not define
   (currently `RtlApuLock`/`RtlApuUnlock`); `snesbuild doctor` checks both. An
   `hle_func_if` predicate returns `bool` and must not mutate CPU or emulated
   state. Doctor uses `snesbuild.ini`'s actual source list. Ordinary definitions
   are verified; unusual macro-authored definitions are reported as unverified
   and left to the native linker instead of being rejected heuristically.
   Games whose COP handlers rewrite the interrupted PC can opt into
   [`cop_dispatch`](CFG_FORMAT.md#cop_dispatch-c_function). Its helper takes
   the CPU, source PC and a resume-PC output, executes the interrupt, and
   preserves native nonlocal return results; it is also checked by Doctor.
   This avoids decoding inline script
   arguments as instructions while retaining the original caller's stack.
7. **Game-specific hardware workarounds.** Put ROM-address policy in the game
   layer. `RtlGameExecutionApi.read_rdnmi` may override a `$4210` read (return
   `-1` for shared behavior), and `recover_dispatch_miss` may opt verified
   dispatch sites into the shared recovery mechanism. Leave both NULL unless
   needed.

A minimal registration unit looks like:

```c
#include "snesrecomp/game/bootstrap.h"
#include "game_rtl.h"

static const RtlGameIdentity kGameIdentity = {
  .struct_size = RTL_GAME_IDENTITY_V1_SIZE,
  .game_id = "my_game",
  .display_name = "My Game",
  .save_name_prefix = "save",
};

static const RtlGameExecutionApi kGameExecution = {
  .struct_size = RTL_GAME_EXECUTION_API_V2_SIZE,
  .run_frame = &RunOneFrameOfGame,
  .draw_ppu_frame = NULL,
  .read_rdnmi = NULL,
  .recover_dispatch_miss = NULL,
};

const RtlGameModule kGameModule = {
  .abi_version = RTL_GAME_MODULE_ABI_VERSION,
  .struct_size = RTL_GAME_MODULE_V2_SIZE,
  .capabilities = RTL_GAME_MODULE_CAP_IDENTITY |
                  RTL_GAME_MODULE_CAP_EXECUTION,
  .identity = &kGameIdentity,
  .execution = &kGameExecution,
};

/* Before SnesInit: */
if (RtlRegisterGame(&kGameModule) != SR_RESULT_OK)
  return false;
```

Add `RtlGameLifecycleApi`, `RtlGameStateProviderApi`, or `RtlGameAudioApi`
only when the project needs those contracts, and set the matching module
capability bit. The lifecycle initialization callback gets callback-lifetime
mutable ROM bytes for verified game patches. The runner installs state
providers and revokes them at shutdown; game code does not call private runner
binding functions. Audio sub-capabilities independently opt into SPC upload,
voice classification, and extended-audio safe points.

## Ownership matrix

The runner implements SNES hardware. It does not implement an application, and
several of the gaps are silent rather than loud. This table is the contract;
the "symptom if missing" column is the one worth reading first.

| Area | Runner provides | Game must provide | Symptom if missing |
| --- | --- | --- | --- |
| Frame loop | `RtlRunFrame`, watchdog, host-tick counter | `RtlGameExecutionApi.run_frame` and a recovered body/NMI/scanout schedule | game can boot and render but advance at the wrong stable rate or present stale HDMA/PPU state |
| Reset / main loop | generated `ResetHandler` | call it, and **service tail calls** (below) | reset unwinds silently; NMI keeps firing against a game that never started |
| NMI / IRQ | `RtlGameFrameComplete` reports `NMI_ENTERED`; `auto_vectors` registers every live native M/X variant | push an interrupt frame, dispatch the vector target using the live M/X state, restore | a fixed-width call misdecodes width-sensitive pushes/pulls; an unbalanced frame makes `RTI` corrupt `P` |
| Rendering (when video is requested) | per-line render, `$420C`-owned HDMA, margins via `run_ppu_scanout` | `draw_ppu_frame` that drives it once per frame | **nothing is ever rasterized**; frames advance over a black canvas |
| Canvas (when video is requested) | writes into a host buffer | `bind_ppu_output_surface`, `SR_PPU_OUTPUT_MAIN`, `scale` **must be 0** | PPU has nowhere to draw; black canvas |
| Canvas format | colour in the low 24 bits, **top byte left zero** | present as `XRGB8888`, not `ARGB8888` | every pixel is alpha 0 and blends away to black |
| Input | `SwapInputBits` on register reads | 12 bits per controller in `RtlRunFrame` (player 2 at bits 12-23) | every button dead or mapped to the wrong function |
| APU lock | calls `RtlApuLock`/`RtlApuUnlock` | define both (see `game/required_symbols.h`) | link error naming an unfamiliar symbol |
| Audio | SPC, DSP, mixing | `RtlGameAudioApi` only for upload/routing/extension | silence, with no diagnostic |
| Hardware polling | deterministic progress for modeled status/counter registers and APU catch-up | HLE only a documented, title-specific timing dependency the shared model cannot express | a genuinely unmodeled spin can still consume no emulated time and hang |

Reset begins in M1/X1 and can call its generated variant directly. Native NMI
and IRQ preserve the interrupted M/X flags. A project using only
`auto_vectors` must therefore enter their known vector PC through
`cpu_dispatch_pc`/`cpu_dispatch_pc_from` after pushing the interrupt frame;
the generated registry selects the live-width variant. Calling a fixed
`I_NMI_M1X1` or `I_IRQ_M1X1` symbol is valid only when the game has proved and
authored that invariant explicitly.

Hardware register state has exactly one owner. A `$420C` write arms the runner's
DMA channels and `run_ppu_scanout` consumes that state directly. The
zero-initialized `SrPpuScanoutRequest` preserves normal hardware behavior;
`hdma_suppress_mask` may disable selected channels for explicit enhancement
policy, but can never enable one or mutate the saved `$420C` state. Do not keep
a game-side HDMAEN shadow or echo a register value into the scanout request.
Use `query_dma_state` when diagnostics need to observe the current mask.

The recompiler does not provide a cycle-exact CPU clock, but generic polling is
still runner responsibility. `$4212` and SLHV/OPHCT/OPVCT share one saveloaded,
deterministic beam model. Status reads advance it in bounded master-cycle steps;
an SLHV latch advances one synthetic scanline so a loop waiting for the beam to
leave a range makes progress. This is a liveness and ordering contract, not a
promise of dot-accurate timing. If a title depends on tighter timing, put that
ROM-address policy in a narrowly scoped HLE and document the unsupported timing
assumption rather than replacing the generic register globally.

Run `snesbuild poll-census` before the first interactive build. Its explicit
`--registers` list accepts hardware addresses, APU ports, and 16-bit WRAM flags.
With the default `--interrupt-sync`, it also follows decoded direct calls and
tail transfers from the ROM's NMI/IRQ vectors, intersects their low-WRAM writes
with decoded reads, and checks those synchronization candidates for polling
loops. The report names the interrupt roots and writer PCs; it does not assume
that every interrupt-written value is a frame gate or authorize an HLE.

Once the first scene with audible output is reachable, capture an APU audit
before diagnosing game-specific audio policy:

```sh
SNESRECOMP_APU_AUDIT_PREFIX=saves/first-audio ./build/MyGame game.sfc
snesbuild apu-audit --root . --prefix saves/first-audio --strict
```

The prefix must be present before `SnesInit`; it gates the otherwise-inert ARAM
write bitmap and audio event ring. Exit normally, or call
`RtlCaptureApuAudit` at a safe emulation-thread point. Treat a silent capture
as inconclusive. Every live or observed SRCN should reach a BRR end under
16-bit ARAM wrapping, have a valid loop target, and have complete write
coverage. Review every changed-value port overwrite; same-value rewrites are
reported separately. Some protocols intentionally coalesce values, but a
marker replaced before an SPC read is exactly the failure mode produced by an
instantaneous HLE upload.
Capture near the failure if the title swaps sample banks while running.

`hle_spc_upload` normally parses the source returned by
`spc_upload_source` as `[length16, destination16, payload...]` IPL blocks.
With an explicit `short` or `long` return convention, the generated stub also
supplies immutable entry address and compiled M/X facts in the V3 upload context.
Callbacks must check `struct_size` before reading `compiled_entry`; a zero entry
address means no provenance was supplied; legacy runtime calls continue reporting
the V2 context extent. Use these facts instead of
diagnostic function names. The explicit physical return replaces only the
legacy `spc_upload_stack_pop` callback for that invocation; source parsing,
customization, commit, locking and completion callbacks retain their order.
Cartridges that implement the standard port handshake but store a raw
bootstrap payload can instead publish `RTL_GAME_AUDIO_API_V3_SIZE` and provide
`spc_upload_prepare_raw`. That callback runs inside the same APU-locked upload
transaction and replaces only the block parser; existing customization,
commit, tracing, and SPC-control stages still run. Use
`sr_spc_upload_copy_rom` to copy the verified ROM span, set `entry_point` and
other known metadata, and reproduce the native routine's CPU-visible exit
state. This avoids fake zero-length parser records without embedding a game
asset or requiring the minimal recomp boot ROM to emulate Nintendo's IPL.

## Recovering the game frame schedule

The console timeline is cyclic, so adjacent phases can be grouped into a host
tick in more than one valid way. The runner therefore defines the effects of
its timing and scanout primitives but does not impose a body/NMI/scanout order.
`RtlGameFrameBegin` positions the beam at VBlank, publishes the RDNMI token, and
enables forced pacing. `RtlGameFrameComplete` disables forced pacing and reports
whether the live NMI gate transitioned. Neither function executes the game
body or NMI handler. `run_ppu_scanout` synchronously consumes the live PPU,
DMA, HDMA, and IRQ state present at its call site.

Scanout leaves the beam in VBlank. If the mainline runs in visible
display after the interrupt, call `RtlGameBeginActiveDisplay()` at that
resume point. It sets the modeled beam to line and dot zero, finishing the
auto-joypad busy interval without sampling input or requesting another NMI.
This matters for routines that latch `$2137` and compare `$213D` to a
scanline deadline before processing objects. Keep the beam in VBlank for
work that the original program schedules there.

The shared beam's visible-to-VBlank transition also reloads the PPU's internal
OAM address from `$2102/$2103` unless forced blank is active. This happens once
per transition, including the end of scanout; positioning the beam within the
same VBlank again does not restart an OAM transfer. Games may rely on this
hardware reload between sprite DMAs without rewriting OAMADD every frame.
Do not compensate in game glue by clearing OAM or forcing its address to zero.
The [SNES Development Manual, OAMADD](https://floating.muncher.se/bot/manual/book1_text.pdf#page=116)
documents the reload and its forced-blank exception.

Recover the adapter schedule instead of selecting one by convention:

1. Identify the ROM's VBlank wait, `WAI`/`$4210` polling, or WRAM frame gate.
   Use decoded `snesbuild xref` queries on the candidate gate to find every
   producer and consumer; do not rely on a raw byte search.
2. Trace an explicit steady-state frame range. Record HOST_TICK, GAME_SLICE,
   SCANOUT, NMI transition, actual NMI/IRQ handler entry and exit, and the
   raster line of each IRQ callback.
3. Determine which NMI produces the token or state consumed by each body
   slice, which body generation prepares HDMA/PPU state for scanout, and which
   body-written gates raster IRQs observe.
4. Implement that schedule in the game adapter. Emit unqualified interrupt
   events around actual handler calls; runner-qualified TRANSITION and CALLBACK
   events deliberately distinguish latch/callback observation from execution.
5. Validate cumulative body-gate releases versus NMIs, chained raster IRQs,
   canonical semantic-state and presentation digests over the same
   steady-state range. Include loading and forced-blank paths, which may use a
   different number of body resumptions without changing the adapter contract.

A wait-token coroutine may resume a body slice and then service the NMI
reported by COMPLETE. Another recovered loop may service that NMI before
running the body that prepares scanout. These examples demonstrate why the
choice is game-owned; they are not a complete enumeration and should not become
a runner schedule enum. Do not add shared warnings based on zero blocks between
NMI and scanout or on execution while `forceNmi` is set: both confuse one
adapter pattern with a hardware invariant.

Intentional headless runs may omit `draw_ppu_frame` and never call
`RtlGameDrawPpuFrame`. Once a host requests video, however, a missing callback
is reported immediately. If the callback exists but no scanout or main surface
has been observed after 120 emulated frames, those omissions are reported once.
The diagnostic state belongs to the runner instance; it is neither public ABI
nor savestate data.

Input packing deserves spelling out, because the obvious guess is wrong. The
`kJoypadL_*` / `kJoypadH_*` constants in `game/runtime.h` describe the
**hardware** `$4218`/`$4219` bytes you read back. They are not the format
`RtlRunFrame` accepts. The runner stores its argument verbatim and reverses all
16 bits on each register read, so argument bit *N* becomes joypad bit *15-N*:

```text
bit  0  B      bit  4  Up      bit  8  A
bit  1  Y      bit  5  Down    bit  9  X
bit  2  Select bit  6  Left    bit 10  L
bit  3  Start  bit  7  Right   bit 11  R
```

`RtlRunFrame`'s `bool` return is vestigial: it is unconditionally `false` and
carries no success information. Ignore it.

## Servicing tail calls

A jump to another function transfers the existing guest return frame. This
includes `JMP`, `JML`, resolved jump tables and transfers across a configured
`end:` boundary. A paired caller drives the chain. An unpaired entry can
return `RECOMP_RETURN_TAILCALL` to the host with the next PC pending.

Generated `void` aliases service that pending transfer on an unpaired
entry, including an interrupt vector. Hosts calling a variant such as
`ResetHandler_M1X1` directly must handle its return value. Ignoring it can
leave the frontend dispatching interrupts before the main loop has started.
Use `cpu_dispatch_pc_from` with the vector, or drive a direct call as shown
below.

```c
RecompReturn result = ResetHandler_M1X1(&g_cpu);
while (result == RECOMP_RETURN_TAILCALL) {
    const uint32 target = g_tailcall_pc24;
    result = cpu_dispatch_pc_from(&g_cpu, target, g_tailcall_miss_s,
                                  g_tailcall_src24);
}
/* The main loop never returns. Reaching here is an invariant violation --
 * report it rather than parking silently. */
```

This only applies to entries the host calls directly. Generated call sites carry
a return context and resolve tail calls themselves.

## M/X variants and `force_variant_at`

Every function is emitted in up to four variants for the accumulator/index
widths at entry, and call sites dispatch on the live `m`/`x` flags. When width
propagation is wrong, the failure is not a clean crash: the same bytes decode
into a *different but coherent-looking* instruction stream, which can run real
instructions with the wrong operand sizes and fall through into an adjacent
routine entirely.

The signature to watch for is a routine that appears to hang or corrupt memory
inside code it should never have reached. Disassemble the entry at both widths:
usually exactly one decodes as sane code, and the other contains a read-modify-
write to an implausible address. Pin the verified call site with
`force_variant_at BBPPPP M X`.

Pinning fixes dispatch, not semantics. A routine that depends on hardware timing
beyond the runner's documented deterministic model may still need an
`hle_func`; a modeled generic register should not be replaced merely because an
older constant implementation made its polling loop hang.

## Frame presentation policy

Use `SrPpuFramePolicy` once per rendered frame instead of calling private PPU
setters. A normal application is a BEGIN transaction: it validates and replaces
margin geometry, layer fill/motion, row bands, vertical clipping, capture
padding, and HUD split state while clearing the previous frame's retained
virtual providers and layer extents. Publish any provider/extent resources only
after BEGIN.

`CENTERED` reserves the horizontal allocation while retaining a centred native
256-pixel raster; `AVAILABLE` makes requested side pixels rasterizable. Vertical
top/bottom fields are already exact live rows and have no reservation mode.
Policy application fails when bound main/authentic surface capacity cannot hold
the full reserved width or `224 + top + bottom` rendered rows.

If exact margins or fallback masks depend on whether those resources were
accepted, apply the same policy again with `SR_PPU_FRAME_POLICY_FINALIZE`.
FINALIZE requires the active margin budget to match and preserves providers and
extents. Both phases are synchronous, allocation-free, and retain no caller
pointer. The linked game uses `RtlGameApplyPpuFramePolicy`; external enhancement
layers use the capability-gated `SnesRunnerApi.apply_ppu_frame_policy` request
with the current lifetime generation.

Frame policy controls one hardware scanout; it does not select host refresh or
interpolation behavior. A high-refresh frontend runs the recovered game
schedule and `run_ppu_scanout` once per emulated tick, then re-presents an
immutable, integration-owned result without advancing the game, IRQs, HDMA, or
audio again. Image-plane and semantic-rerasterization strategies, including
their ownership and fallback rules, are mapped to the public ABI in
[`GAME_ENHANCEMENT_INTEGRATION.md`](../runtime/docs/GAME_ENHANCEMENT_INTEGRATION.md#custom-composition-and-high-refresh-presentation).

The generated ABI is `RecompReturn Function_MxXx(CpuState *cpu)`. Do not invent
per-function return structs or pass CPU registers as C parameters; mutate the
shared `CpuState` exactly as generated code does.

Direct JSR/JSL sites with a known source PC use the runner's `sr_call_enter*`
and `sr_call_leave*` helpers for hardware-frame and continuation ownership.
Callee selection remains a live-M/X switch with direct compiled calls (or an
explicitly forced/proven call); the generated caller retains its activation
pop. The scope stays on that caller's C stack. Parked waits, owned unwinds and
callee-cleaned stacks must not be treated as ordinary returns. Indirect and
synthetic calls retain their inline envelopes.

RTS/RTL use `sr_return_native`. Unlike call-boundary helpers, this helper owns
exactly one generated activation pop: ownership/ancestor checks inspect the
still-active frame, whereas fallback dispatch runs after it is popped. Internal
RTS-dispatch gotos still bypass this return path. RTI retains its separate
interrupt-frame lowering. Exit-M/X and exit-stack checks, return-word witnesses,
and tracing are preserved; the caller explicitly requests semantic edge tracing
so a normal runtime archive can serve a semantic-trace generated build.

Cold RTS guard miss/width messages use `sr_rts_dispatch_miss` and
`sr_rts_dispatch_width`. The `SNESRECOMP_RTSDISP_MISS` environment check
stays in the caller, so disabled logging incurs no helper call. Message text,
target selection and return behavior are unchanged.

Rebuild or obtain the matching runner archive when updating generated code;
older archives do not provide these helpers. Diagnostic builds must use
consistent `SNESRECOMP_TRACE` and `SNESRECOMP_TRACE_RECORDER` settings for the
runner and generated code because the outlined probes now compile in the
runner. Release builds retain the runtime-selectable M/X mismatch check.

Current generated output includes `snesrecomp/game/cpu.h`,
`snesrecomp/game/trace.h`, and `snesrecomp/game/generated_support.h`, and
nothing project-owned: every generated unit declares the generated functions it
uses with their definitions' exact signatures (void aliases, `RecompReturn`
variants, shared-region helpers). `recomp/funcs.h` remains the declaration
surface for authored code; changing it does not invalidate generated objects.
`snesrecomp/game/bootstrap.h` is the frontend lifecycle and game-registration
surface. Legacy short-header forwarders are not shipped: generated and
authored project code must use the namespaced public headers and must not
include runner implementation or `snes/*` headers. The full public operation
matrix is documented in
[`API_REFERENCE.md`](../runtime/docs/API_REFERENCE.md).

## Hermetic builds (`snesbuild build --hermetic`)

The hermetic path compiles game translation units with a pinned Zig toolchain
and links the executable itself — no CMake and no system compiler. It first
looks for `runtime/lib/<zig-target>/libsnesrecomp_runtime.a` (or the Windows
`.lib`) and uses the matching public headers under `runtime/include`. When no
archive is present in a source checkout, it builds the same library from
`runner.cmake`. It then reads these project inputs:

- `src/gen/*.c` — globbed as always.
- `snesbuild.ini` at the project root — the game half:

```ini
[project]
name = MyGame
std = c11
sdl3 = true
define = MY_FLAG=0
include = src
include = recomp
source = src/main.c
source = src/config.c
source = src/game_cpu_infra.c
source = src/game_rtl.c
```

Use the same executable name as the CMake target. Put comments on
separate lines. Repeat `source`, `include`, `define` and `link` to add
entries. The manifest parser treats inline comments as part of the value.

The toolchain lookup checks `$SNESBUILD_ZIG`, the project's
`build/toolchain/` cache (populated by `snesbuild toolchain fetch`, which
verifies the release archive against a checksum embedded in the binary),
then `PATH`. Objects and the executable land in `build/hermetic/`. Rebuilds are
incremental: an object is reused while its compile flags and every file its
compiler's depfile named are unchanged.

Compiles start with the largest translation unit, so the longest units overlap
the rest of the build; objects are still archived and linked in source order.
`--jobs` caps how many compiles run at once. `--memory-budget` (default
`auto`: half of physical memory, or of a smaller container limit) also holds a
compile back until its estimated peak memory fits beside the estimates of the
compiles already running; `off` disables it, and a size such as `6GiB` sets
it. The estimate grows linearly with source size and was calibrated against
the pinned Zig at `-O2 -g`. It bounds the scheduler's accounting, not the
compilers' actual memory. A unit whose estimate alone exceeds the budget
compiles by itself. The build log reports the budget, every unit that must
compile alone, the peak concurrency and estimate, and the archive-and-link
time.

## Bus specialisation

Generated code reaches memory through `cpu_read8`, `cpu_read16`, `cpu_write8`
and `cpu_write16`, which take a bank and an address and work out at run time
whether that is RAM, a register, save RAM, a coprocessor port or ROM. Much of
that is known when the C is compiled: a direct-page or stack access is always
bank zero, and most accesses land in the 8 KiB of low RAM.

`SNESRECOMP_FAST_BUS` (see `runtime_config.h`) lets the C compiler use it,
with no change to the generator's output:

- `1` routes an access whose bank is a compile-time zero to a bank-zero entry
  point. That function takes one argument fewer and tries low RAM first, so the
  call site is smaller as well as faster, and a 16-bit direct-page read is one
  call where it was two.
- `2` also reads low RAM at the call site, with no call. It grows each site, so
  apply it per file: the shared compact operations and the runtime are a few
  thousand sites that serve the whole game. With
  `SNESRECOMP_FAST_BUS_HIROM_SIZE` set to a verified power-of-two HiROM size,
  the upper half of each ROM bank maps by mask. Define the same image size
  for the runtime and any specialized callers, including overlays. A paged
  build uses the platform ROM hooks when there is no resident image. No
  cached pointer survives a read. WRAM banks, bank-crossing words and
  shadow validation keep their general handling.

`SNESRECOMP_FAST_BUS_DSP1_WORDS` independently allows one cart decode for a
word contained in a DSP-1 data or status range. The chip still sees the two
bytes in order. This defaults on with the known HiROM size for existing
ports. Other mappings can opt in when the cart implements the same window.
Set it to zero to compare the original byte path.

Low-RAM stores are inline only in a compact shipping build, whose runtime
refuses the memory-write subscriptions an inline store would not serve.
Define the switch for the runtime and the generated code alike; levels may
differ between files, but the runtime needs at least `1` to provide the entry
points. `snesrecomp_runtime_cpu_state_fast_bus` runs the CPU bus contract
through the specialised paths.

On one 512 KiB HiROM game on a Nintendo DS (ARM9, Thumb `-Os` with the hot
runtime files as ARM `-O2`), level 1 everywhere plus level 2 in the shared
operations and the runtime ran 4.5% more frames in the same time and made the
code 32 KiB smaller. The shipping profile on top brought that to 5.3% and
373 KiB.

## Call, return and transfer paths

A guest subroutine call keeps three records besides the return address it
pushes: a return scope, an activation depth and, for a jump from one generated
function into another, a one-shot transfer context. They are what lets a
return that does not match its call (a discarded frame, a pushed target, a
jump table reached through `RTS`) find the right host frame. Nearly every
call a game makes needs none of that, and the runtime has a short path for
each ordinary case. None is a build option: a build gets them from the
runtime it links.

- **Direct calls.** Compact code calls `sr_call_site` with the callee's route
  and the site's guest PC. It is `sr_call_enter`, the callee and
  `sr_call_leave` in one function: the call that returns to its own site
  crosses one runtime boundary, not three. `sr_compact_call` in generated code
  is this function, and the route and site layouts are the runtime's
  (`SrCallRoute`, `SrCallSite`).
- **Returns.** Generated code spells every return `sr_return_native` with eight
  arguments. Where the last three are the constants of a plain `RTS` or `RTL`
  the header routes the site to `sr_return_plain`, which takes four. A return
  that finds S where its function was entered, under a paired host caller with
  no scope below the frame, steps over the frame and pops the activation;
  anything else goes on to `sr_return_native`. A trace build reports every
  return's target and so always takes the general function.
- **Transfers.** The jump from one generated function into another runs a copy
  of the paired-tail driver with its six constant arguments folded, and the
  context operations it and the dispatcher use are inline in the runtime's own
  files.
- **Dispatch.** A registry lookup that finds a body, with no dispatch
  subscriber, goes straight to running it. The dispatch cache
  (`SNESRECOMP_DISPATCH_CACHE`, 256 entries by default) holds two
  entries to a set: two jump tables whose handlers alternate no longer evict
  each other on every dispatch.

### Constant-stack jump cycles

A jump leaves no new return address on the guest stack. When a script
handler jumps back to its dispatcher, retaining a C call frame for each
step can eventually exhaust the host stack or trip the dispatch recursion
guard. An actual `JSR` or `JSL` still needs its own return frame.

For `JML` and resolved jump tables, `sr_tail_transfer_to` retires the current
activation and passes the selected body to the existing dispatch machinery.
This also works when a different M/X variant was proven equivalent and the
live variant has no registry entry. The emitter installs the destination
program bank before the handoff. A short table can retain a live bank
mirror. A long table supplies its own bank, even when the bytes of each
address are stored in separate arrays.

The shared table helper `sr_compact_dispatch_tail` and promoted code use
this path without any discovery flag. A promoted cycle finishes any
pending transfer and releases its driver even if it returns to the entry
where it began. Each transfer uses four arguments so a 32-bit ARM caller
can pass them in registers. The runtime takes the source PC from the
last recorded guest block.

**Regenerate the C sources and rebuild the runtime together.** The generated
table helpers have changed signatures and `sr_promoted_far` now takes a
24-bit address where older code passed just the bank.

`TestJumpCyclesUseConstantHostStackNative` runs four loop shapes for 4,000
steps each with tail outlining both enabled and disabled. Subscribe to
runtime errors when validating a port. If the recursion guard fires, it
reports `SR_RUNNER_ERROR_DISPATCH_RECURSION_LIMIT` and returns to the caller.
Without an error subscriber the program can continue from an invalid
state. Inspect genuine recursion and any hand-written replacement that
calls a generated routine where the original jumped.

A compact shipping build with `SNESRECOMP_MINIMAL_ACTIVATION_STACK` keeps only
the activation depth: its generated entries are unnamed, so there is no name
to record on entry or to restore at each exit, and plain returns pass no
function name.

`-DSNESRECOMP_CALL_STATS` counts each kind of call, return and transfer in
`g_sr_call_stats` (indices are `SrCallStat` in `game/cpu.h`), to show which of
these paths a game takes before changing any of them.
`OPTIMIZATION_HANDOVER.md` lists the changes that were considered and not
made, here and in every other part of the frame, with what each should save
and where to start.

Measured on two DS ports against the runtime before these paths, each over
the same emulated time. One game, a 512 KiB HiROM title whose race frame makes
about 256 calls, 313 returns and 162 transfers: 4.8% more frames and 160 KiB
less code. A 4 MiB title built from generated code that predates
`sr_call_site`, so with the other paths alone: 1% to 2% more frames and
183 KiB less code. Its WRAM was byte-identical at the same game frame, with
that code and regenerated.

## Scanline and HDMA cost

Scanout walks the frame a line at a time: capture or render the line, run each
active HDMA channel, and fire the V-IRQ callback on its line. A game that
rewrites the Mode 7 matrix on every line makes over 1,500 HDMA register writes
a frame, so the per-byte path matters.

- **Line registers.** The Mode 7 matrix (`$211B`-`$2120`) and the window
  positions (`$2126`-`$2129`) are plain stores. HDMA writes them through
  `ppu_writeLineRegister` (`snes/ppu.h`), inline, and calls `ppu_write` for
  everything else.
- **Transfers read memory directly.** When all the bytes of a transfer lie in
  WRAM or in a ROM image held whole, they are read through one pointer and the
  stream is advanced once. A paged transfer can copy up to four bytes into
  a local buffer. Short sources and observed paged transfers interleave
  reads and writes one byte at a time.
- **Paired writes.** `SNESRECOMP_HDMA_WORD_WRITES` defaults to 1 for both
  storage modes. Eligible Mode 7 matrix, BG2 horizontal scroll and CGRAM
  transfers use the same latch rules regardless of storage. Subscribed
  observers still receive byte-level register events and palette writes.
  Set it to 0 for differential checks. The runtime tests named
  `hdma_storage` and `cpu_paged_bus` exercise both storage modes with
  synthetic data and a single evicting page.
- **Headless scanout.** With a platform line sink, no request-level line
  callback and no CPU-rendered view or guard bands, the visible-line loop
  updates the beam at the IRQ and the last line. It also updates the beam
  while active HDMA can notify register-access or memory-write observers.
- **Unchanged rows.** To opt in, define `SNESRECOMP_PLATFORM_HOOKS` and set
  `SNESRECOMP_HDMA_STABLE_SPANS=1`, `SNESRECOMP_HDMA_REPEAT_FAST=1` and
  `SNESRECOMP_HDMA_WORD_WRITES=1` for the scanout runtime. Leave
  `SNESRECOMP_HDMA_STATS` and `SNESRECOMP_PPUW_STATS` undefined. This
  path works independently of matrix planning.

Install both `g_sr_ppu_scanout_line` and `g_sr_ppu_scanout_span` from
[`platform_hooks.h`](../runtime/include/snesrecomp/platform_hooks.h).
For a stable span the runtime passes 2–127 rows and four null matrix
streams. Consume the entire span synchronously using the given first
line and read-only PPU state. Return false without side effects to
decline. Never retain the pointers or advance the HDMA channels yourself.

A span can include idle lines, descriptor waits and direct WRAM tables
with one `$01` or `$81` descriptor per row. Supported writes are window
pairs in mode 1 and BG2 horizontal scroll pairs in modes 2 and 6. Every
active channel must leave the registers and latches unchanged. A span
ends before the next IRQ or the last line. Register-access and memory-write
observers disable this shortcut. After acceptance the runtime advances
the table cursors, repeat counts, write counters and any enabled HDMA
clocks. Individual lines remain available whenever the proof fails.

For platform renderers that draw from PPU state (`platform_hooks.h`), two
counters say whether a line can differ from the one before:
`g_sr_ppu_reg_gen` counts writes to the line-state registers, and
`g_sr_ppu_window_gen` writes to the window and mosaic registers. The Mode 7
matrix is in neither: a renderer that uses it reads it on every line. Both
unchanged means the line repeats the last one in everything but the matrix.
Code that changes those PPU fields without `ppu_write` must bump the counter
itself.

The dispatch cache (`SNESRECOMP_DISPATCH_CACHE`) is now on by default at 256
entries. The registry is a constant of the program, so an entry cannot go
stale.

## Super FX cartridges

The experimental `v2regen gsu` command produces C11 for the cartridge's
graphics processor. [Command options](BUILD_FLAGS.md#static-super-fx-translation)
cover ROM normalization, reporting and explicit roots. This is a separate
translation unit. Use `v2regen regen --superfx` for the type `$13` CPU program
and declare [code copied to WRAM](BUILD_FLAGS.md#cpu-code-copied-to-wram)
with `--relocate`. Compile both outputs against the same board-enabled runtime.
The host must still coordinate both processors.

The compiler recognizes LoROM types `$13`, `$14`, `$15` and `$1A` for
analysis. The runtime identifies the type `$13` board automatically.
Other boards can have distinct RAM and battery requirements.

Automatic discovery looks for 8-bit A and 16-bit index loads feeding either
a launch sequence or a call to an inferred launch wrapper, including a wrapper
copied to WRAM. Treat this as a list of **candidates**. The GSU pass follows
relative branches, delay slots, immediate writes to R15 and LINK
continuations. It also follows linear paths conservatively. A count can
include unexecuted instructions. The indirect-site inventory highlights
LOOP, register jumps, TO R15 and indirect loads to R15 identified in
compiled regions. Other prefix-dependent transfers and computed
destinations can still require explicit entries.

Generated C dispatches by guest PC into functions covering 1 KiB of ROM
each. It selects the operations at translation time. No opcode interpreter or
firmware loader is linked. Branches preserve their prefetched instruction.
The rare multi-byte delay slot obtains its *operands* from the redirected
fetch address. FMULT followed by ROL, optionally with an intervening TO,
can use the same signed product and Q15 extraction as DSP-1. The scalar
entries remain valid for unexpected prefixes, alternate destinations and
small scheduling slices. The two chips retain separate control state.

### Wiring a board

1. Include the [runtime option](BUILD_FLAGS.md#static-super-fx-translation)
   and compile the generated file with the runtime headers. Match its
   `image_sha256` against the normalized input before running. The portable
   attachment verifies size and mapping only. Code patches require regeneration.
2. Allocate an `SrGsu` and zeroed, board-sized shared RAM (32, 64 or 128 KiB).
   Rebuild the adapter and runtime with matching headers whenever the
   `SrGsu` layout changes. The device borrows those objects. After loading
   the cart, call
   `sr_gsu_init(&state, &g_sr_gsu_program, ram, sizeof ram, cart_read_rom_at, cart)`
   and `sr_gsu_attach(cart, &state)`. Check both results. A custom physical ROM
   reader can use the same resident image, shadow or pager as CPU reads.
   Return the immutable byte at the supplied offset. A reader can update
   its own cache, but must be independent of live GSU state. Generated
   blocks can defer writes to PC, selectors and flags until an exit.
   Use a region hook to inspect the device at an instruction boundary.
   In a paged build without shadow checking, an attached LoROM board
   with no resident image can use `sr_gsu_bind_paged(&state, cart, &map)`.
   Supply a separate `SrGsuPagedRom map` that outlives the device and check
   the return value. Bind once after attachment with the original
   `cart_read_rom_at` reader. The map holds immutable bank offsets and
   masks. It survives reset and retains no pointers to evictable pages.
   Reads still go through the platform's physical pager. Other readers
   and shadow builds can continue to use ordinary attachment.

   Keep callbacks non-reentrant. Wire `irq` and `irq_context` to the host's
   interrupt line if required.

   To detect CPU writes into a shared buffer, set `ram_watch` to its
   nonzero byte offset in board RAM. An accepted CPU store at or above
   that offset sets `ram_stored`, even if the value stays the same. Clear
   the flag after handling it. Reset preserves both fields. Account for
   GSU writes and direct buffer edits separately before using
   [DMA row hints](../runtime/include/snesrecomp/platform_hooks.h).
3. The CPU programs registers and writes the high byte of R15 at `$301F`
   to launch. At scheduler boundaries, call `sr_gsu_step(&state, budget)`.
   The return value counts GSU instructions. Yield to the host on zero
   progress. Inspect `fault`, `fault_pc`, GO and the ROM/RAM grants. A CPU
   status poll alone does not advance this processor. Reading `$3031`
   acknowledges a pending STOP interrupt.
4. A missing PC faults explicitly. Review the transfer and supply the complete
   root list with repeated `--entry` if needed. The report and generated
   C are local build outputs.

For launches fully replaced by the host, repeat `--exclude-entry BB:AAAA`
to remove just those roots after discovery or explicit `--entry` selection.
The report retains the discovery evidence in `launches`, lists removals
in `excluded_entries` and shows the final roots in `entries`. Unknown
roots and empty final sets are errors. Other roots can still reach an
excluded address. Keep every entry that needs a compiled fallback, such
as an optional region hook that may decline.

GSU code must be immutable ROM. The model covers word and byte operations,
banked RAM, buffered ROM data, two-slot pixel writes, RPIX synchronization
and bus ownership. The bus rejects unsafe direct spans across mirrors or
ownership boundaries. There is no executable RAM, writable code cache,
master-cycle timing, automatic CPU scheduler, or Super FX save-state support.
CACHE tracks its base without modelling fills and stalls. CPU writes to the
cache window raise a sticky fault. Reset clears faults and preserves board RAM.

Reference material includes [GSU instruction behavior](https://github.com/ares-emulator/ares/blob/master/ares/component/processor/gsu/instructions.cpp),
[the register interface](https://github.com/ares-emulator/ares/blob/master/ares/sfc/coprocessor/superfx/io.cpp)
and [the fetch pipeline](https://github.com/ares-emulator/ares/blob/master/ares/sfc/coprocessor/superfx/memory.cpp).
For regression tests run `go test ./internal/gsu/... ./cmd/v2regen` and run
the runtime CTest suite with `-DSNESRECOMP_SUPERFX=ON`.

### Compiled GSU regions

`v2regen gsu` builds straight-line regions of up to 32 guest instructions.
It resolves TO, FROM, WITH and ALT prefixes into operands, combines repeated
increments or decrements when safe, and tracks the sign/zero pair, carry
and overflow independently. A backward pass after sequence folding keeps
all flags live at region exits and checks branch conditions before the
delay slot. An intermediate sum can use plain wrapping arithmetic or
compute only the needed flag groups. A compare with no surviving result
can disappear. Shifts, rotates and products also avoid unused flag work.

Native `MERGE` snapshots the high bytes of R7 and R8 before writing the
destination, even when it aliases an input. Its flags test masks in
both bytes. In particular Z is set when either high nibble is nonzero.
Only live flag groups need updating. An R14 destination latches ROM
before flags change. An R15 target is captured before its delay slot.

R14 updates still latch ROM in order. A bank change ends the
region. After ROMB the compiler can link directly to the successor if
the live ROM bank is valid. With an invalid bank the first instruction
that actually reads ROM still owns the fault. The compiler
also recognizes fixed-point multiply sequences inside longer regions.

With `--experimental-page-clusters`, the generator pairs selected 1 KiB
dispatch slots in the same bank. It considers transfers in both directions
and direct calls with a local LINK continuation. The two indexed entries
point to one C function that distinguishes the full PC. Direct transfers
and flag analysis may now cross the old split. Hook and credit checks,
the live return address and scalar resumption still apply. The pass uses
the decoded graph alone. `program.dispatch_pairs` records physical slot
numbers. Each pair saves one C function while leaving the physical slot
count unchanged. A larger function can raise the cost of an instruction
cache miss, so check the final executable on your target.

Within a region, two or more compatible memory operations share a bank
base and, when required, a low-address mask. Loads and stores keep guest
order, including overlapping copies and odd word lanes. The last address
is materialized for SBK and region exits. Bank changes, R14 writes and
pixel operations split groups. A fixed offset below 32 KiB needs no mask
on any supported board. In the JSON report, `program.ram_groups` and
`program.ram_grouped_accesses` count static groups and their memory
instructions. A single-instruction entry never depends on a previous group.
Word-aligning the borrowed RAM also permits aligned DMA transfers on
platforms that support them. The default build accepts unaligned buffers.

With `SNESRECOMP_GSU_ALIGNED_RAM=1` on the generated program, the
program descriptor requests a two-byte-aligned work buffer. The runtime
checks the descriptor at board initialization, including when compiled
separately. For even constant word addresses the generator can then
use a fixed-size aligned copy on little-endian GCC and Clang. Odd
addresses keep the reversed byte lanes. Other hosts retain byte accesses.

A transfer can include its single-byte delay slot. Generated C captures
the destination before running the slot, including for GETB or a RAM load
into R15. An edge can jump directly to a compatible block in the same
dispatch group. A predicted LOOP edge must match the current R13. The
remaining budget must cover the next block in full. Entry guards check
sequential fetch state, selectors, bank validity and RAM access. Every
decoded label retains a single-instruction path for short slices, pending
transfers and unusual entries. A marked hook splits regions.

For a plain GETB into R15 with clean selectors after its delay slot,
the generated code checks for a contiguous table of decoded IWT R15
jumps followed by NOP. The longest eligible run in the bank supplies
the destinations. A dynamic byte must land on the first instruction of
an unhooked pair and have two more instructions of credit. The original
delay slot finishes first. The compiler retains both ordinary labels for
short grants, hooks, other entry points and out-of-range values.

The compiler considers each 256-byte alignment of the 1 KiB C functions.
It prefers fewer cross-group backward edges without increasing the total
number of cut edges in the candidate graph. A tie keeps the default.
The pass rejects a rotation that would disable an existing indexed
dispatcher. `program.dispatch_groups` counts populated dispatch slots.
`program.dispatch_slots` gives the table length, zero for a switch. To
count generated page functions, subtract the number of `dispatch_pairs`
from `dispatch_groups`. When `region_groups` is present, use its length
instead. Outlined loop functions are counted separately.
`program.byte_jump_tables` lists the selected table starts.
`byte_jump_entries` counts the stored destinations and
`byte_jump_checks` counts the emitted guards across regions and short
slices. These are static counts. A nonzero `program.dispatch_bias` shifts
only the page key.
For an unpaired 1 KiB group `g`, a switch case at offset `k` represents
guest PC `1024*g + k - dispatch_bias`. Shared functions distinguish full
PCs. ROM addresses and entry points are unchanged.

For four or more generated 1 KiB dispatch groups, the compiler can index
an immutable array of compiled C functions. The array spans at most 1024
slots and at most 16 slots per populated group on average. Out-of-range
fetches and empty entries report the original missing-code fault. Tiny
or widely separated sets use a switch. Both forms go directly to decoded
instructions and preserve the same instruction budget and delay slots.

After a region or an individual operation, the generated page can continue
locally while the next PC stays in that group. It checks progress, remaining
credit, GO, faults and bank validity before re-entering the switch. A blocked
memory access yields immediately, including after successful instructions
in the same call. All original entry guards and hook offers still apply.
Repeated scalar cases share statically selected operations across register
numbers when their instruction length, operation, selector reset and
bus guards agree. Each site supplies its own register and literal.
Indirect jumps keep
their own prefetched slot handling. No saved host PC or runtime instruction
fetch is needed to resume at the next grant.

A local branch can consume a result before its delay slot replaces
the sign and zero flags. Across direct edges the compiler skips flag
publication only when every possible path overwrites the required flags
before observation and the remaining issue budget covers that path.
The proof follows at most four successor regions. It keeps the normal
publication path for shorter grants. Observing ROM readers still see
the arithmetic flags in guest order at both reads of a paired transfer.
For INC and DEC on R14, the ROM latch precedes the flag update.

A branch slot can carry an operand selection to its destination.
When the selected and ordinary paths consume their prefixes and converge,
the compiler specializes just the leading instructions and shares the
suffix. These edges require a sufficient instruction grant for both blocks.
The JSON report counts them as `prefix_edges`. Eligible single-instruction
blocks and non-self LOOP/PLOT tails can also link. A true self-loop
uses the complete span operation. A proven same-page predecessor can
enter that operation directly. After a complete span, a valid ROM bank
and enough remaining credit allow entry into the next native region.
Partial spans, odd final instructions and marked hooks retain normal
dispatch and the two pending pixel slots.

A relative branch chooses its direction before executing its delay
slot. Direct edges reuse the decision, even when the slot changes
flags. The compiler still forms the selected PC for an R15 read or
a dispatch exit. Register-indirect transfers and LOOP retain the
target read before the slot.

For grants too short for a long block, the compiler also emits `slice_regions`
of at most eight instructions. Each instruction can appear in at most
one such secondary region. Each piece has independent flag and memory
analysis. Every possible device handoff retains committed state. These
pieces overlap the main regions, so their counts are separate from the
main static instruction and RAM group totals.

The compiler also tracks flag use at linked region exits. When the
target overwrites the flags before reading them, a successful direct
link can skip the last sign/zero or arithmetic flag write. Conditional
branches test the saved result before the delay slot. A short grant,
an indirect target or an edge to a consumer still publishes the flags.
The report counts eligible links in `deferred_flag_edges`. This is a
static count across main and secondary paths. Inside a guarded region
the read following an R14 write uses the validated ROM bank. Each read
still goes through the current cartridge mapping or custom reader.

The JSON report counts 256-byte ROM pages separately from the generated
dispatch grouping. Under `program`, `regions` counts blocks and
`region_instructions` counts their original guest instructions before
folding. `delayed_exits` counts transfers with a slot and `direct_edges`
counts statically linked successors. Some entry points intentionally
overlap. A known target inside a branch delay slot can start a short
independent region on a sequential fetch. A store at the start of a
possible word fill can execute as an ordinary loop tail when the live
loop target points elsewhere. The original delay path, bulk helper,
partial-fill restart and single-instruction entries remain available.
`alternate_regions` and `alternate_instructions` report this subset of
the totals. Do not add them to the number of distinct decoded addresses.
These are static coverage estimates.
Only a run can establish how often the guards succeed.

`program.routines` ranks candidates for a hand-written replacement
without a run. A routine starts at a launch entry, at the literal
target of a LINK call (`kind` `call`) or at a target of a recognized
byte jump table (`table`). Its body follows branches, delay slots and
call continuations and ends at `STOP` and computed transfers, returns
included. Each entry reports `instructions`, how many are `native`,
`loop_instructions` on a cycle of the body and `loops` (back edges),
`path_min` and `path_max` (guest instructions per entry along the
shortest and longest path that runs each loop once, callees included),
`calls`, `dispatch_entries` (regions without a direct native
predecessor), `helpers` (calls in the body's generated native code, plus
`sr_gsu_offer_region` for hooks) and two estimates of ARM9 cycles per
guest instruction: `static_cycles_per_instruction` for the body and
`inclusive_cycles_per_instruction` with every routine it calls. The
estimate charges 5 cycles per native instruction, 45 per scalar one, 30
per dispatch entry spread over its region, 100 per hook offer and a
fixed cost per helper call (1 for an even RAM word, 12 for a byte-lane
word, 14 for a ROM read, 40 for a pixel), and counts loop instructions
8 times. It does not model instruction refills, grant sizes, polls or
ROM paging. Use it to rank routines and to spot code that is already
cheap; a short `path_max` means fixed launch costs dominate.

`program.loop_tails` lists entries to native paths that converge on a
counted LOOP and its delay slot. A path can start at the loop head or
partway through the body. Both arms must stay in the same dispatch page.
An indirect exit, hook, ROM read or pixel operation breaks the proof.
The compiler walks the arms backwards to find which flags, registers
and RAM addresses the next iteration needs. It still performs the
physical RAM accesses in order. The live target in R13 must match,
R12 must allow another iteration, and the remaining instruction budget
must cover the longest arm and its guaranteed continuation. The ordinary
regions handle a short budget, a changed target or the last iteration.

`tail_regions` and `tail_instructions` count the regions and guest
instructions included in these paths. They overlap the regular regions.
Each candidate spans at most 12 regions and 96 guest instructions.
The compiler limits the extra copies to 256 guest instructions per
program, preferring complete loops. Use the profiling events below
to measure how often these paths execute.

With `gsu --experimental-rom-streams` the compiler recognizes counted
loops with a fixed number of INC R14
latches per trip. A LOOP needs a proven target and a matching live R13.
A backward BNE needs a single DEC that controls the branch. Other writes
to the counter, a changed ROM bank or an interior hook disqualify the loop.
For two or more complete trips in the current grant, up to 48 consecutive
bytes can be copied into private scratch. The first GETB still consumes
the incoming ROMDR. Each INC consumes the next scratch byte and the last
latch is published at exit. No pager pointer survives a read.

The built-in cartridge reader checks grants, physical bounds, mirrored
windows and overlapping storage before copying. Observing readers, shadow
verification, wraparound and short grants use the ordinary generated regions,
including existing word-pair paths. The report lists `program.rom_streams`
and counts the extra guest instructions in `program.stream_instructions`.
For a single translation the planner caps extra copies at 512 guest
instructions and favors more latches per instruction. Each candidate stays
within eight regions, 128 instructions and one dispatch page.

With `gsu --experimental-guarded-loops`, the compiler follows direct
forward edges from a loop head to a LOOP that can return there. It
selects a short path with a conditional branch, a RAM store and a RAM
load or sequential ROM input. The other arm of each conditional is a
side exit. This pass uses no game addresses or profile data. It limits
each path to 12 regions and 96 guest instructions, visits at most 64
nodes per search and copies at most 256 instructions per program.

A matching R13, an R12 other than one and enough credit for at least
two full trips enable the fast path. R12 zero wraps as on a single step.
The generated loop carries registers between iterations, reapplies the
math proofs and keeps the original memory order. A branch uses its
pre-slot condition. Its slot still runs on both paths. Each exit commits
the live registers, flags, ROM byte, RAM address and exact credit used.
The loop carries the last RAM address locally. It can defer the LOOP
sign and zero flags until exit when the slot and the next lap cannot
read them first. Once the state is visible, an existing direct link can
resume a successor with sufficient credit. Other exits use dispatch.
A store can change a later test, even through a mirror. The compiler
never treats a RAM predicate as invariant merely because its address is
constant. Hooks, bank changes, bulk helpers, indirect transfers and
other writes to R12, R13 or R14 prevent combining that path.

For sequential INC R14 inputs the generated loop may inspect up to
48 upcoming bytes with `sr_gsu_peek_rom_stream`. The first GETB
uses the incoming latch. Only executed increments consume bytes.
A pager must implement `SNESRECOMP_ROM_PEEK` without fetching or
reordering pages. A miss, custom reader, shadow check, wrap or alias
falls back to ordinary execution. RAM-only loops need no ROM peek.
All original entries and short-grant paths remain available.

`program.guarded_loops` lists selected heads. The separate
`program.guarded_instructions` count measures guest instructions
copied into those paths. Each `SR_GSU_WORK_GUARDED` counts a lap
entered, including a lap that leaves early. Only the reached regions
charge instruction credit. Compare the linked code size, executed
instructions and total time together.

`program.division_loops` lists the heads of restoring division loops
proved across three regions. A subtraction branches on borrow. One path
rotates the quotient through carry. The other restores the remainder and
doubles the quotient. Both end in LOOP with a remainder rotate in its slot.
The compiler requires distinct quotient and divisor registers in R1–R11,
the exact two exits and no hooks inside the loop. At run time R13 must
point to the head and the usual region guards must pass. Each complete
step costs seven or eight guest instructions. With fewer than eight left,
normal issue handles the tail, including partial steps. The fast path
preserves the last path's flags, address and the R12 zero-count wrap.

`program.fill_loops` lists the addresses of `STW (Rn), INC Rn, LOOP, INC Rn`
candidates with R1 through R11 as pointers. The shortcut requires a word
store from R0, the loop's own PC in R13, sequential fetch and RAM access.
After at least one complete iteration it can use the remaining one,
two or three instructions of a grant on the next iteration. A stop
after LOOP keeps the delayed increment prefetched and the original
branch decision pending. The helper preserves RAM wrapping, odd byte
lanes, the last transfer address and the final flags. A hook on any of
the four instructions disables batching. When the two bytes in R0 match,
a run of at least eight word stores uses `memset` within the selected
bank. The helper splits a wrapping fill at the RAM mirror or 16-bit
address boundary. Different byte lanes retain ordered word writes.

A new grant can rejoin at the first increment, LOOP or its delay slot.
Finishing the current iteration and one full following iteration needs
at least seven, six or five instructions respectively. The helper checks
RAM access, bank validity and the live R13 target. The first two entries
also require sequential fetch, clean selectors and a loop that will
branch. The delay slot requires a pending jump back to the store with
the expected R15. The previous store is never repeated. The next store
uses the current R0. A failed check leaves ordinary execution available.

### Composing fixed-point math

`v2regen gsu --experimental-math` is opt-in. The 65C816
[algorithm report](ANALYSIS_USAGE.md#algorithm-ir) and this
pass use the same fixed-width value graph in `internal/mathir`. The CPU
report alone leaves generated code unchanged. Every read in the graph
has its own identity. Matching values never authorizes reordering memory
accesses. An opaque result starts a new dependency chain.

One round recognizes products and scales. Later rounds revisit only
consumers of changed facts. They can turn a multiply-add into a longer
dot, or a scale followed by a logical shift into a byte extraction.
A final grouping pass compares ordered input vectors of maximal dots.
A row group indicates common inputs. It does not prove that the rows
are contiguous in memory, independent or safe to evaluate ahead of time.
The graph keeps the original producer of each value, including any
partial reduction used by a second expression.

For signed Q15, the caller truncates each 32-bit product separately
before adding modulo 65536. The shared C helper `sr_dot3_q15` implements
this order for both DSP-1 projection and qualifying Super FX reductions.
Shifting the accumulated products changes the result when discarded
fractions add up. A negative product and the extreme product
`-32768 * -32768` retain their original bit patterns.

Super FX can replan a linear sequence of up to 96 guest instructions when
an ordinary 32-instruction boundary splits a sum of products or related
rows. It plans from the original operations before selecting RAM groups,
local registers or exit flags. All normal entry checks and intermediate
scalar labels remain. A short grant uses the existing short slices or
single instructions. The planner keeps hooks, transfers, ROM latches
and pixel operations out of extended paths.

The emitter combines a three-term Q15 dot only after checking each
multiply, the subtotal, all uses, register liveness and final flags.
It captures factors at their original positions. An observable subtotal
or final carry keeps the ordinary operations. A wrapping double followed
by HIB can become a middle-byte extraction if the double has no other
live result. The high-byte instruction retains its own flag behavior.

Signed 8-bit multiplication produces a 16-bit word. A separate analysis
of the same values retains the original addition or subtraction tree,
including operands that are already available as partial results. It
also recognizes the high byte of a wrapping sum or double and a second
signed multiplication using that byte. It limits trees to eight levels
of sums and eight product uses. A shared subtotal remains separately
available even when the enclosing tree is too large.

The Super FX emitter tries outer consumers first. Within a span of at
most 25 native operations it folds only connected register arithmetic
whose intermediate register writes and flags can disappear. It stops
at memory, ROM latches, observers, transfers, uncertain selectors and
shared values. A shorter expression can still qualify. The final
operation uses its ordinary flag handling. In particular a subtraction
with live overflow preserves the original order and input widths.
A high byte taken after wrapping a doubled 16-bit value is bits 7..14
of the original. Its bit 7 becomes the sign for a signed byte multiply.

Read `program.math` in the GSU JSON report. `max_passes` includes the
row grouping round when it finds a group. Counts of `products`,
`multiply_adds`, `dots` and `row_groups` can overlap. A three-term dot
can contain a two-term dot. The lists `extended_regions`,
`combined_q15_dots`, `combined_scaled_extracts` and
`combined_signed_reductions` name selected sites. A signed expression
can contain a scaled extraction, so these counts can overlap.
For short slices, loop tails and ROM streams the compiler repeats the
register and flag proof using that path's exits. A partial grant can
require a carry that the full path overwrites. The optional
`alternate_paths` list reports these extra selections by `path` and
`start` separately from the primary counts. Use the zero-credit work
events below to distinguish executed sites from static opportunities.
All original work still retires as regions.

### Super FX graph experiments

Each switch below is independent and defaults to off. Use the JSON
report for static coverage and the work counters for executed coverage.
None of the passes use observed hot addresses.

- `--experimental-even-ram` tracks the low address bit through register
  moves and arithmetic in loops. For example, adding a register to
  itself always yields an even value. At a proven even address the GSU's
  two RAM byte lanes are consecutive and in guest order. A loop can use
  this path conditionally, with parity checks at entry and on any incoming
  edges that cannot prove the required facts. A failed check preserves
  the ordinary execution path and the remaining grant. The report lists
  guarded entry PCs in `even_word_guards`, static edge checks in
  `even_word_checks` and selected accesses in `even_word_accesses`.
  `SNESRECOMP_GSU_ALIGNED_RAM` is optional. Measure linked code size
  and guard cost on the target, especially for odd pointers.
- `--experimental-dead-pixel-reads` keeps the RPIX cache flush and
  instruction cost when its output register and sign/zero flags are
  overwritten before they can be observed. The proof runs separately
  for full regions and restart slices. It never assumes that a register
  is dead at STOP. The report lists eligible PCs in `dead_pixel_reads`.
- `--experimental-region-layout` tries a finer partition of an indexed
  program. The compiler groups up to eight 256-byte slots in the same
  bank into one page function, spanning at most two contiguous ranges.
  The table can span at most 4,096 slots and at most 64 times the number
  of populated slots. The compiler accepts the layout only if fewer
  candidate transfers cross function boundaries than in the previous
  layout, including any requested page clustering. It tries both raw
  edge counts and a ranking that favors sequential and relative transfers.
  Fewer unweighted cuts decide between them. A sequential R15 plus an
  immediate can identify another entry to a decoded delay slot. Every
  such arrival still requires an independent linear fetch check.
  On acceptance,
  `program.region_groups` lists the slot numbers (`PC >> 8`) per function
  and the dispatch bias becomes zero. Compare `layout_cuts_before` and
  `layout_cuts_after` with measured page lookups and instruction misses.
  Static edge counts include predicted transfers and carry no frequency
  information.

  The same option follows a LINK immediately before an IBT or IWT to R15
  to find possible continuations of `JMP R11`. It can link up to four
  targets per return in the same function, even if the previous layout
  wins. The generated code tests the actual target captured before the
  delay slot and checks credit for the successor. A miss retains the
  ordinary computed transfer. Hooks and bulk entries keep their own
  paths. `program.guarded_returns` counts emitted candidate edges.
- `--experimental-loop-components` finds cycles among primary regions.
  It moves the entire connected group into a separate C function when
  all incoming and outgoing direct links can stay together. This keeps
  register forwarding, prefix joins and delayed flag writes on direct
  edges. A new entry uses a dense selector after the page has checked
  instruction credit, hooks and bulk helpers. Short grants stay in the
  page. A group that needs a span bridge also stays in the page. See
  `loop_components` and `loop_component_regions`. The host compiler
  controls the final layout, so measure the linked result.
- `--experimental-paired-branches` tests the available credit once
  using the branch direction captured before the delay slot. Both
  destinations must be direct with compatible flag requirements.
  When a later overwrite requires more credit than the next region,
  the shorter path still publishes flags and tries the ordinary link.
  `paired_branches` counts eligible branch sites.
- `--experimental-mask-loops` recognizes a bit stream in R0 shifted
  left by doubling or right by LSR. A carry branch skips or performs
  PLOT followed by DEC R1. Both paths decrement a counter in R3–R11
  and branch back on nonzero, stepping R1 in the delay slot. A batch
  requires eight available instructions before each step and charges
  six for a skipped pixel or eight for a draw. The shared pixel writer
  still handles dithering, transparency, clipping and delayed writes.
  A completed batch can jump directly to the successor if the existing
  links keep the loop head, latch and exit together and enough credit
  remains for the exit region. Ordinary code handles partial steps and
  alternate entries. A hook anywhere inside the loop disqualifies it.
  See `mask_loops` and `SR_GSU_WORK_MASK`, which counts all instructions
  retired by a batch.

### Register forwarding and paired transfers

Inside a granted straight-line region, the generator keeps an intermediate
register value in a C local when a later instruction must overwrite it.
Uses in between read the local. The last definition writes the guest
register. The proof stops at a join, hook, transfer, observer or grant
boundary. Shorter entry slices get their own analysis.

With `--experimental-edge-locals`, connected regions can instead pass
R0 through R11 in C locals. The source must produce the value after its
last observer and the target must redefine it before its first observer.
The target can read the incoming value before that redefinition. A
successful edge has credit for the whole target. A different branch,
unverified target or partial grant publishes any outstanding values.
Entry through the dispatcher reloads the register file. Counted helpers,
specialized prefix joins and bank or ROM latch changes limit the proof.
The report counts distinct eligible final writes in `edge_local_writes`
and direct links carrying at least one value in `edge_local_links`.
The work profiler counts actual forwards under `SR_GSU_WORK_LOCAL` at
the source region's PC. No additional copy of either body is generated.

Generated pages that access work RAM keep the current bank pointer and
mirror mask locally. The board allocation is stable for the call.
A native or scalar RAMB or an accepted hook refreshes the pointer.
A fixed address below `$8000` needs no mirror mask on the supported
32, 64 and 128 KiB boards. Both byte lanes stay within that window,
even for an odd guest address. The unmasked transfer address remains
visible to `SBK` and observers.

Two word loads can share a helper if the index advances by two and no
intervening access can change the result. For paired copies the first
store precedes the second load, including when addresses alias through
a mirror. The helper preserves odd lanes, wrapping and the last transfer
address used by `SBK`. For a write to R14 followed by `GETB` and an R14
increment, the generator can combine the ROM reads and optionally fold a
matching `GETBH`. A high-byte merge alone also qualifies when the
source and destination are the same register below R14, and the
following increment prefetches the next byte. Both latch writes must
belong to the same granted path. The direct word path requires a contiguous mapping and
an ordinary resident or word-capable paged reader. Other configurations,
custom readers and half-bank crossings retain both byte reads.

The report counts static opportunities across emitted regions and entry
slices. Overlapping paths can count a site more than once.
`local_register_writes` counts forwarded definitions, `rom_pairs` counts
latch pairs, and `word_pairs` includes the `word_copies` subset.

### Profiling GSU work

For a separate diagnostic run, compile the generated C and the board
implementation with `-DSNESRECOMP_GSU_PROFILE=1`. Include
`snesrecomp/gsu.h` and implement this function in the host.

```c
void sr_gsu_account(const SrGsu *instance, uint32_t pc, SrGsuWork kind,
                    unsigned count);
```

Group by board instance and the most recent `SR_GSU_WORK_LAUNCH` PC.
A launch is reported on its first granted step. Track this even outside
the measurement window. `SR_GSU_WORK_DISPATCH` counts entries into a
dispatch switch, including local restarts and stalls. `SR_GSU_WORK_PAGE`
counts the subset that needs an outer page lookup. Direct linked edges
avoid both. These events retire zero instructions. The following
events also record visits without charging instructions.

| Event | Unit per visit |
| --- | --- |
| `SR_GSU_WORK_LOOP_TAIL` | One accelerated iteration from the selected loop entry |
| `SR_GSU_WORK_ROM_STREAM` | One complete iteration served by a ROM batch |
| `SR_GSU_WORK_MATH` | One execution of an extended math region |
| `SR_GSU_WORK_DOT` | One fused three-term Q15 dot |
| `SR_GSU_WORK_SCALE` | One combined double and high-byte extraction |
| `SR_GSU_WORK_GUARDED` | One lap entered in a counted memory loop with side exits |
| `SR_GSU_WORK_SIGNED` | One combined expression using signed byte arithmetic |
| `SR_GSU_WORK_LOCAL` | One intermediate register definition kept local or forwarded on a native edge |
| `SR_GSU_WORK_READ_PAIR` | Two RAM word loads |
| `SR_GSU_WORK_COPY_PAIR` | Two ordered RAM load and store pairs |
| `SR_GSU_WORK_ROM_PAIR` | A paired ROM path, including byte fallback |

Count visits separately from instructions. The other kinds partition
retired work into compiled regions, scalar instructions, accepted hooks,
fills (including restarts), plots, Q15 sequences, division loops and
mask loops. Sum their counts over each step and compare with the return from
`sr_gsu_step`. A direct edge may bypass dispatch and keep the PC in a local.
Always use the supplied site PC. Treat the instance pointer as an identifier
and avoid inspecting intermediate registers or reentering the board.

These counts show which paths execute. Measure elapsed time and native
helper costs with profiling disabled on the target. The default build
compiles out the sink and needs no callback or extra board storage.

### Horizontal pixel loops

The compiler records candidate `LOOP` addresses under `program.plot_loops`
when the next instruction is `PLOT`. At execution it checks R13 for a
self-loop, the sequential fetch address, RAM access and the remaining
instruction budget. Each accepted pair retires two instructions, including
the final untaken branch and its pixel. A zero initial R12 means 65,536
iterations. A slice can end between the two instructions. Hooks on either
instruction keep every visit observable and disable the shortcut there.

The runtime helper `sr_gsu_plot_span(g, count)` advances R1 by `count`
and preserves the two pending pixel slots. It assembles planar bytes for
whole eight-pixel groups and handles partial tiles, dithering and wrapping
in guest order. The writeback path transposes four planes together. A
span constructs the alternating plane bytes once and advances by the
tile stride between page boundaries. It writes a leading partial group
directly only when a subsequent complete group forces its retirement.
It retires older queued writes first, including when addresses alias.
It does not update R12, PC, flags or the instruction budget.
Keep those effects in generated code or in the calling region hook.

Use `sr_gsu_plot_rows(g, first_y, x, length, rows)` for consecutive rows
with one ink and one drawing mode. Each row sets R1 to `x[i]`, R2 to
`first_y+i`, and plots `length[i]` pixels. A zero length still sets
both registers. Both byte arrays must be stable and separate from the
board and its RAM. The caller must first prove that all rows can finish
in the current grant, with no intervening reads, observers or changes of
ink. Call the single-span helper instead at an observable boundary.

For an in-range 4bpp background, the runtime can write retired rows
directly into tile memory. Two later nonempty rows guarantee that both
pixel slots of the prefix have become visible. The runtime preserves
the most recent color in each lane, then draws the tail normally.
Other formats, transparent ink and unsupported coordinates take the
ordinary span path. Neither helper advances the scheduler.

### Optional GSU region hooks

A host can supply a specialized implementation for a verified drawing routine.
The compiler has no concept of a particular renderer or polygon format.
Select a **GSU instruction address** already present in the translation.
For example, to add an offer at `01:9230` while keeping automatic launch
discovery, run

```sh
v2regen gsu --rom game.sfc --hook 01:9230 --out build/program.c --report build/gsu.json
```

The report lists selected addresses in `program.hooks`. An unknown address
is a generation error. With no `--hook`, generated C contains no hook checks.
A hook inside a fused sequence keeps that sequence scalar. The rest of the
translation can still use fusions.

After initializing the device, call
`sr_gsu_set_region_hook(&state, try_region, context)`. Use a callback with
signature `unsigned try_region(void *context, SrGsu *g, unsigned budget)`.
The binding survives reset. Passing a null callback removes it.

- Inspect `g->pc`, the registers, prefixes, drawing mode, pixel queues and
  RAM layout before accepting. The runtime offers a marked entry only with
  both ROM and RAM granted, outside a pending jump's delay slot.
- Return zero to execute the original compiled path. The runtime stages
  registers and pixel queues in a temporary device copy. RAM and external
  resources are **shared**. Decline before writing to either, issuing an
  irreversible operation or causing an observable read. Never retain the
  temporary pointer or re-enter the scheduler.
- Accept only a region you can finish within the remaining instruction
  budget. Return the exact count retired and leave the guest at its next
  instruction boundary, with its original register, flag, latch, RAM, pixel
  and prefix effects. Set `pc` to the next prefetched instruction, `pbr` to
  its bank and R15 to its offset plus one, wrapping at 16 bits. Keep the
  scheduler counter, callback bindings and bus controls unchanged. Use
  `sr_gsu_stop(g)` if the replacement includes STOP. The runtime publishes
  the IRQ after accepting the result. Invalid progress, excess charge and
  malformed continuations fault at the original PC with `SR_GSU_BAD_HOOK`.
- Complete any accelerated work that affects guest state before returning.
  Preserve buffered pixel writes and the exact points at which the original
  made them visible. RPIX, ordinary GSU reads, CPU readback, DMA transfers
  and STOP interrupts must all see the same results at the same boundaries.
  A renderer that produces only a display image cannot replace observable
  framebuffer data. Keep the compiled path until that contract is verified.

## DSP-1 cartridges

The DSP-1 is a NEC uPD77C25 running Nintendo's program. Each player supplies
the program and ROM privately. Keep both files and their derivatives out
of shared builds and repositories.

| Cartridge | Banks | Data register | Status register |
| --- | --- | --- | --- |
| HiROM | `$00–$1F` and `$80–$9F` | `$6000–$6FFF` | `$7000–$7FFF` |
| LoROM up to 1 MiB | `$20–$3F` and `$A0–$BF` | `$8000–$BFFF` | `$C000–$FFFF` |

On small LoROM boards the DSP replaces upper-half ROM mirrors. Use the
ordinary CPU bus helpers for these addresses. Leave
`SNESRECOMP_FAST_BUS_HIROM_SIZE` undefined. You may set
`SNESRECOMP_FAST_BUS_DSP1_WORDS=1` for both the runtime and DSP unit to
combine two byte transfers to one port. Transfers across the data/status
boundary still access each port separately. The resident loader recognizes
LoROM map mode `$20` and cartridge type `$03`. Paged adapters must attach
the device after loading the cartridge.

The desktop runtime source list includes the DSP-1 module. When assembling a
custom runtime source list, add `src/snes/dsp1_unit.cpp` and
`src/core/dsp1_rtl.c` for games that call the DSP-1 adapter API. The base
cartridge code calls an attached chip through its operations table.

A game adapter gives the cartridge its chip after the ROM is loaded, in one of
two ways:

- `RtlAttachDsp1Firmware(image, size)` interprets the 8,192-byte image at run
  time. It accepts either byte order.
- `RtlAttachDsp1Program(&g_sr_dsp1_program, NULL, 0)` runs a C translation of
  the image, made at build time beside the generated game code:

  ```sh
  v2regen dsp1 --firmware dsp1.bin --out gen/dsp1_program.c
  ```

  The cartridge then needs no firmware at run time. The translation is one C
  function with a label per reachable instruction. It keeps the chip's state,
  instruction order and handshake, and stops where the interpreter does: at a
  jump-on-RQM that goes backward or to itself while RQM is set. It leaves out
  flag bytes nothing can read before they are formed again. A snapshot taken
  one way loads the other way.

Pass `--native-commands` to specialize proven wait-to-wait phases for a
validated image. The translator checks wait exits, request state, stack
balance and transfer bounds. Other phases use the general translation.
The [firmware graph guide](IR_BEFORE_PACKING.md#dsp-firmware-graph) covers
additional phase proofs, projection math and whole-command HLE. The
[flag reference](BUILD_FLAGS.md#dsp-1-translation) lists the switches.

Either way every access to the data register runs the program to its next wait
for the host, so the chip always answers before the CPU's next instruction.

To check a translation, pass the image as well:
`RtlAttachDsp1Program(&g_sr_dsp1_program, image, size)`. The interpreter then
answers the cartridge and the translation runs beside it; after every access
the whole chip state and the cycle count of the two are compared.
`RtlDsp1Diverged()` reports a mismatch, which is also printed once, and
`RtlDsp1CheckedAccesses()` how many accesses were compared. Run a game's replays
this way before shipping a build that uses the translation alone.

LoROM boards larger than 1 MiB use different DSP-1 wiring. These boards
and DSP-2, DSP-3 and DSP-4 remain unsupported. See the
[Snes9x cartridge decoder](https://github.com/snes9xgit/snes9x/blob/master/memmap.cpp)
for the board selection and port ranges.

## Per-game conventions

Carry forward the source project's neutral conventions:

- executable/window title: `Full Game Name (Recompiled)`;
- default config file: `config.ini`, with optional user/local overlays;
- shared hooks use neutral names such as `RunOneFrameOfGame`;
- game-prefixed names stay in the game project, never in shared runtime APIs;
- cfg files and comments are authored source; generated C is disposable.

## Redistribution boundary

Commit authored cfg, game glue, build scripts, and documentation. Do not commit
or publish:

- ROMs (`*.sfc`, `*.smc`), cartridge firmware, translated firmware or save data
- generated `src/gen/*.c` or generated `recomp/funcs.h`;
- generated-output baseline archives or hash manifests tied to a game ROM;
- WRAM/VRAM/SRAM dumps, traces, screenshots, audio, or extracted assets; or
- prebuilt third-party emulator cores used as a differential oracle.

The tool's generic unit tests synthesize their inputs at runtime and do not
need game data. Projects can keep private generated-output snapshots under
`build/` for local parity checks without redistributing them.

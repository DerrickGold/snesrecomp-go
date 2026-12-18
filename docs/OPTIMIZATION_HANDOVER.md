# Measuring generated code

Use this workflow to decide whether an optimization is useful on a specific
target. The [flag reference](../README.md#build-and-optimization-flags)
separates ordinary generation, compact defaults, shipping settings and
experiments. Start from the same ROM, bank files, compiler and runtime
revision. Keep derived artifacts inside the consuming project's build tree.

For a worked example, see the [F-Zero comparison](COMPARISON.md). It
separates generated object sizes, linked sections, captured routine costs
and whole-program measurements, and records which hooks each test used.

## Measure recovery of hand-written replacements

Inventory every registration by bank, guest address, widths, implementation
and predicate. Include direct calls inside larger hooks, interrupt overrides,
build-time replacements and experimental implementations outside the active
registry. Track both addresses and algorithm families. One callback can hide
several algorithms, and several addresses can use the same C function.

For each workload measure three builds on the same input and time window.

| Build | Game replacements | Compiler passes |
| --- | --- | --- |
| Control | All replacements under test disabled | Fixed baseline |
| Hand-written reference | Full tested set enabled | Same baseline |
| Generated candidate | Same replacements disabled as the control | Baseline plus the generic passes under test |

Hold required platform services and game behavior changes fixed and list
them. Check generated sources, linker symbols and active call paths. The
`--no-hle-hooks` switch covers conditional replacements. It cannot restore a
missing guest routine or turn off a separately linked interrupt handler. Use
a verified decoded reference for unconditional replacements. If a faithful
reference is unavailable, report the gap instead of calling the run hook-free.

Report mean work saved as
`(control − candidate) / (control − hand-written reference)` when the
denominator is positive and large enough to distinguish from noise. Label
each percentage with the game, window, compiler revision and exact hook set.
Keep per-family experiments separate from whole-workload measurements.
Never sum overlapping parent and child savings. A baseline that already
includes earlier passes measures only the additional recovery.

Compare the `game_hooks` inventory in the [optimization report](BUILD_FLAGS.md#guest-pass-overrides-and-evidence)
against the intended set for each build. Check M/X widths separately.
A wide entry can decode successfully while another width only traps.
Confirm embedded helpers and service calls against target sources and
symbols. Turn off only the performance replacements for decoded controls.

Track discovery, proof, emission, execution, fallback, correctness and
measured gain separately. Require an adversarial test of each guard and
exercise both packed and native callers. Use replays to validate results,
never to teach the compiler which addresses, values or outcomes to expect.
An installed callback may intentionally change behavior. Preserve its
predicate, mutations, accepted path and guest fallback unless the project
explicitly authorizes a different contract.

## 1. Establish a reference

Run `go test ./...` in the toolchain checkout. The
[IR operation audit](IR_OPERATION_AUDIT.md) checks which forms can pass
through each optimization and how earlier transformations change later
opportunities. In the game project, generate into separate directories.

```sh
mkdir -p build/regular build/compact
v2regen regen --rom game.sfc --cfg-dir recomp \
  --out-dir build/regular/gen --funcs-out build/regular/funcs.h
v2regen regen --rom game.sfc --cfg-dir recomp --compact-code \
  --out-dir build/compact/gen --funcs-out build/compact/funcs.h \
  --region-report build/compact/regions.json \
  --rom-read-hints build/compact/rom-reads.json
```

Use `stub-census` and `link-audit` on both outputs. Record which entry
variants, traps and public symbols changed. For equivalent transformations,
check CPU state, flags, return frames and the order of observable bus
accesses. Exercise both paths of every runtime guard. A missing entry in a
replay does not establish that it can be removed.

### Comparing guest optimization levels

To isolate the effect of a speed preset, use the same output representation,
runtime profile, host compiler settings and native exception list on both
sides. For a port with a compatible shipping runtime, run the following in
the game project.

```sh
for level in O0 O2 O3; do
  dir="build/compact-$level"
  mkdir -p "$dir"
  v2regen regen --rom game.sfc --cfg-dir recomp --compact-code --profile=shipping \
    "-$level" --out-dir "$dir/gen" --funcs-out "$dir/funcs.h" \
    --optimization-manifest "$dir/passes.json" --optimization-report "$dir/sites.json"
done
```

Label the control **compact shipping at -O0**. It retains compact sharing
and any project packing selection. Record changes such as `-fprofit` as
separate comparisons. Compare `generated_sha256`, `ir_operations` and
individual skip reasons in the [manifests](BUILD_FLAGS.md#guest-pass-overrides-and-evidence)
before timing builds. Use the same replay and record active work separately
from display cadence. Distinguish a measured zero from a missing counter.

## 2. Identify repeated work

- Inspect lowered [regions](ANALYSIS_USAGE.md#inventorying-code-regions-before-paging)
  for overlapping entries, continuations, call boundaries and strongly
  connected components. Supply `--region-root` or `--region-selector` for
  comparisons between paths. Keep assumptions separate from proven edges.
- Inspect [ROM read hints](IR_BEFORE_PACKING.md#indexed-rom-read-hints) for
  tables shared through mirrored addresses. Verify bank, mapper, width,
  bounds and index assumptions before changing placement.
- Run `poll-census` before accelerating a wait. Consider device side effects,
  interrupt service, time advancement and writers outside the current
  CPU block. A status loop can be required for progress.
- Check the [cold-entry inventory](EXPERIMENTAL_STORED_TARGETS.md) when
  handler addresses come from scripts or stored pointers. Open sets of
  candidates cannot justify deleting other destinations.

## 3. Choose an execution strategy

Try [promoted code](PROMOTED_CODE.md) first, on any target. It needs no
pattern for a game. Guest `-O2` and `-O3` include it. Run its check and compare
against the same level with `-fno-promote-state`. Keep placement policy fixed
and measure any layout change separately. Optional `-fdrop-unreached` can
reduce size and depends on a complete trace. The report names the code that hardly ever
runs, which a target short of memory can page. Use the rest of this section for
what is still too large.

Continue with compact native sharing. This retains the normal dispatch
interfaces and shares repeated expansions. Compare its linked size and
execution cost before enabling instruction packing. The shipping profile
also changes the observation contract. Make that a separate decision.

When packing is useful, inspect [cache placement](ANALYSIS_USAGE.md#experimental-cache-working-set).
Use static candidate sizes and the target's instruction and data cache
geometry to budget native blocks. Count record reads, secondary handler
lookups and the extra code reached by native promotion. Keep the discovery
and emission settings identical. Recompute the plan after changing IR
passes, compiler flags, alignment, memory placement or runtime features.

The [pre-packing pipeline](IR_BEFORE_PACKING.md) explains how to combine
IR specializations. Uniform operands can be embedded once in a shared
handler. Varying operands retain their encoded widths. Paired handlers
track each position independently. With GCC, try
`SNESRECOMP_COMPACT_OPERATIONS_O2=1` separately from the overall compiler
optimization level and inspect the linked helper sizes.

## 4. Budget the whole application

| Quantity | What to include |
| --- | --- |
| Resident bytes | Linked code, read-only data, initialized data, BSS, alignment and fixed caches. Use the link map. |
| Peak memory | Stack high-water marks, heap, transient loads, host audio and video surfaces, and any resident cartridge data. |
| Paged storage | Compressed and decoded sizes, index tables, relocation or decoding time, eviction count, maximum active set and pinned callers. |
| CPU cost | Executed instructions, branches, bus calls, dispatch lookups, instruction and data misses, and stalls waiting for devices or other processors. |
| Frame time | Game update, audio service, video preparation, presentation, synchronization waits and storage. Separate startup, transitions and steady play. |

A target with a small cache can slow down when native helpers become larger
or displace another routine. Compare multiple link layouts when the effect
is small. Keep generated code, runtime defines and instrumentation settings
together with every result. Confirm the flags actually reached the intended
translation units.

## 5. Check behavior and performance

Use [state comparisons and replay gates](WORKFLOWS.md#verify-generation-and-execution)
after the static checks. Compare the same inputs, saves and endpoints.
Check exact state and output wherever possible. A control-flow digest can
change when block boundaries change. Investigate the first state difference
separately. Check translated DSP-1 programs against the lockstep interpreter.

Report median and tail frame times, linked size and peak RAM. Keep loading
and gameplay windows separate. Record the emulator mode, cache model, clock,
storage and whether the run used tracing or watchdogs. Confirm promising
results on the intended hardware before generalizing across targets.

## The speed of the recompiler itself

Output has to stay byte-identical, with any `--jobs`. Times are from a busy Mac
with 8 cores, so CPU seconds count for more than wall time.

| | Power Rangers, 8,400 variants | Donkey Kong Country 3, 27,598 variants |
| --- | ---: | ---: |
| Before | 103 s, 107 CPU s | 996 s, 868 CPU s |
| Now | 51 s, 80 CPU s | 575 s, 674 CPU s |

- Bank queries of the value analysis keep every decoded routine, and their
  answers, from one discovery round to the next (`ColdValueCache`).
- Analyses that only read the program run side by side (`sideBySide`).
- The sharing passes scan all files in parallel and merge in file order
  (`perFile`).
- The safety check and the canonical form of a C block are single scans instead
  of eight regular expressions. Tests keep the expressions as the reference.
- Sibling widths are only decoded for the pruning pass, which alone asks.

What is left, largest first:

1. **The same routines are decoded again and again.** `decoder.DecodeFunction` is
   22% of all samples in Donkey Kong: in every discovery round, for exit widths,
   and for each of up to three emissions. A result could be kept as long as the
   call routes it looked up still say the same.
2. **Allocation.** Clearing memory and `madvise` are 21%. `GOGC=400` saved 10% of
   the CPU time for Power Rangers. Check the peak memory before making it a
   default.
3. **Regular expressions** are still 10%, spread over many small places.
4. **`rom.Image.Offset` reads the header for every address**, 2%.
5. **Mario Kart's DS build calls the generator four times** (`tools/build_nds.py`
   and `tools/build_scene_nds.py` in that project). Two of the runs might share
   their decode.

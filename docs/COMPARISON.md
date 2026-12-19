# F-Zero benchmarks for snesrecomp-go and RPTK

## Desktop on Apple M2

| Whole program | snesrecomp-go | RPTK fresh port | RPTK ÷ snesrecomp-go |
| --- | ---: | ---: | ---: |
| **CPU time per frame, Release** | **1.013 ms** | **3.644 ms** | **3.60×** |
| CPU time per frame, both at Clang `-O1` | 1.161 ms | 3.644 ms | 3.14× |
| Instructions per frame | 14.16 M | 53.09 M | 3.75× |
| CPU cycles per frame | 3.20 M | 10.84 M | 3.38× |
| **Peak memory footprint** | **8.64 MiB** | **115.92 MiB** | **13.42×** |
| Peak resident memory | 16.13 MiB | 129.48 MiB | 8.03× |
| Executable on disk | 1.88 MiB | 3.57 MiB | 1.90× |

On F-Zero’s US attract race, the portable `snesrecomp-go` desktop build used **72% less CPU time per frame** and had a **107.3 MiB smaller peak footprint** than a fresh [RetroPortingToolKit (RPTK)](https://github.com/RetroPortingToolKit/snesrecomp) port.

## Nintendo DS in melonDS (4 MiB)

| ARM9 metric | snesrecomp-go | RPTK lean | RPTK ÷ snesrecomp-go |
| --- | ---: | ---: | ---: |
| **Cycles per frame, 11 routines, warm cache** | **17,867** | **96,621** | **5.41×** |
| Cycles per frame, 11 routines, cold cache | 31,504 | 112,192 | 3.56× |
| Linked generated code | 677.6 KiB | 1,400.4 KiB | 2.07× |
| Linked read-only data | 50.6 KiB | 645.6 KiB | 12.75× |
| **Generated code + read-only data** | **728.3 KiB** | **2,046.0 KiB** | **2.81×** |

Generated code and read-only data occupied **17.8% of 4 MiB** versus **50.0%** for RPTK lean, a difference of **1.29 MiB**. The DS timings cover 11 routines. Whole-game DS memory and FPS remain unmeasured for RPTK.

## How we measured

**The baseline includes general recompiler optimizations.** We used `snesrecomp-go` with `-O2`, compact mode and unreachable-variant pruning. Both platforms used the same generated C. We disabled all 18 hand-written performance replacements and left out FZeroDS’s fast memory switches and custom code placement.

### Desktop programs

The desktop rows use Release builds unless marked otherwise. Our minimal SDL host used Clang `-O3` and RPTK’s quick profile used `-O1`. The matched control used `-O1` for both with runtime link-time optimization off.

We report medians from five runs with sound and software rendering. CPU figures cover 1,500 frames after warm-up. M means one million. Memory peaks include startup. macOS reports footprint and resident memory separately. The two figures overlap. File sizes cover the executable alone. Ratios use unrounded values.

**Coverage explains part of the difference.** The F-Zero configuration gave `snesrecomp-go` 21 entry variants plus interrupt vectors. It emitted 783 variants. RPTK’s fresh project compiled four and interpreted 99.91% of the SNES CPU cycles. These timings include the different frontends and execution paths. Both ports reached the race, but [675 bytes of work RAM differed](COMPARISON_APPENDIX.md#e-coverage-and-behavior) at the end.

### Compiled routines on the DS

The fresh RPTK project compiled none of the sampled routines. For this test we used F-Zero Forever’s broader coverage with a lean RPTK configuration and a small substitute runtime. Both projects used Thumb `-Os` for generated code. We replayed 108 calls in melonDS interpreter mode and weighted their cost by call frequency in the race.

The sizes cover all linked generated code and read-only data in each test, excluding runtime and harness code. RPTK retained **625.6 KiB of ROM metadata**. The [link-map breakdown](COMPARISON_APPENDIX.md#c-arm9-code-size) shows how much that contributes to the difference.

Two map updates accounted for **80%** of the sampled warm cycles in `snesrecomp-go` and **90%** in RPTK. A different mix of routines could give a very different ratio.

## Game-specific tuning

With the C compiler flags held fixed, FZeroDS’s fast memory and dispatch settings cut warm cycles from **18,413 to 13,775** and added **166 KiB** of code. This separate test used `-O2` for compact helpers. The DS baseline used `-Os` for all generated files. See the [hand-written replacements and earlier desktop results](COMPARISON_APPENDIX.md#d-port-tuning).

## Benchmark appendices

- [Desktop runs, compiler settings and memory use](COMPARISON_APPENDIX.md#a-desktop-baseline)
- [DS timings by routine and cache state](COMPARISON_APPENDIX.md#b-compiled-routines-on-the-ds)
- [ARM9 object sizes and linked memory](COMPARISON_APPENDIX.md#c-arm9-code-size)
- [Coverage, correctness checks and limits](COMPARISON_APPENDIX.md#e-coverage-and-behavior)
- [Tested revisions and tools](COMPARISON_APPENDIX.md#tested-revisions-and-tools)

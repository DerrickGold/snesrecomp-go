# F-Zero benchmark appendices

[Back to the comparison](COMPARISON.md) · [Measurement guide](OPTIMIZATION_HANDOVER.md)

## A. Desktop baseline

On December 19, 2026, we ran the US ROM from power-on for 1,800 unthrottled frames with no input. We excluded the first 300 frames. Both SDL3 hosts used 960 × 720 software rendering, SNES audio emulation and dummy video and audio drivers. This measures the work of producing frames and audio locally. It excludes physical display and audio latency.

### Recompiler and host settings

| Stage | snesrecomp-go | RPTK fresh port |
| --- | --- | --- |
| Starting configuration | Three banks, 21 configured entry variants and automatic vectors | Setup tool’s default analysis, vectors only, no coverage rounds |
| Generated code | `-O2 --compact-code -fdrop-unreached`, shipping profile, 783 variants | Four compiled variants of one interrupt handler, interpreter fallback |
| Desktop host | Minimal SDL host with FZeroDS frame scheduling, keyboard input and audio stream | Quick profile, launcher linked but skipped, MSU-1, rewind, frame delay and netplay off |
| Release C/C++ flags | Clang `-O3 -DNDEBUG`, runtime ThinLTO | Clang `-O1 -DNDEBUG` |
| Matched control | Clang `-O1 -DNDEBUG`, runtime ThinLTO off | Same five quick Release runs |

The [generator script](https://github.com/DerrickGold/FZeroDS/blob/981ab999bdcc918f789ad35d72e12547e18f112d/tools/regen.sh) also requests `--experimental-direct-routes` and `--experimental-semantic-ir=gathers` at this revision. These options apply across games. We removed the performance hooks from the bank configuration. The portable host enabled compact shipping and latest-block tracking, with tracing, reverse debugging and watchdogs off. It omitted `SNESRECOMP_FAST_BUS`, `SNESRECOMP_FAST_WRAM_CALLS` and `SNESRECOMP_MINIMAL_ACTIVATION_STACK`.

### Five runs per build

We alternated which Release program ran first in each pair. We then ran the portable control five times. Each cell gives process CPU milliseconds per measured frame. Ratios divide the unrounded medians.

| Build | Run 1 | Run 2 | Run 3 | Run 4 | Run 5 | Median |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Portable Release | 0.9958 | 1.0126 | 0.9847 | 1.0747 | 1.0353 | **1.0126** |
| RPTK quick Release | 3.4637 | 3.8908 | 3.1739 | 3.6441 | 3.6537 | **3.6441** |
| Portable control | 1.1606 | 1.1687 | 1.1524 | 1.1542 | 1.1748 | **1.1606** |

The hosts sampled `proc_pid_rusage` across all threads. Our host stopped after the last presentation. RPTK stopped after the last game step, excluding one draw and presentation. Median retired instructions and cycles are per frame. For memory, we took each process’s lifetime peaks from `/usr/bin/time -l`, including startup. Each cell shows the median of five peaks and the range in parentheses.

| Build | Instructions | CPU cycles | Peak footprint (MiB) | Peak resident set (MiB) |
| --- | ---: | ---: | ---: | ---: |
| Portable Release | 14.16 M | 3.20 M | **8.64** (8.63–8.70) | **16.13** (15.47–16.20) |
| RPTK quick Release | 53.09 M | 10.84 M | **115.92** (110.99–116.91) | **129.48** (124.55–130.31) |
| Portable control | 15.99 M | 3.46 M | **8.66** (8.63–8.69) | **16.38** (16.34–16.39) |

macOS reports the process’s memory charge as its footprint and resident pages as its resident set. These measures overlap. A program’s frontend and runtime contribute to both. The Release executables measured 1,975,496 bytes for the portable host and 3,744,784 bytes for RPTK. Those file sizes exclude shared libraries, external assets and the ROM.

<details>
<summary>Peak memory by run, in bytes</summary>

| Build | Measure | Run 1 | Run 2 | Run 3 | Run 4 | Run 5 | Median |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Portable Release | Footprint | 9,060,808 | 9,126,320 | 9,126,320 | 9,044,400 | 9,060,784 | 9,060,808 |
| Portable Release | Resident set | 16,908,288 | 16,859,136 | 16,990,208 | 16,908,288 | 16,220,160 | 16,908,288 |
| RPTK quick Release | Footprint | 122,028,800 | 122,585,856 | 121,553,664 | 121,488,104 | 116,376,320 | 121,553,664 |
| RPTK quick Release | Resident set | 136,249,344 | 136,642,560 | 135,774,208 | 135,725,056 | 130,596,864 | 135,774,208 |
| Portable control | Footprint | 9,109,960 | 9,077,168 | 9,044,400 | 9,060,784 | 9,093,576 | 9,077,168 |
| Portable control | Resident set | 17,186,816 | 17,170,432 | 17,137,664 | 17,154,048 | 17,170,432 | 17,170,432 |

</details>

### What happens without optimization flags?

As a separate diagnostic, we omitted the optimization level, compact mode and optional passes. The legacy diagnostic profile emitted 2,274 variants and reported 54 unresolved indirect sites. We allowed stubs to finish generation. Three Clang `-O3` desktop runs took 1.130–1.337 ms per frame (median 1.228 ms) and matched the portable build’s final work RAM. The DS routine harness with this output exceeded the linker’s main RAM region by 1,717,836 bytes, so there is no 4 MiB timing for that configuration.

## B. Compiled routines on the DS

The December 17, 2026 test replayed 108 captured calls. We chose these 11 routines because FZeroDS already had hand-written replacements that could record inputs and expected outputs. The timed builds used the generated routines. Every completed call matched the recorded return value, checked registers and flags, and all 128 KiB of work RAM after adjusting the stack pointer for the return. The sample emphasizes work the port author had optimized.

### Configurations

- **Portable** uses the desktop baseline’s generated C. GCC compiled all generated files as Thumb `-Os`. The runtime used the DS library’s usual ARM `-O2` and Thumb `-Os` mix, compact shipping, latest-block tracing and hardware-only video. None of the sampled routines used the PPU.
- **Mixed** changes only `compact_v2.c` to Thumb `-O2`. This is the generic setting reported in the [README](../README.md).
- **FZeroDS** adds the port’s fast memory and dispatch settings to Mixed. All three configurations disabled the 18 performance replacements.
- **RPTK release** uses the [F-Zero Forever recipe](https://github.com/mstan/FZeroSNESRecomp/blob/734cdd2d9ee37506accb1e9fe1f7764242a78f30/recomp/generate.toml). **RPTK lean** disables `instruction_blocks`, `region_paced` and `aot_resume` in that recipe. Both use Thumb `-Os` for generated files. The small ARM `-O2` substitute runtime implements the memory and arithmetic registers needed here. It omits scheduler deadlines, hooks and most I/O effects. We checked this configuration only on the captured calls.

The test excluded the game loop, rendering, sound, ROM paging and placement in instruction tightly coupled memory (ITCM). The ROM stayed resident.

The DS harness read cascaded emulated timers with interrupts disabled. It cleaned the data cache and invalidated the instruction cache before a cold call. The warm test timed 16 back-to-back calls, subtracting a restore-only loop. Repeats of the FZeroDS and lean configurations produced identical reports. The timed cache model estimates ARM9 costs. No physical DS was used for these measurements.

### Weighted ARM9 cycles per attract frame

The 11-routine columns cover all 108 calls. RPTK release requested its interpreter for Velocity and Accelerate, which use hardware arithmetic. The nine-routine columns exclude those 18 calls from every build.

| Build | RAM | 11 warm | 11 cold | 9 warm | 9 cold |
| --- | ---: | ---: | ---: | ---: | ---: |
| Portable | 4 MiB | 17,867 | 31,504 | 15,917 | 26,120 |
| Mixed | 4 MiB | 18,413 | 31,778 | 16,411 | 26,400 |
| FZeroDS | 4 MiB | 13,775 | 24,832 | 12,635 | 20,937 |
| RPTK lean | 4 MiB | 96,621 | 112,192 | 93,201 | 105,852 |
| RPTK lean, placement check | 32 MiB | 97,720 | 113,458 | 94,253 | 106,895 |
| RPTK release | 32 MiB | — | — | 249,141 | 265,624 |

With 4 MiB, RPTK lean used **5.41×** the warm cycles of Portable and **5.25×** those of Mixed. The 32 MiB emulator cached its extended RAM. Moving the same lean image there increased the warm total by 1.1%.

### Warm cycles per call

We multiplied each mean by the observed call count, added the products and divided by 1,500 frames. The totals use tenths of a cycle from the reports. This table rounds each mean to the nearest cycle.

| Routine | Calls in 1,500 frames | Portable | Mixed | FZeroDS | RPTK lean | RPTK release |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| CourseTile | 470 | 949 | 1,062 | 786 | 3,565 | 15,130 |
| Velocity | 470 | 4,357 | 4,593 | 2,437 | 4,713 | — |
| Accelerate | 315 | 2,787 | 2,680 | 1,792 | 9,254 | — |
| Turn | 470 | 621 | 618 | 627 | 1,378 | 2,640 |
| Heading | 470 | 934 | 1,012 | 807 | 4,870 | 12,008 |
| Limit | 470 | 720 | 723 | 669 | 2,576 | 5,277 |
| Move | 470 | 660 | 665 | 607 | 2,269 | 4,721 |
| Octant | 470 | 851 | 938 | 787 | 3,809 | 10,772 |
| Direction | 239 | 861 | 856 | 634 | 1,899 | 4,499 |
| MapRow | 470 | 21,926 | 22,139 | 17,420 | 136,580 | 369,364 |
| MapColumn | 470 | 23,700 | 24,784 | 18,298 | 141,438 | 372,931 |

MapRow and MapColumn dominate both totals. For Velocity the difference between Portable and RPTK lean was just 8%. The generated map routines differ in work RAM access, helper calls and interpreter handoff checks. This test does not isolate the cost of each difference.

## C. ARM9 code size

### Linked routine tests

The following totals sum the allocated `.text*` and `.rodata*` sections from generated objects in the ARM9 test link maps. They exclude discarded sections, padding, the benchmark harness and runtime objects. These tests used RPTK's release defines, including mod support. The RPTK totals include the retained ROM metadata.

| Routine test | Code | Read-only data | Total |
| --- | ---: | ---: | ---: |
| Portable | 693,890 B | 51,859 B | 745,749 B |
| Mixed | 698,672 B | 51,859 B | 750,531 B |
| FZeroDS | 869,118 B | 51,859 B | 920,977 B |
| RPTK, lean | 1,434,014 B | 661,117 B | 2,095,131 B |
| RPTK, release recipe | 3,570,096 B | 849,105 B | 4,419,201 B |

The overview uses Portable and RPTK lean. The difference is **1,349,382 bytes** (64.4%). Of RPTK lean’s 661,117 bytes of read-only data, 640,592 came from `gen_source_reads_v2.o`, which describes the source ROM spans. Subtracting those bytes leaves 1,454,539 bytes of code and read-only data, or 1.95× the portable total. This is an accounting check. We did not build or time a port with that metadata removed.

The linked images cover different sets of translated routines. The totals include every retained generated routine, even those outside the timing sample. RPTK lean’s generated objects also contributed 80 bytes of `.bss` and 16 bytes of `.init_array` outside these totals. The percentages in the overview use 4,194,304 bytes as the reference capacity. The game, runtime, stacks, graphics and sound also need memory.

The release recipe's generated sections alone exceeded the DS's 4 MiB of main RAM by **224,897 bytes**. Its code alone was below that limit. The lean test fit with a small substitute runtime. Whether a full RPTK port could fit with other layout choices remains open.

For scale, the separate FZeroDS game build reported 1,246,432 bytes of ARM9 text and read-only data, 564 bytes of initialized data and 504,436 bytes of BSS. Those figures exclude dynamically allocated memory and do not describe the size of the cartridge file.

### Generated objects before linking

The object survey used the ordinary FZeroDS build **with hooks enabled**, so its totals cannot be subtracted from the routine tests to estimate linker savings. FZeroDS used compact `-O2` and unreachable-variant pruning.

Both sets of generated C files used GCC for ARM946E-S, Thumb `-Os`. The GNU `size` text column includes read-only data. This comparison excludes runtime objects and compiles RPTK without mod support. The metadata column isolates RPTK's `source_reads_v2.o`, which holds hashes of source ROM spans.

| Generated objects | Excluding that metadata | Metadata | Total text and read-only data |
| --- | ---: | ---: | ---: |
| snesrecomp-go, FZeroDS | 915,701 B | — | 915,701 B |
| RPTK, lean | 1,490,877 B | 649,885 B | 2,140,762 B |
| RPTK, F-Zero Forever release recipe | 3,815,095 B | 649,737 B | 4,464,832 B |

Excluding the metadata gives roughly **42, 97 and 248 bytes per translated instruction**, respectively. Counts sum over variants, so the same ROM address can occur more than once. The denominators were 21,877 instructions for FZeroDS and 15,365 for RPTK. The projects compiled different sets of code. These averages describe the output of each project.

## D. Port tuning

### DS runtime switches

Moving from Mixed to FZeroDS saved 4,638 warm cycles per weighted frame (25.2%) at a cost of 170,446 extra code bytes. Both builds used Thumb `-Os` for banks and Thumb `-O2` for `compact_v2.c`. The port enabled `SNESRECOMP_FAST_BUS=2`, `SNESRECOMP_FAST_WRAM_CALLS`, `SNESDS_FAST_RESIDENT` and `SNESDS_SPLIT_ROM_HITS` together. The test does not assign savings to individual switches.

The playable [FZeroDS port](https://github.com/DerrickGold/FZeroDS/tree/981ab999bdcc918f789ad35d72e12547e18f112d) uses a 192-line crop, DS display hardware for Mode 7 and the ARM7 for audio. Its [porting notes](https://github.com/DerrickGold/FZeroDS/blob/981ab999bdcc918f789ad35d72e12547e18f112d/PORTING.md) document color differences and a timing option under which X and Y may arrive after a frame's pad read. The isolated timings here do not measure those presentation choices or the benefits of `fit` placement.

### Earlier desktop comparison

The December 17 runs used a minimal host with fast bus, fast WRAM calls and a minimal activation stack. The 18 hand-written replacements stayed off. We compared this host with RPTK’s fresh port (plain) and F-Zero Forever 2.2.0-alpha.9 in `--stock` mode with rewind and frame delay off. Each column below covers three runs using the same 300-frame warm-up and 1,500-frame measurement window as the later tests.

The **4.10× to 4.25×** CPU-time ratios came from these runs. Comparing them with the December 19 baseline cannot isolate the effect of tuning because the timings also varied between sessions. Values below are medians per frame. Parentheses give ranges for cycles and CPU time.

| Metric | Tuned host | RPTK Forever | RPTK plain |
| --- | ---: | ---: | ---: |
| Instructions | 14.11 M | 46.96 M (3.33×) | 52.97 M (3.75×) |
| CPU cycles | 3.10 M (3.09–3.10) | 10.16 M (9.19–10.26) | 10.77 M (10.30–11.45) |
| CPU time | 0.916 ms (0.911–0.936) | 3.753 ms (2.819–3.813) | 3.895 ms (3.163–4.321) |

Peak memory came from `/usr/bin/time -l` over each process's **entire lifetime**, including startup. Each cell shows the range across the same three runs. The OS reports footprint and resident set size separately.

| Metric | Tuned host | RPTK Forever | RPTK plain |
| --- | ---: | ---: | ---: |
| Peak footprint | 10.17–10.25 MiB | 63.55–81.38 MiB | 112.39–116.70 MiB |
| Peak resident set | 20.91–21.00 MiB | 313.53–322.63 MiB | 127.67–131.98 MiB |

A separate memory-only run of Forever reached a 37.22 MiB footprint and a 142.83 MiB resident set. That spread makes the peak particularly sensitive to which runs are included.

### Where the work went

The most useful comparison inside the programs combines game CPU and sound because RPTK advances the sound system during its game step. The table shows approximate host instructions per measured frame.

| Work | Tuned host | RPTK Forever | RPTK plain |
| --- | ---: | ---: | ---: |
| Game CPU and sound | 5.13 M | 32.81 M | 37.29 M |
| Drawing | 4.49 M | 5.96 M | 6.27 M |
| Combined | **9.62 M** | **38.77 M** | **43.56 M** |
| Remaining process work, by subtraction | 4.49 M | 8.19 M | 9.41 M |

Treat the breakdown as approximate. The per-call counters covered the process in the minimal host and the calling thread in RPTK. The FZeroDS draw path includes raster interrupt work. The programs also have different frontend features. The whole-process measurements above use the same type of counter across all three programs.

In the `snesrecomp-go` host, the game step accounted for about **0.27 M** instructions and sound for **4.86 M**. Together, sound and drawing made up roughly 97% of the 9.62 M subtotal. A separate headless check found that enabling the 18 hand-written replacements reduced the game step from about 266,000 to 244,000 instructions. That leaves little room for a whole-program improvement from those routines on this desktop. Both projects still emulate the SPC700 and sound DSP.

In separate headless runs, median game CPU plus sound time was 0.44 ms for `snesrecomp-go`, 2.00 ms for Forever and 2.27 ms for the plain port. In an isolated Mac test of the captured functions, RPTK lean retired 1.61× as many instructions as the tuned FZeroDS configuration across 11 routines. The release recipe used 3.89× across the common nine. The Mac test repeated each call 1,000 times with restore costs subtracted. These host instruction ratios cannot predict ARM9 cycles.

## E. Coverage and behavior

RPTK’s exit reports measure the fraction of modeled SNES main CPU cycles handled by the interpreter across all 1,800 frames. This fraction is independent of the host time spent in the interpreter.

| Configuration | Compiled variants | Interpreted 65C816 cycles |
| --- | ---: | ---: |
| snesrecomp-go | 783 | 0% by design |
| RPTK Forever | 459 | 88.63% |
| RPTK plain | 4 | 99.91% |
| RPTK plain after one coverage round | 412 | 94.59% |

The optional coverage round used the same attract route for collection and evaluation. It reduced game CPU plus sound to about 35.7 M host instructions per frame, but the WRAM checks changed. The cause remains unresolved, so that run is excluded from the main comparisons.

The portable and tuned `snesrecomp-go` hosts matched at every 300-frame work RAM (WRAM) checkpoint. The fresh RPTK port repeated its own checkpoint hashes through frame 1,500 and its final WRAM dump at frame 1,800. All reached the same attract race. At frame 1,800, 675 of 131,072 bytes differed between the portable build and the fresh port. The difference against Forever was 676 bytes. These checks establish repeatability within builds. They leave full-game equivalence, sound quality and accuracy open.

`snesrecomp-go` has no general 65C816 interpreter fallback. Its compact executor handles operations selected at build time. The optimized F-Zero generation log still listed five unresolved indirect sites. Reaching a missing target can stop the port. RPTK’s fallback lets a new port exercise code outside its compiled set. See [Choosing a toolchain](../README.md#choosing-a-toolchain).

## Tested revisions and tools

| Component | Version used |
| --- | --- |
| F-Zero (US) | SHA-256 `bf16c3c867c58e2ab061c70de9295b6930d63f29f81cc986f5ecae03e0ad18d2` |
| FZeroDS | [`981ab99`](https://github.com/DerrickGold/FZeroDS/tree/981ab999bdcc918f789ad35d72e12547e18f112d) with [snesrecomp-go `f076c1b`](https://github.com/DerrickGold/snesrecomp-go/tree/f076c1b5708a8e6596729215a5b4027d1de427a1) and [snesrecomp-nds `ea74b15`](https://github.com/DerrickGold/snesrecomp-nds/tree/ea74b150916e54f47b821fabbe1d8e422e3d0ffa) |
| RPTK | [snesrecomp `35aee45`](https://github.com/RetroPortingToolKit/snesrecomp/tree/35aee4540e1d7bbe46c28a902c8e2cd68eb59b18), [F-Zero Forever `734cdd2`](https://github.com/mstan/FZeroSNESRecomp/tree/734cdd2d9ee37506accb1e9fe1f7764242a78f30), [recomp-ui `009c9d9`](https://github.com/RetroPortingToolKit/recomp-ui/tree/009c9d9707aa327206ce255131db7814338366a3) |
| Desktop | Apple M2, macOS 27.2, Apple clang 21.0, SDL 3.4.20 |
| DS | BlocksDS, Wonderful GCC 16.2.0, local melonDS fork based on `e52bfa7`, `--no-jit --arm9-cache timed` |

The benchmark used local harnesses and added counters to the RPTK desktop host. This report summarizes the saved runs. It does not ship the harnesses, ROM, generated game code, captured memory or third-party builds. The RPTK maintainers have not reviewed the comparison.

# F-Zero benchmarks for snesrecomp-go and RetroPortingToolKit

On the F-Zero (US) attract race, the `snesrecomp-go` build used fewer
ARM9 cycles for a set of compiled routines and retired fewer instructions
per frame on an Apple M2. A new port built with
[RetroPortingToolKit (RPTK)](https://github.com/RetroPortingToolKit/snesrecomp)
also reached the race with only four compiled variants in its initial
configuration. Its interpreter covered the rest.

These results are from **one game on December 17, 2026**, with
`snesrecomp-go` [`f076c1b`](https://github.com/DerrickGold/snesrecomp-go/commit/f076c1b5708a8e6596729215a5b4027d1de427a1).
They describe the [tested revisions](#tested-revisions-and-tools). Later
compiler changes need a new measurement.

| Question | snesrecomp-go | RPTK | What was measured |
| --- | ---: | ---: | --- |
| [How much code did the linker keep?](#arm9-code-size) | 920,977 B | 2,095,131 B lean, 4,419,201 B release recipe | Generated code and read-only data in the routine tests, with the FZeroDS settings on our side |
| [How much ARM9 work did 11 routines take?](#compiled-routines-on-the-ds) | 18,413 cycles | 96,621 cycles | Weighted cost per attract frame, generic settings vs lean, warm cache, emulated 4 MiB DS |
| [How much work did the desktop programs do?](#desktop-programs) | 14.11 M instructions | 46.96 M Forever, 52.97 M plain | Median per frame after warm-up, including the SDL hosts |

**The DS tests measure compiled calls.** Only the desktop comparison
runs complete programs on both sides. The results give no whole-game
DS frame rate for RPTK. All ratios below divide the RPTK result by the
corresponding `snesrecomp-go` result unless the text names another baseline.

## Choosing a toolchain

`snesrecomp-go` translates configured 65C816 routines to C. A project
can target different machines with the same generated sources, supply
its own frontend, and use [runtime settings](BUILD_FLAGS.md) and
[static program reports](PROGRAM_REPORT.md) to tune memory use.
There is no general 65C816 interpreter fallback. The optional packed
executor dispatches operations selected at build time. If analysis misses
a jump destination, a port can trap. The F-Zero generation log
listed five unresolved indirect sites. Testing one race cannot establish
coverage of a whole cartridge.

RPTK combines ahead-of-time compilation with a 65C816 interpreter.
That gave the initial port a way to run code outside the compiled set
while the developer worked on coverage. It also provides project setup,
launcher integration and tooling for features such as mods and netplay.
Use the [toolchain overview](../README.md#choosing-a-toolchain) to weigh
those features against the work of building a custom port.

## ARM9 code size

Two experiments answer different questions. The first compiled the
ordinary FZeroDS generated sources with its regular hook configuration.
The second linked the **routine tests** with the port's 18 hand-written
performance replacements disabled.

### Before linking

Both sets of generated C files used GCC for ARM946E-S, Thumb `-Os`.
The GNU `size` text column includes read-only data. This comparison
excludes runtime objects and compiles RPTK without mod support.
The metadata column isolates RPTK's `source_reads_v2.o`, which holds
hashes of source ROM spans.

| Generated objects | Excluding that metadata | Metadata | Total text and read-only data |
| --- | ---: | ---: | ---: |
| snesrecomp-go, FZeroDS | 915,701 B | — | 915,701 B |
| RPTK, lean | 1,490,877 B | 649,885 B | 2,140,762 B |
| RPTK, F-Zero Forever release recipe | 3,815,095 B | 649,737 B | 4,464,832 B |

For FZeroDS the guest compiler used compact `-O2` and unreachable-variant
pruning. RPTK's [release recipe](https://github.com/mstan/FZeroSNESRecomp/blob/734cdd2d9ee37506accb1e9fe1f7764242a78f30/recomp/generate.toml)
enabled `instruction_blocks`, `region_paced` and `aot_resume`. The lean
experiment disabled all three. Only the captured calls were checked
in that configuration.

Excluding the metadata gives roughly **42, 97 and 248 bytes per translated
instruction**, respectively. Counts sum over variants, so the same ROM
address can occur more than once. The denominators were 21,877 instructions
for FZeroDS and 15,365 for RPTK. The projects compiled different sets of
code. These averages describe the output of each project.

### After linking

The following totals sum the allocated `.text*` and `.rodata*` sections
from generated objects in the ARM9 test link maps. They exclude discarded
sections, padding, the benchmark harness and runtime objects. These tests
used RPTK's release defines, including mod support. The RPTK totals include
the retained ROM metadata.

| Routine test | Code | Read-only data | Total |
| --- | ---: | ---: | ---: |
| snesrecomp-go, generic | 698,672 B | 51,859 B | 750,531 B |
| snesrecomp-go, FZeroDS settings | 869,118 B | 51,859 B | 920,977 B |
| RPTK, lean | 1,434,014 B | 661,117 B | 2,095,131 B |
| RPTK, release recipe | 3,570,096 B | 849,105 B | 4,419,201 B |

The release recipe's generated sections alone exceeded the DS's
4 MiB of main RAM by **224,897 bytes**. Its code alone was
below that limit. The lean test fit with a small substitute runtime.
Whether a full RPTK port could fit with other layout choices remains open.

For scale, the separate FZeroDS game build reported 1,246,432 bytes
of ARM9 text and read-only data, 564 bytes of initialized data and
504,436 bytes of BSS. Those figures exclude dynamically allocated memory
and do not describe the size of the cartridge file.

## Compiled routines on the DS

The harness replayed **108 calls to 11 routines** captured in the attract
race. The routines were selected because FZeroDS had hand-written
replacements for them. Those replacements provided input and expected
output snapshots. The timed `snesrecomp-go` builds ran the generated
versions. Each completed call matched the captured return value, checked
CPU registers and flags, and all 128 KiB of work RAM (WRAM), with the
stack pointer adjusted for the return. This is a check against the
captured port behavior. It cannot establish SNES hardware accuracy.

RPTK's generated code ran on a small substitute runtime that modeled the
memory and arithmetic registers needed here. It omitted normal scheduler
deadlines, hooks and most I/O effects. The `snesrecomp-go` side used its
own runtime. The test excluded the game loop, rendering, sound, ROM
paging and placement in instruction tightly coupled memory (ITCM).

### Weighted ARM9 cycles per attract frame

The first pair of columns covers all 108 calls. The last pair uses only
the 90 calls to the nine routines that completed as compiled code in
every configuration. RPTK's release recipe requested interpreter
execution for Velocity and Accelerate, which use hardware arithmetic.
Those 18 calls have no compiled-only timing for that recipe.

| Configuration | DS RAM | 11 warm | 11 cold | 9 warm | 9 cold |
| --- | ---: | ---: | ---: | ---: | ---: |
| snesrecomp-go, generic | 4 MiB | 18,413 | 31,778 | 16,411 | 26,400 |
| snesrecomp-go, generic, all generated files `-Os` | 4 MiB | 17,867 | 31,504 | 15,917 | 26,120 |
| snesrecomp-go, FZeroDS settings | 4 MiB | 13,775 | 24,832 | 12,635 | 20,937 |
| RPTK, lean | 4 MiB | 96,621 | 112,192 | 93,201 | 105,852 |
| RPTK, release recipe | **32 MiB** | — | — | 249,141 | 265,624 |

- **Same 4 MiB layout.** RPTK lean used 5.25× the generic build's warm
  cycles and 3.53× its cold cycles. The generic and tuned builds used
  Thumb `-Os` for the banks and Thumb `-O2` for `compact_v2.c`. Compiling
  every generated file on both sides at Thumb `-Os` gave a 5.41× warm ratio.
- **Platform tuning.** Enabling the FZeroDS runtime settings saved
  4,638 warm cycles per weighted frame, a 25.2% reduction (1.34×).
  The larger linked code size above is part of that trade-off. The
  switches include `SNESRECOMP_FAST_BUS=2`, `SNESRECOMP_FAST_WRAM_CALLS`,
  `SNESDS_FAST_RESIDENT` and `SNESDS_SPLIT_ROM_HITS`. The generic build
  retained compact shipping, latest-block tracing and hardware-only
  video. No tested routine used the PPU.
- **Different memory layouts.** The release recipe used 15.18× the
  generic build's warm cycles and 10.06× its cold cycles on the nine
  shared routines. Its image required the expanded emulator with caching
  enabled in the extended region. As a placement check, moving the lean
  image there changed its 11-routine warm total from 96,621 to 97,720.

### Why the routine mix matters

Mean warm cycles per call are rounded here. The weighted totals use
the recorded tenths of a cycle before rounding. Multiply each mean by its observed
call count, sum the products, then divide by 1,500 attract frames.

| Routine | Calls in 1,500 frames | Generic | FZeroDS settings | RPTK lean | RPTK release |
| --- | ---: | ---: | ---: | ---: | ---: |
| CourseTile | 470 | 1,062 | 786 | 3,565 | 15,130 |
| Velocity | 470 | 4,593 | 2,437 | 4,713 | — |
| Accelerate | 315 | 2,680 | 1,792 | 9,254 | — |
| Turn | 470 | 618 | 627 | 1,378 | 2,640 |
| Heading | 470 | 1,012 | 806 | 4,870 | 12,008 |
| Limit | 470 | 723 | 669 | 2,576 | 5,277 |
| Move | 470 | 665 | 606 | 2,269 | 4,721 |
| Octant | 470 | 938 | 787 | 3,809 | 10,772 |
| Direction | 239 | 856 | 634 | 1,899 | 4,499 |
| MapRow | 470 | 22,139 | 17,420 | 136,580 | 369,364 |
| MapColumn | 470 | 24,784 | 18,298 | 141,438 | 372,931 |

**MapRow and MapColumn account for about 80% of generic warm cycles
and 90% of RPTK lean warm cycles.** Velocity was within 3% between these
two configurations. The overall ratio depends heavily on the mix of calls.
The generated map routines differ in how they access WRAM and how often
they call helpers or check for a possible interpreter handoff. This test
did not isolate a cycle cost for each difference.

The DS harness read cascaded emulated timers with interrupts disabled.
It cleaned the data cache and invalidated the instruction cache before
a cold call. The warm test timed 16 back-to-back calls, subtracting a
restore-only loop. Repeats of the FZeroDS and lean configurations produced
identical reports. The timed cache model estimates ARM9 costs. No physical
DS was used for these measurements.

## Desktop programs

All three SDL3 programs ran the same US ROM from power-on for 1,800
unthrottled frames with no input. Each used a 960 × 720 window, SDL's
dummy video and audio drivers, software rendering and SNES sound
emulation. The measurements cover the **1,500 frames after the first
300**. Each column summarizes three runs.

| Program | Configuration |
| --- | --- |
| snesrecomp-go | Minimal SDL host with keyboard input, rendering and an audio stream. FZeroDS frame scheduling and fast bus settings, 18 performance replacements disabled, watchdogs and debug tracing off. |
| RPTK Forever | F-Zero Forever 2.2.0-alpha.9 release profile with `--stock`, rewind and frame delay off. |
| RPTK plain | Project created with RPTK's setup tool, default analysis configuration and no coverage rounds. CMake Release build reporting the framework's quick profile. Launcher UI included, netplay disabled. |

### Whole process

Values are medians per frame. Parentheses give the range across runs.
M means one million. The first row counts retired host instructions.
The two RPTK programs retired 3.33× and 3.75× as many instructions per
frame as the minimal host. Those ratios include frontend work.

| Metric | snesrecomp-go | RPTK Forever | RPTK plain |
| --- | ---: | ---: | ---: |
| Instructions | 14.11 M | 46.96 M (3.33×) | 52.97 M (3.75×) |
| CPU cycles | 3.10 M (3.09–3.10) | 10.16 M (9.19–10.26) | 10.77 M (10.30–11.45) |
| CPU time | 0.916 ms (0.911–0.936) | 3.753 ms (2.819–3.813) | 3.895 ms (3.163–4.321) |

The hosts sampled `proc_pid_rusage` across all threads. The minimal host
ended its interval after the last presentation. RPTK ended after the
last game step, leaving one draw and presentation outside the interval.
These figures describe steady-state execution. They exclude startup,
loading and the first 300 frames. Actual GPU output, display latency
and battery use were outside the test.

Peak memory came from `/usr/bin/time -l` over each process's **entire
lifetime**, including startup. Each cell shows the range across the same
three runs. The OS reports footprint and resident set size separately.

| Metric | snesrecomp-go | RPTK Forever | RPTK plain |
| --- | ---: | ---: | ---: |
| Peak footprint | 10.17–10.25 MiB | 63.55–81.38 MiB | 112.39–116.70 MiB |
| Peak resident set | 20.91–21.00 MiB | 313.53–322.63 MiB | 127.67–131.98 MiB |

A separate memory-only run of Forever reached a 37.22 MiB footprint
and a 142.83 MiB resident set. That spread makes the peak particularly
sensitive to which runs are included.

### Where the work went

The most useful comparison inside the programs combines game CPU and
sound because RPTK advances the sound system during its game step.
The table shows approximate host instructions per measured frame.

| Work | snesrecomp-go | RPTK Forever | RPTK plain |
| --- | ---: | ---: | ---: |
| Game CPU and sound | 5.13 M | 32.81 M | 37.29 M |
| Drawing | 4.49 M | 5.96 M | 6.27 M |
| Combined | **9.62 M** | **38.77 M** | **43.56 M** |
| Remaining process work, by subtraction | 4.49 M | 8.19 M | 9.41 M |

Treat the breakdown as approximate. The per-call counters covered the
process in the minimal host and the calling thread in RPTK. The
FZeroDS draw path includes raster interrupt work. The programs also
have different frontend features. The whole-process measurements above
use the same type of counter across all three programs.

In the `snesrecomp-go` host, the game step accounted for about **0.27 M**
instructions and sound for **4.86 M**. Together, sound and drawing made
up roughly 97% of the 9.62 M subtotal. A separate headless check found
that enabling the 18 hand-written replacements reduced the game step
from about 266,000 to 244,000 instructions. That leaves little room for
a whole-program improvement from those routines on this desktop.
Both projects still emulate the SPC700 and sound DSP.

In separate headless runs, median game CPU plus sound time was 0.44 ms
for `snesrecomp-go`, 2.00 ms for Forever and 2.27 ms for the plain port.
In an isolated Mac test of the captured functions, RPTK lean retired
1.61× as many instructions as the tuned FZeroDS configuration across
11 routines. The release recipe used 3.89× across the common nine.
The Mac test repeated each call 1,000 times with restore costs subtracted.
These host instruction ratios cannot predict ARM9 cycles.

### Coverage and behavior

RPTK's exit reports counted the share of **modeled SNES main CPU cycles**
executed by its interpreter over all 1,800 frames. These percentages
describe guest execution coverage, independent of the host CPU time.

| Configuration | Compiled variants | Interpreted 65C816 cycles |
| --- | ---: | ---: |
| snesrecomp-go | 783 | 0% by design |
| RPTK Forever | 459 | 88.63% |
| RPTK plain | 4 | 99.91% |
| RPTK plain after one coverage round | 412 | 94.59% |

The optional coverage round used the same attract route for collection
and evaluation. It reduced game CPU plus sound to about 35.7 M host
instructions per frame, but the WRAM checks changed. The cause remains
unresolved, so that run is excluded from the main comparisons.

Repeated runs of each of the three main configurations agreed at the
300-frame WRAM checkpoints. All reached the same attract race.
At frame 1,800, **676 of 131,072 bytes** differed between `snesrecomp-go`
and Forever, and **675** differed between `snesrecomp-go` and the plain
port. The tests establish repeatability within each build. They do
not establish full-game equivalence, sound quality or relative accuracy.

## What carries over to a port

The same generated F-Zero C could be compiled for both the desktop
host and the DS routine harness. The DS-specific choices live in the
port and runtime. The playable [FZeroDS port](https://github.com/DerrickGold/FZeroDS/tree/981ab999bdcc918f789ad35d72e12547e18f112d)
uses a 192-line crop, DS display hardware for Mode 7 and the ARM7 for
audio. Its [porting notes](https://github.com/DerrickGold/FZeroDS/blob/981ab999bdcc918f789ad35d72e12547e18f112d/PORTING.md)
document color differences and a timing option under which X and Y
may arrive after a frame's pad read. The isolated timings here do not
measure those presentation choices or the benefits of `fit` placement.

If your target has a small memory budget, measure the linked sections
and the complete program's memory use separately. If you need to get an
untested route running quickly, interpreter fallback may be worth its cost.
The [measurement guide](OPTIMIZATION_HANDOVER.md) explains how to keep
the workload and hook configuration fixed while testing a change.

## Tested revisions and tools

| Component | Version used |
| --- | --- |
| F-Zero (US) | SHA-256 `bf16c3c867c58e2ab061c70de9295b6930d63f29f81cc986f5ecae03e0ad18d2` |
| FZeroDS | [`981ab99`](https://github.com/DerrickGold/FZeroDS/tree/981ab999bdcc918f789ad35d72e12547e18f112d) with [snesrecomp-go `f076c1b`](https://github.com/DerrickGold/snesrecomp-go/tree/f076c1b5708a8e6596729215a5b4027d1de427a1) and [snesrecomp-nds `ea74b15`](https://github.com/DerrickGold/snesrecomp-nds/tree/ea74b150916e54f47b821fabbe1d8e422e3d0ffa) |
| RPTK | [snesrecomp `35aee45`](https://github.com/RetroPortingToolKit/snesrecomp/tree/35aee4540e1d7bbe46c28a902c8e2cd68eb59b18), [F-Zero Forever `734cdd2`](https://github.com/mstan/FZeroSNESRecomp/tree/734cdd2d9ee37506accb1e9fe1f7764242a78f30), [recomp-ui `009c9d9`](https://github.com/RetroPortingToolKit/recomp-ui/tree/009c9d9707aa327206ce255131db7814338366a3) |
| Desktop | Apple M2, macOS 27.2, Apple clang 21.0, SDL 3.4.20 |
| DS | BlocksDS, Wonderful GCC 16.2.0, local melonDS fork based on `e52bfa7`, `--no-jit --arm9-cache timed` |

The benchmark used local harnesses and added counters to the RPTK
desktop host. This report summarizes the saved runs. It does not ship
the harnesses, ROM, generated game code, captured memory or third-party
builds. The RPTK maintainers have not reviewed the comparison.

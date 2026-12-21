# Promoted code

> **Defaults.** Guest `-O2` and `-O3` enable promotion in full builds.
> Use `-fno-promote-state` to disable it. Width pruning remains an explicit
> experimental option because a missing width cannot fall back.

`-fpromote-state` gives guest routines a second C body that a compiler can
optimize. Registers and flags live in local variables, work RAM is read and
written directly, flags nobody looks at are not computed, and routines call
each other as plain C functions. The result is portable C. The pass knows
nothing about a game or a target. It learns everything from the guest code.

The ordinary body stays. Wherever the promoted one meets something it cannot
prove, it stores the exact machine state and the ordinary body goes on from
that block. This fallback requires the ordinary variant to be present.

`-fdrop-unreached` makes the output smaller. The decoder has to allow for
every register width a computed jump could find, so a routine usually has
several ordinary bodies and the program uses one. This pass leaves out the
others. Read [what that means](#leaving-out-width-variants) before using it.

[Use](#use) · [Choose the routines](#choose-the-routines) · [Contract](#what-a-port-can-rely-on) ·
[How it works](#how-it-works) · [Check a game](#check-a-game) ·
[Hints for platforms](#hints-for-platforms) · [Results](#results) ·
[Limits](#limits) · [Paths not taken](#paths-not-taken)

## Use

```sh
snesbuild regen -O2 --program-report build/program.json
v2regen regen ... -fpromote-state -fdrop-unreached --host-source src
v2regen regen ... --compact-code --profile=shipping -fpromote-state
```

It works in ordinary output and in every compact one, with or without packed
code. It needs a full regeneration.

| Switch | Effect |
| --- | --- |
| `-fpromote-state` | Add the promoted bodies. |
| `-fdrop-unreached` | Leave out width variants the static trace does not reach. Needs `-fpromote-state`. |
| `--host-source PATH` | A C file or folder of the port, repeatable. Variants it names stay, and so does everything they need. |
| `--promote-budget N` | Give fast bodies to at most N guest instructions. The routines that run most by a static estimate come first. |
| `--promote-list FILE` | Name routines that always (`+ PC`) or never (`- PC`) get a fast body, see [Choose the routines](#choose-the-routines). |
| `--promoted-report FILE` | Write what became of every routine to JSON, with the names of its C functions. |
| `-fpromote-check` | Mark the output for [the check](#check-a-game). Not for release builds. |

Compile every generated C file, including `promoted*_v2.c`. The bodies run in
builds without tracing, the trace recorder, semantic dispatch tracing, reverse
debugging and the watchdog. With any of those on, the same output runs its
ordinary bodies and their full diagnostics.

Any C11 compiler will do, on either byte order. Where the host is known to
keep bytes in the guest's order, halves of the accumulator and words at even
addresses take one access. `SNESRECOMP_PROMOTED_PORTABLE=1` turns that off.

### Promotion specializations

Guest `-O2` enables dispatch, leaf inlining, record reuse and loop record
analysis. Guest `-O3` also tries guarded returns. Other levels preserve
their previous behavior. Use `-fno-promote-loop-records` to measure a
single-record control, or disable an individual prerequisite to suppress
dependent passes. Use matching compiler and runtime sources and run a
full regeneration after changing levels.
Compare the ordinary path with `-fpromote-check` and measure the linked
image, including instruction cache cost and memory headroom.

* `-fpromote-dispatch` can spend unused budget on a small indexed jump
  routine with at least three selected callers. It checks the final size
  after replanning and respects explicit exclusions. For a ROM table it
  predicts the first target only if it already has an eligible promoted
  entry. The generated code reads the actual pointer and checks the
  selector, target, widths, bank, stack and observers before bypassing
  lookup. Paged builds can read both bytes of a resident lower-half
  HiROM pointer in one peek. Unavailable words keep the bank-wrapped
  bus read. A miss keeps the normal indirect transfer. A predicted
  destination can combine bounds checks across three to eight adjacent
  indexed direct-page zero stores. A miss resumes at the first store
  before changing RAM. Alternate entries and intervening operations
  break the sequence.
* `-fpromote-leaves` requests inline copies of balanced direct leaves of
  up to 64 instructions called inside loops. Copies retain guest return
  writes and any necessary unwind code. Copies can increase host code
  size without changing the guest instruction count in the report.
* The independent switch `-fpromote-returns` tries up to 12
  instructions of local arithmetic and proven RAM reads leading to RTS
  before constructing a full call. A failed guard restarts at the callee
  entry with the same guest return address. Measure this separately as
  guard misses can make hot calls more expensive.
* `-fpromote-records` groups at least three reads using a single stable
  index and DB within at most eight bytes. It uses the non-faulting ROM
  peek interface. A missing page, bank crossing, device or shadowed ROM
  uses scalar reads. With leaf inlining, a caller can reuse the snapshot
  along single-predecessor paths until the first possible invalidation.
* `-fpromote-loop-records` depends on leaves and records. The compiler
  follows the paths from a direct call back to itself. Each must preserve
  the mapping and DB and advance the same 16-bit index by exactly one
  record. Unknown accesses, another call, unequal strides or an index
  width change block the rewrite. A successful resident peek covers
  whole records in at most 32 local bytes. This amortizes the bank,
  range and residency checks without retaining pager pointers. A bank
  boundary or cache miss uses the ordinary leaf. Unchanged index guards
  in the leaf can be combined before its first effect. A failed combined
  guard runs the original leaf with its original per-block checks.

## Choose the routines

By default every routine that the planner can prove gets a fast body. That is
the simplest choice, and the largest program. In recordings of three games only
25% to 50% of the fast bodies ever ran, and the busiest 30% of the code did 91%
to 100% of the work. Where memory or an instruction cache is small, less can be
faster.

- **A budget.** `--promote-budget 20000` stops at 20,000 guest instructions. An
  instruction takes about 12 to 15 bytes as Thumb code at `-Os`. The order comes
  from the program alone: a loop counts its blocks eight times, and a routine
  runs as often as everything that calls it. The estimate is rough. The first
  30% of the code by it did 46% to 86% of the recorded work. `Weight` in the
  report has it.
- **A list.** One routine on a line, `#` starts a comment:

  ```text
  + 80C836        # always, at every width the program enters
  - 80A2A3 M0X0   # never at this width
  ```

  Routines with `+` come out of the budget first. With `--promote-budget 0` they
  are the only ones. To make a list from a real run, build with
  `-DSNESRECOMP_PROMOTED_COUNTS=8192`, play, and read `g_sr_promoted_counts`.

A routine without a fast body stays as it was, and either kind calls the other.
The report names what was left out `left_out:budget` or `left_out:list`.

## What a port can rely on

- **Hooks.** Every `hle_func`, `hle_func_if`, `hle_dispatch` and
  `hle_spc_upload` runs where it did. Calls to a routine with a hook go through
  its normal entry with every register stored, once. What the hook changed is
  read again. A hook does not keep the code around it from being promoted, and
  where an `hle_func_if` declines, the routine itself can run promoted.
- **Callbacks.** Reads of `$4210`, writes to `$2100` and the sound ports, DMA
  that gets to one of these, waits on work RAM and the game's own software
  interrupts can run callbacks of the game module. All of `CpuState` is exact
  there, the last block names the same place as before, and the registers, the
  stack and the bases are taken back and checked afterwards. The address an
  access really has decides, see [below](#registers-with-a-callback).
- **Waits.** A callback can suspend the game and run other guest code before it
  comes back. Use `cpu_yield_execution` for that, as the integration guide
  says. Without it the runtime forgets who called whom at every tick. Promoted
  code then works as well as ordinary code, which loses the same.
- **Observers.** Promoted code sends no events for its blocks, its writes to
  work RAM and its jumps. While anything subscribes to memory writes, register
  accesses or dynamic dispatch, the ordinary bodies run. In a build with
  `SNESRECOMP_BLOCK_TRACE_FULL`, which is the default, so they do for block
  events and for an `execution_checkpoint`.
- **Missing code.** Nothing new is guessed at run time. A jump to code that was
  not generated reports that, as before.

A standing subscription to dynamic dispatch, or a checkpoint in a full trace
build, therefore turns all of this off. Make them an option for debugging, and
build a release with `SNESRECOMP_BLOCK_TRACE_LATEST`.

Some diagnostics are outside this contract. The block history of a full trace
build only has the blocks of ordinary bodies. Routines that promoted code
enters itself are `(unnamed)` in a stack dump. An error event can name an
earlier block. And what runs for the sound CPU when a port access lets it catch
up, such as an audio extension, must not look at `CpuState`. It can run on
another thread as well.

## How it works

**The trace** (`internal/promote/reach.go`) follows the program from its reset
and interrupt vectors, at the register widths and with the data bank, direct
page and program bank each transfer really happens with. It knows which way
each routine returns, follows addresses the program pushes itself, one after
the other, and treats rows of `BRK` as data. Computed jumps can reach any
routine that has no direct caller, at the widths of the jump.

**The facts** (`facts.go`, `step.go`, `num.go`) are ranges and parities of the
registers, the stack depth, what the routine pushed, and what is known about
`D` and `DB`. They decide which accesses land in work RAM, which tests a block
needs and which flags anyone reads.

<a id="registers-with-a-callback"></a>
**Registers with a callback** (`host.go`). Four kinds of access can run a
callback of the game module: a read of `$4210`, a write to `$2100` or
`$2140`-`$2143`, and a write to `$420B` whose DMA gets to one of these. The
planner bounds the address of every access from what it knows about the bases
and indexes, with mirrors, carries into the next bank and both bytes of a word.

| The access | What the body does |
| --- | --- |
| Cannot get there | Nothing. Most work RAM and ROM is like that. |
| Does nothing else | Stores the machine in front of it and takes it back behind it. This is the plain `STA $2100`. |
| Might get there | Looks at the address before anything happens. On a hit the ordinary body runs the instruction, from its start. |

The last case includes indexes, pointers, `PEI`, block moves, and everything
that reads and writes in one instruction. Nothing that shows may come before
the question, so no device sees an access twice. The ordinary body has a block
boundary exactly where a promoted one can come back to it, and is otherwise the
same as without the pass.

**Pointers to objects** (`guard.go`). An index register with small offsets can
point anywhere. A store through it on some way from a block says that it holds
the address of an object in work RAM, because nobody stores to ROM. One test
at the top of the block then makes every field a plain load or store. A copy
loop can also store to bank `$7F`, so where the data bank is unknown the code
has to name low RAM or use a field of the object first.

**A body** (`emit.go`) takes the guest stack as a C pointer. One entry check
covers the widths, the stack depth of everything it calls, decimal and
emulation mode, and the bases it relies on. Code that points `S` into a buffer
uses a separate pointer with one range test per block.

**Calls.** A routine is closed if the host never has to see it run. Closed
routines call each other directly and share their stack check. If one of them
stops in the middle, the runtime rebuilds the activations it skipped and goes
on in the ordinary bodies. Other calls store what the callee needs, use the
runtime's call path and check what came back.

**Shared code** (`share.go`) becomes a function of its own where routines run
into the same blocks.

## Leaving out width variants

A variant goes if the trace enters its routine at other widths and never at
these. A second trace decides that. It follows computed jumps at every width
they seem to run with, where the one for promoted bodies ignores what looks
like misread code. Routines without any known way in stay, and so do variants
from `--observed-dispatches` and from `--host-source`.

This is the one pass that relies on the trace being complete. If the program
gets to a variant that is not there, the runtime reports the missing variant,
like any code the recompiler did not find. Before a release:

1. Run the check below and look at its `unreached` lines.
2. Play the port's recordings and compare memory, pixels and sound.
3. Treat a missing variant as a missed edge. Add an observed dispatch or a
   `--host-source`, or leave the pass off.

## Check a game

The check runs every routine from random machines, once through its ordinary
body and once through the promoted one. It plays the host wherever a callback
can run, and compares registers, flags, memory, every bus access, the cycle
count and the reported position. Its callbacks run by the address an access
has. The compiler has no say in that, so one it overlooked shows. They look at
all registers and change some, or work RAM, or the stack. During some waits the
check also clears what a port without `cpu_yield_execution` would lose.

```sh
v2regen regen ... --rdnmi-read-sites -fpromote-check
cmake -S runtime/tests/promoted -B build/promoted -DGEN_DIR="$PWD/gen" -DCMAKE_BUILD_TYPE=Release
cmake --build build/promoted -j && build/promoted/promoted_check game.sfc 64
```

It takes ordinary, compact and packed output. Add `-DHIROM=ON` or `-DDSP1=ON`
as the cartridge needs. The arguments are the trials per variant, a seed, the
number of jobs and one case to repeat.

Every case ends in one way, and the last line counts them.

| Ending | Meaning |
| --- | --- |
| `equal` | The two runs agree in everything. |
| `failed` | They differ. This is a bug. |
| `no_decode`, `lost_bank`, `lost_callers`, `endless_jumps` | They differ, and the ordinary run had done what no program does. It went to code nobody generated, returned with a bank no program has, looked for callers a tick had cleared, or jumped on until the runtime stopped it. |
| `elsewhere`, `too_many_blocks`, `too_long`, `at_hook` | The ordinary run did not come back to its caller, so nothing was compared. |

Only `equal` says something about a promoted body, and only if one ran. So
those cases are counted once more. In `whole` the body of the routine ran to
its end. In `handed_back` it ran and gave a block back. In `only_below` its
entry check refused, and others ran in the routines it calls. In
`no_fast_code` nothing promoted ran, and the case shows nothing.

A line `unreached $X from $Y` says that an ordinary run got from code the trace
enters into a variant that it does not. Either the trace missed an edge, or
random data made one up: an index past the end of a jump table, or data that
decodes as code.

| Variable | Effect |
| --- | --- |
| `PROMOTED_CHECK_REPORT=file` | The same counts for every variant. |
| `PROMOTED_CHECK_COVERAGE=file` | For every block of a promoted body, the equal cases in which it ran to its end, and how often it went back and why. A path has been tested if its blocks are in there. |
| `PROMOTED_CHECK_PATHS=file`, `PROMOTED_CHECK_PATHS_REPORT=file` | Paths through the program, one on each line: a label, then blocks as `PC/widths`, where widths is a hexadecimal digit with bit 2M+X for each that counts. The report says in how many equal cases fast code ran all blocks of a path to their end. |
| `PROMOTED_CHECK_RAM=file` | Images of work RAM from the running game, 128 KiB each. Half of the machines start from one. Routines find lists and objects there that random memory never has. |
| `SR_CHECK_CALLBACK=read` | Callbacks look and change nothing. |
| `SR_CHECK_OBSERVE=name` | Subscribe to `writes`, `registers`, `dispatch`, `blocks`, `checkpoint` or `others`, and compare what is sent. Configure with `-DBLOCK_TRACE=FULL` for `blocks` and `checkpoint`, which other builds do not have. |

A routine whose cases all end in `too_many_blocks` needs more time than a case
gets. Run it again with `PROMOTED_CHECK_ONLY=pc,pc` and a higher
`PROMOTED_CHECK_TICKS`. To cut a long
failing case short, save the machine where the ordinary run enters a routine
with `PROMOTED_CHECK_SAVE=pc:file` and start from it with
`PROMOTED_CHECK_LOAD=file`. `SR_CHECK_TRACE` prints both runs of one case, and
`PROMOTED_CHECK_BLOCKS=1` every block of them.

The check does not replace a recording. It has no port, no timing and no
hardware behind the bus. A comparison of real runs found a bug that an earlier
form of the check had missed.

The Go tests run the same check without a game:

| Test | What it has |
| --- | --- |
| `TestPromotedCheck` | A small program with everything the pass treats in a way of its own. |
| `TestPromotedHostRegisters` | Every way to address memory, at every register with a callback. It asks that the plain ones stay promoted, and that each of the others gives way for the right reason. |
| `TestPromotedCodeAroundReplacements` | A routine whose callee is replaced by the port, always or at times. The replacement shows and changes registers and calls back into guest code. |
| `TestPromotedObservers` | One subscription at a time. |
| `TestPromotedRandomPrograms` | A generated program. |

The runtime has the other half. `promoted_host_test.c` asks the bus for every
address in 13 banks whether it runs a callback, and tries random DMA and block
moves. To try more random programs:

```sh
PROMOTED_RANDOM="100 50 packed" go test ./internal/regen -run TestPromotedRandomPrograms -v -timeout 2h
```

That takes programs 100 to 149, in `ordinary`, `compact` or `packed` output.

## Hints for platforms

The generated C favors no target. A layer for one platform can use what the
recompiler knows about the code.

- **Rarely used code.** A routine with a promoted body has a short entry, and
  its ordinary body is a function of its own named `..._ordinary`. It carries
  `SR_PROMOTED_ORDINARY`, by default `noinline` and `cold` for GCC and Clang.
  Define it to place those bodies elsewhere. They keep the signature of every
  generated routine, so a layer that loads code on demand can do that too.
- **Placement.** `SR_PROMOTED_CODE(name)` stands in front of every promoted
  body, and `SNESRECOMP_HOT_CODE(name)` in front of the runtime functions they
  use most.
- **The program report.** `--program-report` has what a platform needs to arrange
  a game: what runs when and how often, what calls what, and the names of fast
  bodies and their fallbacks. See [PROGRAM_REPORT.md](PROGRAM_REPORT.md).
- **The promoted report.** For every routine `--promoted-report` gives its PC and
  widths, `Function` for callers, `Fast` and `Ordinary`, whether it is left
  out, whether it is `Open` to the host and why, its size, its callers and what
  it calls directly. `Blocks` lists its blocks with what can follow each and why
  one stays ordinary, under the keys that the check and the markers
  `SR_PROMOTED_BLOCK` and `SR_PROMOTED_BACK` use.
- **Real use.** Build with `-DSNESRECOMP_PROMOTED_COUNTS=8192` and read
  `g_sr_promoted_counts` to see which bodies a run uses and how often.

On a Nintendo DS with 4 MiB, one rule was enough to fit ActRaiser. Promoted
bodies and entries stay in memory. Every `..._ordinary` body is paged.

## Results

Five games on the Nintendo DS layer, 16 December 2026, one run each in a
cycle-counting emulator. *Recovered* is how much of the time that a port's
hand-written replacements save the compiler now saves without them.

| Game | Decoded | Hand-written | Promoted | Recovered |
| --- | ---: | ---: | ---: | ---: |
| ActRaiser, recording with Fillmore | 10.33 ms | 8.66 ms | 7.10 ms | 193% |
| Donkey Kong Country 3, boot and attract, needs 32 MiB | 38.59 ms | 28.54 ms | 29.60 ms | 90% |
| F-Zero, race | 18.28 ms | 14.16 ms | 12.06 ms | 151% |
| Power Rangers, level 1 | 16.60 ms | 16.71 ms | 8.27 ms | no score |
| Super Mario Kart, race | 20.74 ms | 14.42 ms | 15.48 ms | 83% |

The times are modeled ARM9 work for one update of the game. In Power Rangers the
replacements save nothing that could be recovered. Both flags are on in the
promoted builds, and work RAM was the same as in the decoded game at every
recorded boundary.

These historical runs predate the preset change. The automatic Mario Kart
and ActRaiser builds also used DS placement from `fit`. Their scores include
that effect. F-Zero recovered 28.6% over its whole recording including startup.
The race window excludes the upload. The measurements do not establish
complete path coverage or audio identity. Recheck a port with its own hooks,
placement, recorded inputs and available picture and sound references.

## Limits

- A call whose return address starts another configured function keeps its
  block in the ordinary body. 156 blocks of ActRaiser end that way, where a
  hook sits in the middle of a routine.
- `MVN` and `MVP` with 8-bit indexes, `XCE` in the middle of a routine and a
  stack frame made with `TSC`, `SBC` and `TCS` keep their blocks there too.
- Where several routines are possible behind a call, the widths it returns with
  can be a guess. The ordinary body takes over when it is wrong. The same goes
  for what the entry of a routine asks of the data bank and the direct page.
- The check has not run on a big-endian machine yet. The C for one has, by way
  of `SNESRECOMP_PROMOTED_PORTABLE=1`. Run it there before a release.

## Paths not taken

- **An executor for rarely used code.** Compact records for the ordinary bodies
  saved most of their memory on a DS. It is an answer for one small target, and
  it would have to be kept out of every other. The work is on the local branch
  `cold-merge`. Paging the ordinary bodies does the same job without it.
- **One body per routine.** Folding the ordinary body into the promoted one
  would halve the code again. It needs a way to enter the middle of a body
  with the registers in locals, for every block where something can stop.
- **Merging blocks that several variants share.** Identical blocks are 17 to
  22% of the ordinary code. Leaving out the variants saves more.
- **A profile inside the compiler.** Output would depend on recordings. A port
  can turn its own profile into a list instead.
- **A merging pass after promotion.** The sharing passes run on ordinary code
  only. Equal blocks worth a call were 12% of the fast code in ActRaiser, 11% in
  Power Rangers and 5% in F-Zero, as Thumb code. Each use would cost a call.
- **Calls that continue in another function.** The first limit above could go
  if the ordinary body had a way to be entered behind such a call.

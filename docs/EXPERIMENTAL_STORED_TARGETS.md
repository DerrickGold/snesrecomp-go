# Experimental cold-entry discovery

`--experimental-stored-targets` adds candidate entry discovery to regeneration.
It is useful when bringing up a new game whose indirect callbacks are not yet
fully configured. It is experimental and does not guarantee a playable result.

Use a copy of the game's configuration and a separate output directory:

```sh
v2regen regen --rom game.sfc --cfg-dir copied-recomp \
  --out-dir isolated-gen --funcs-out copied-recomp/funcs.h \
  --experimental-stored-targets --allow-stubs
```

Ordinary regeneration does not enable these passes. The flag does not rewrite
the authored configuration. Keep HLE, data boundaries and body overrides until
independent evidence supports changing them.

## Interpreting candidates

The inventory can find stack continuations, stored handler pointers, setter
arguments, ROM callback tables and conditional command operands. These are open
address references, not proof that a gameplay path reaches them. A matching
field offset does not establish its data bank, record identity, writer order
or lifetime. A word on the stack can also be data rather than a return address.

With `--experimental-stored-targets`, the decoder looks for a return word
pushed by `PEA` or `PER` up to 16 instructions before `JMP (addr)` or
`JMP (addr,X)`. This straight-line scan stops at other control transfers,
stack pointer changes and direct stack stores that overlap the word. An
indexed store with an unknown address can still overwrite it. Check the
candidate before removing a manual entry. The separate
`--experimental-pushed-tables` switch does not enable this scan.

Generated calls retain native memory and stack operations and select M/X from
live CPU state. Do not copy speculative candidates into a closed dispatch table
or treat them as proven analysis-database facts. The
[analysis guide](ANALYSIS_USAGE.md) explains command walks, conditional evidence
and configuration comparisons; the [configuration reference](CFG_FORMAT.md)
describes explicit dispatch declarations.

New candidates can expose large direct-call closures. With this flag and
`--allow-stubs`, an instruction-budget overflow can produce a named hard
diagnostic stub in the report. `--allow-stubs` permits generation to finish;
it does not provide an interpreter fallback or make that body executable.
Treat any executed missing-body diagnostic as a failed bring-up check.

## Pushed tables, callback records and command bytes

`v2regen regen` offers three independent, experimental discovery switches.
They run before ordinary and compact emission. They are off at every
optimization level. Use the complete bank configuration and a separate
output directory.

```sh
mkdir -p build
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir build/discovery \
  --experimental-pushed-tables --experimental-callback-records \
  --experimental-command-streams --indirect-target-report build/roots.json
```

- `--experimental-pushed-tables` joins a constant address and bank written
  to a direct-page pointer with the masked, scaled index used by a reader.
  The reader pushes a word for RTS, or a bank followed by a word for RTL.
  Discovery follows the selected record stride and accounts for the return
  increment. A guard stops the scan at an invalid record, a mapping boundary,
  known code or the selector limit. These switches only find targets.
  [Constant-stack jump cycles](PROJECT_INTEGRATION.md#constant-stack-jump-cycles)
  work independently of discovery.
- `--experimental-callback-records` connects decoded RTL readers to
  address/bank writes, including absolute indexed stores, staging copies
  and fixed-stride ROM records. It uses the widths at the consuming RTL.
  Matching field offsets across routines is a hypothesis about their
  direct pages, data banks and object layouts. It cannot establish aliasing.
- `--experimental-command-streams` looks for byte selectors, cursor
  updates, inline code and handler-installed callback addresses. It includes
  pushed tables fed directly by an indexed stream. Enable
  `--experimental-pushed-tables` to cover other selectors too. The walker
  follows known advances from literal or table-derived cursors, including
  nested stream changes. It can recognize inline returns, saved cursors,
  stacked calls and field writes. Unresolved cursor changes end that path.
  There is also a speculative scan within identified stream banks. It
  requires additional evidence such as a decoded return to the end of a
  snippet. This can still find an operand that resembles a command.

Each round adds candidate entries to the normal decode worklist. An entry
can expose a writer or dispatcher in another bank on the next round.
Configured widths and overrides take precedence. A destination bank needs
a configuration file even if it contains only a bank declaration.
New entries are open candidates. They cannot authorize pruning a different
target, replacing an indirect call with a direct call, or assuming a
complete command grammar.

### Reviewing the inventory

`--indirect-target-report FILE` writes versioned JSON with the ROM SHA-256,
a sorted `candidates` array and `unknown` diagnostics for unresolved stream
advances. Each row includes a hexadecimal `target`, `site` (consumer),
`source` (record or writer), numeric `m` and `x`, a `kind` and a `status`.
Repeated destinations can have several witnesses. Count unique
`(target, m, x)` tuples for coverage. A `requested` row was submitted to
discovery and may already be reachable by another edge. Check the emitted
registry and any traps separately. Other statuses identify authored entries,
filters, blocked regions, unconfigured banks and unmapped addresses.

For a smaller inventory, repeat `--indirect-source-range BB:AAAA-BB:AAAA`
to restrict the **sources** of newly requested entries to inclusive ranges.
Excluded records remain visible as `filtered`. Normal direct edges and
configured entries remain active. A range can omit needed callbacks.
Use [width demand](ANALYSIS_USAGE.md) separately to experiment with a
smaller transitive closure. Verify the linked size, alternate commands,
interrupts, restarts and missing-width diagnostics before adopting either
setting.

## Threaded code

`--experimental-threaded-targets` is a separate opt-in for shapes whose
targets live in immediates, in script data or in tables:

- **A routine passed in a register.** A helper stores X or Y in a RAM slot,
  points X at the slot and executes `JSR ($0000,X)`. Each caller's
  `LDX #routine` before its call to the helper becomes a root in the helper's
  bank.
- **A direct-threaded interpreter.** Handlers end by advancing a script pointer
  in X and executing `JMP ($0000,X)`, so handler addresses are 16-bit words in
  script data. A word is taken as a handler only when its address decodes, in
  the widths the interpreter dispatches in, to a body that itself reaches a
  threaded pointer read without `BRK`, `COP`, `WDM` or `STP`. Scripts are found
  where a constant is passed to a helper that dispatches on it, and by shape:
  three handler words at most four operand bytes apart.
- **Tables a constant names.** An indexed load's table base (`LDY $8A79,X`) or
  a 16-bit immediate (`LDX #$83A7`) in a bank with indexed indirect calls is
  read as words. A word is a routine when it decodes cleanly, ends, and every
  direct call in it lands on an entry already known; a word pointing at
  another list that begins with a routine is followed, two levels deep. The
  first word that is neither ends the table.
- **Dispatches whose index can be traced.** For every `JSR (k,X)` and
  `JMP (k,X)` the generator traces X backwards through the function into an
  expression over constants, ROM reads, RAM variables and the registers on
  entry, and evaluates it where it can:
  - on a script, starting where the scan above accepted one, with X at the
    script. Each handler says how far it advances X before its own dispatch, so
    the walk skips operands exactly and reaches handlers that end with a plain
    return, and scripts or lists named by an operand
    (`LDX $0002,X` / `JMP ($0000,X)`);
  - from constants and ROM tables alone (`LDY $8A79,X` / `LDX $0000,Y` /
    `JSR ($0000,X)`). An index the trace cannot follow selects every entry of
    the table;
  - from the 16-bit constants direct callers load before calling the function
    (`LDX #list` / `JSR helper`), or 16-bit ROM record pointers callers load
    into X from a WRAM slot;
  - from a RAM variable another function sets from a table or a constant
    (`LDA $855F,X` / `STA $1EFE` ... `LDX $1EFE` / `JSR ($0002,X)`), including
    `JMP (variable)`. Direct-page cells are left out, because every routine
    reuses them;
  - from a field of an object: one routine stores a ROM pointer with
    `STY $00,X`, another reads it back with `LDA $00,X` and dispatches through
    it. A field is its offset from whatever register points at the object,
    kept per bank; the same holds for an indexed RAM array (`$0FD6,X`).

  A register stepped by a loop (`PHX` / `JSR ($0000,X)` / `PLX` / `INX` / `INX`
  / `BRA`) takes each element of a list, up to the first word that is not a ROM
  address. The walk continues into every routine it lands on, entered with X at
  the pointer the dispatch read through (and Y too after `TYX`), and carries
  along the variables earlier steps stored. A handler that leaves the next
  script position in a field (`TYA` / `ADC #$0006` / `STA $04,X` / `RTS`) is
  followed through that field: whoever reads a variable or field that gained a
  value is evaluated again, until nothing changes. A record selector can call
  a guard with `JSR (offset,X)`, advance X with `INX`, branch back on carry,
  and publish a ROM word from the selected record into a WRAM slot. The walk
  follows this form while it can verify each guard's carry outcomes and that
  the guard leaves X, DB, widths and the stack alone.

  **Threshold-selected records.** At a script position already reached by
  the walk, the decoder works backward from an unresolved `JMP ($0000,X)`.
  It follows the load defining X through the Y index calculation to a
  16-bit `CMP (dp),Y` / `INY` / `INY` / `BCC` loop. The handler must save
  the incoming X and load the threshold pointer from that same script
  record into a separate direct-page word. Y starts at zero. On exit Y
  has already advanced by two and carry is set. For a binary `ADC` of
  the saved X followed by `TAY` / `LDX displacement,Y`, the pointer for
  zero-based comparison `i` is at `X_entry + 2*(i+1) + 1 + displacement`.

  The walk tries each record only when strictly descending unsigned ROM
  words reach zero within 32 comparisons. It reads the handler word from
  each referenced record. Duplicate pointers are allowed. A missing word,
  bank wrap, overlapping data, crossed data boundary or invalid handler
  discards the whole candidate list. A threshold array may lie entirely
  inside a declared data region. The normal trace still runs. These
  candidates never authorize direct links or pruning. The live jump
  remains open because the actual data bank, arithmetic mode and RAM
  state can differ from the assumed script layout.

  X and Y survive a direct call when the called routine returns them as it got
  them, untouched or saved and restored; otherwise a call ends the trace.

For the script scan, arbitrary data often decodes to something that returns, so
a plain return is not accepted as evidence there; return-ended handlers are
found only by the walk, where the script position already says a handler is
next. Widening the table scan (operand gaps, deeper chains, ambiguous words
taken both ways) was tried and multiplied the result five to twenty times with
mostly false roots. `data_region` boundaries stop the scans and the walk.

Outside the specific loop checks above, the walk tracks values without
modeling all control flow inside a handler. Results of calls, arithmetic
beyond adding and masking, and stores through pointers can still require
a run-time dispatch census. Variables and fields are collected from the
whole program without regard to when each store runs or which object a field
belongs to, so a dispatch through one can root a routine that is never selected
there. Only ROM pointers are kept for fields, and a routine reached through a
ROM pointer reads its operands through that register, never fields. The result
is an open inventory with the same standing as the candidates above. The
generator warns when the walk meets one of its limits.

Each function is traced on its own, and each candidate handler address is
probed on its own, so both use `--jobs` goroutines; the walk that evaluates the
traces is one worklist and runs on a single goroutine. Graphs are put in
address order first, so the result does not depend on the job count. Answers
that depend only on the ROM (is this address a handler, does this routine
return X unchanged) are kept from one discovery round to the next.

The generator prints how many sites fall in each class (`rom_table`,
`ram_variable`, `entry_operand`, `entry_register`, `constant`, `unknown`). Set
`SNESRECOMP_INDEX_PROVENANCE=path` to write one line per site with the traced
expression; `unknown` sites and those behind a `ram_variable` nobody sets from
a constant are where to look for the next missing rule.

## Checking a new port

Keep a known baseline and compare startup, interrupts, CPU state, WRAM/SRAM
and ordered dispatch events. A matching final framebuffer alone cannot establish
correct control flow. Test save/load and continuation behavior separately, and
use redistributable synthetic ROMs for isolated instruction/stack contracts.

See [project integration](PROJECT_INTEGRATION.md) for frame scheduling and the
game/runner boundary. Measure performance after generation and compilation have
finished, with warm-up and repeated comparisons under the same workload.

## Threaded continuations

Some programs advance X through a ROM list of handler addresses. Each handler
ends with an indexed indirect jump to the next operation. To try joining
these handlers, use a full regeneration with the `shipping` compact profile
and the following switches together.

```sh
--compact-code --experimental-threaded-targets --experimental-threaded-continuations
```

Build the runtime and generated code with `SNESRECOMP_COMPACT_SHIPPING=1`
and `SNESRECOMP_MINIMAL_ACTIVATION_STACK=1`. Turn off tracing and recording.
The ordinary dispatch path remains available for observers, unpaired jumps,
a changed stack, mismatched widths and unknown targets.

The additional walk runs after variant pruning. It records the source handler,
list position, jump site, next index and destination, including the decoded
register widths. A register saved around a branch can suggest a link when
every incoming path reaches the same matching push. The prediction never
replaces stack operations or a memory read. Stores may change the saved word.

The same analysis covers a 16-bit X saved with `PHX` before an open
`JSR (abs,X)` and restored by an immediate `PLX`. The restore must have
one incoming edge, the normal return with unchanged widths. For example,
a handler may call a routine through a pointer in its operand, restore X,
advance by four bytes and jump through the next word. The live pointer read and the guest stack bytes remain authoritative.
A callback can change the saved X on the stack and select a different
destination at runtime. No prediction adds entry points or removes fallback code.

### Indexed callbacks and early returns

When the semantic `callbacks` pass is enabled, both packed and native
blocks can lower the short sequence that saves X, loads the operand and
sets the next cursor. The pull and increments after a call use the live
stack and the actual return widths. The compiler can reuse the resolved
entry on the first dispatch when a fresh paired driver owns the call.

The ROM walk records calls separately from jumps. A call still creates
a guest return word. For an ordinary unhooked child the compiler looks for
up to five conditional checks that can return through a plain short RTS.
The generated guard checks the exact live target, bank, widths, stack,
observers and WRAM accesses. It defers up to four stores. An overlapping
read or a store that would change the return word declines the shortcut.
A miss runs the ordinary child with the existing stack image and the same
target read. This needs the shipping fast bus at level 2, fast WRAM calls,
minimal entry diagnostics and latest-block tracking.

Separately, an entry reached at multiple script positions may evaluate a
bounded local decision graph. A writing block checks every address before
its first store. A read-only block can restore its private CPU state on a
late address miss. Both resume at the first unfinished block. Earlier stores
are never replayed. With DSP-1 projection lowering enabled, compatible
16-bit result blocks can keep scalar work local between device reads.
The real CPU is synchronized at every read. Polling and register order stay
intact. Only the DSP-1 part requires that device.

An existing conditional HLE hook keeps its predicate and body. An ordinary
tail request to the same paired driver can reuse the installed return
context when its serial, stack, inherited state and ownership match.

An open jump table can have known local destinations as well as guarded
links to other handlers. These share a single target read. When the jump
has local branches, return handling and exact local branches take priority.
Explicit closed tables retain their existing dispatch semantics.

Only existing generated entries can join. The planner counts repeated
steps over one or two words, so a callback operand can be skipped when
ranking continuations. A tie favors the one-word step. After grouping up to eight handlers, a second
pass may join groups along a contiguous chain of ROM positions. The final
limits are 16 handlers, 96 blocks and three guards per site. A group shares one
generated function with distinct labels for its handlers. It retains packed
runs and native blocks. Each jump reads the live pointer once. A matching
bank, address, register widths and paired return owner allow a direct branch.
A miss dispatches the already-read target without replaying any work.

The generator reports the number of ROM links, selected handlers, candidate
return sites and guarded edges. These are static counts. Compare runtime and linked size with the same
input, build settings and HLE declarations on both sides. A game replacement
can bypass the very handlers being measured. Keep the original dispatch
inventory and test unexpected list entries as well as common ones.

### Script calls

Generated code and port-owned C loops can try a group of handlers before
entering the usual indexed call dispatcher. Both options require a full
`v2regen regen` run with `--compact-code --profile shipping` and work
independently of the threaded discovery and continuation flags. See the
runtime and memory prerequisites below before enabling either option.

#### Automatic discovery

Use `--experimental-script-calls auto` without a script configuration file.
No C replacement, game-specific call site list or hook contract is needed.
The generator includes `script_calls.h` in `compact_v2.c` for ordinary
generated callers. A port with an existing C loop can instead define
`SNESRECOMP_SCRIPT_OWNER_EXTERNAL=1` when compiling `compact_v2.c` and
include the header once beside that loop. The same selector and fallback
serve both native and packed callers.

Discovery emits C with the same calling convention as the explicit plan.
Neither mode chooses a target instruction set or a memory section. Keep
the compiler version, optimization flags, section attributes, linker
script, hook registration and packed/native selection fixed when comparing
the two. A change in machine code size or elapsed time with identical
generated sources measures a build or runtime change. Record that separately.
The hook permissions themselves matter too. Giving a configured plan the
right to bypass a hook changes how much work the generated program must do.

The pass looks for wide `JSR ($0000,X)` operations in the final lowered
graph, checks their decoding against the image, and ranks existing public
entries by evidence such as a literal cursor, an indexed table or a
handler reading the next record. It considers both byte alignments. The
search is bounded to 16 candidate heads and 256 initial cursor positions
per eligible bank. The selected bank maximizes eligible sites, then
compiled heads, then prefers the lower bank number. These are static
counts. No replay or per-game list supplies the ranking.

Selection runs once after width pruning. The final packed and native
emitters consult the same set of full 24-bit call sites. A call with
the same low address in a different bank keeps ordinary indexed dispatch.
Automatic specialization of conditional hook returns is limited to wide,
source-aware wrappers in the selected bank. Independently proven threaded
calls keep their existing handling.

A prediction never grants permission to enter a handler. A compiled
path checks the live bank, call site, cursor, execution mode and runtime
state. Unknown transfers retain ordinary dispatch. Existing conditional C
hooks keep their public wrapper, including its predicate and guest fallback.
The guest instructions behind a hook can suggest continuation addresses
and positions in an immutable list. The compiler builds each continuation
against the actual hook registry. It recomputes operand proofs across both
ordinary edges and these candidate positions. A handler that depends on
a folded cursor checks the live X against the exact set on reentry. Gaps
in the set and hash collisions resume the new destination with all hook
effects intact. Open internal edges invalidate the cursor proof.

The initial public root can reuse admission only immediately after the
unobserved return push. A predicate consumes that proof, even if it
declines. For an indexed child followed by a restored X and an indexed
tail, the continuation uses the word actually pulled from the stack.
Unrecognized positions still perform the original bank-wrapped read.
A wrapper can transfer control back to a verified public entry only on
a fresh, matching tail with unchanged execution and return state. The
selector reloads live values at that point. It never infers permission
to skip the hook or assume it performs a simple return.

When the compiler owns the complete wide wrapper, it can split the decoded
arm into a shared C function. A prepared caller enters the same activation,
calls the predicate once, then calls the hook or continues in that decoded
arm. A rejection preserves the predicate's writes, even changes to S or
the host return hint. Both arms use the original entry context. This
requires an unnamed zero-offset entry, an exact final wide registry row
and a matching function pointer. A mismatched hint retains public dispatch.
A port does not need to declare a hook pure or provide an additional file.

Run the host comparison from the compiler root with CMake, CTest and a
C/C++ toolchain available.

```sh
go test -v ./cmd/v2regen -run '^TestAutomaticScriptCLI$/^linked-hooks$' -count=1
```

It executes the same hook fixture with native and packed lowering, both
with ordinary dispatch and with prepared entries. All four use the same
host compilation policy and the generated C owns the script adapter.
The test checks behavior. It does not estimate target frame time.

`script_calls.json` reports eligible sites and candidates by bank, the
chosen bank, exact call PCs in `selected_sites`, compiled entries, public
hook entries, nested entries and admitted cursor count. These are distinct quantities. A bank can have
candidate entries and zero safe paths. With no usable bank the generated
adapter declines every attempt before changing state. Full regeneration
without discovery removes the previous discovery report.

#### Explicit contract

Use `--experimental-script-calls calls.txt` to restrict the search or
certify additional hook behavior. Include the generated `script_calls.h`
in one port translation unit. Full regeneration without either option
removes the generated header. To read a file literally named `auto`, pass
`./auto`.

The contract covers one bank. Use hexadecimal guest addresses, whitespace
between values and `#` for comments. For example, the following file names
two call sites and three possible first handlers.

```text
bank 02
sites 9120 9132
heads A540 A560 A590
transparent MoveCounter ProjectPoint
leaves DrawMark
return-leaves EmitPixel
dsp1
```

- `sites` names the PCs of ordinary `JSR ($0000,X)` instructions.
  `heads` names handler entry PCs. The generator looks for ROM words
  pointing to those handlers. The live cursor selects a candidate on
  entry. Some known cursor positions use a constant target or operand
  taken directly from the build ROM. The port must guarantee that these
  ROM words remain immutable, map to the same bytes at runtime and have
  no read side effects. A restored cursor can select a different word.
  Only surviving public 16-bit variants can start a handler.
- `transparent` is optional. Each name certifies that a source-aware
  conditional HLE function always implements guest semantics on its
  admitted domain. The compiler may run the corresponding decoded
  instructions without invoking the predicate or function. Leave out
  hooks that patch behavior, produce extra effects or support debugging.
  The `source` qualifier by itself grants no such permission.
- `leaves` optionally names source-aware conditional hooks to invoke
  through the runtime with the actual child frame and predicate.
  A function cannot be both a leaf and transparent. Other hook boundaries
  retain ordinary dispatch.
- `return-leaves` is a stronger opt-in for pure admission predicates
  and terminal hooks. Each successful body must consume exactly one short
  return, preserve PB, DB, native 16-bit mode, binary arithmetic, the
  zero direct page, RAM binding, host return validity and activation
  depth, and return
  `RECOMP_RETURN_NORMAL`. No tail calls, reentry, observer changes or
  unwinds are permitted. A rejected predicate falls back before effects.
  A violated return contract after committing effects is fatal.
- `dsp1` optionally enables recognition of supported DSP-1 projection
  sequences. The compiler can group a command and three input words,
  or a ready status and three output words, when it proves the
  intervening operations only touch local state. WRAM accesses retain
  guest order, including partially overlapping words.
  The runtime checks the actual firmware position and observers first.
  Use it only for a matching cartridge and runtime.

#### Integration and runtime requirements

The generated header defines one externally linked entry point. Use
the automatic inclusion or a single external owner as described above.
The compiler automatically tries the entry point at eligible wide
`JSR ($0000,X)` sites in native code, at packed run boundaries and inside
shared callback loops. Other sites and widths keep their usual path.
A declined call still uses the applicable indexed dispatch and short-return
checks. Generated callers handle their own activation bookkeeping.

For a loop implemented in a C hook, call
`sr_try_script_call(cpu, entry_s, jsr)` **before** pushing the return word
or entering a call scope. Pass the caller's original entry stack pointer
and the full 24-bit PC of the indexed JSR. A result of `-2` declines before
guest effects, so run the original call. A result of `-1` completes the
ordinary short call. Propagate any nonnegative return through the caller's
usual wrapper. A later miss resumes the live target with the existing frame.
Replaying the original call at that point would duplicate effects.

A C owner can optionally use `SrScriptBatch batch = {0}` with
`sr_try_script_batch(cpu, entry_s, jsr, &batch)` instead. The status
codes are identical. Keep the batch on the stack for one owner activation.
Between consecutive calls, change only A, X, Y, arithmetic flags and WRAM.
Reset `batch.owner = NULL` before any other operation, including another
callback, an interrupt boundary or a change of CPU, bank, width, stack,
observer or mapping. Opaque dispatch and declined roots invalidate the
batch. Generated packed and native callers still use independent admission.

A dense handler ID or precomputed table lookup only becomes usable after
the live cursor matches. The same check applies when a nested handler
restores the cursor from a stack word that the child could have changed.
Constant threshold scans keep the ordinary loop for a different pointer or
starting index. The compiler needs no replay data for these decisions.

The planner walks decoded control flow to propose continuations. A separate
proof starts at the generated entry guards. At a join, one unknown incoming
index is enough to retain the dynamic lookup. Loads folded to constants
must agree under both possible data-bank mappings. The compiler may omit
a cached status write only when a later operation overwrites those bits on
every accepted path. The live flags used by branches remain independent.

A port may define `SR_SCRIPT_ATTRIBUTES` before including the generated
header to choose compiler attributes for the two handler functions.
`SNESRECOMP_HOT_SCRIPT_CALLS=1` is a separate placement option for runtime
builds. Set it consistently when compiling `cpu_state.c` and the DSP-1
implementation. It applies the platform hot-dispatch attribute to script
admission and the grouped response in place of the scalar DSP-1 read.

Hold the runtime settings, fast-memory allocations and compiler flags fixed
across comparisons. Neither script mode requires a per-file placement change.

Automatic discovery uses the same generated adapter for packed and native
callers. A bounded lookup validates each full call address and cursor.
When enough handlers share a wide bank, public calls and their possible
continuations can use a common index into the final dispatch table. A hint
must match the entire live PC, row bounds and wide registry slot. The
ordinary entry wrapper still owns its predicate, activation and fallback.
After a clean return to a generated continuation, the adapter reloads
guest state and checks the live cursor before reusing any folded operand.
A miss uses normal dispatch at the live destination. No callback is retried.

The port must certify balanced paired short calls and ordinary callee
returns, immutable script words, and a stack window disjoint from guest
data writes. Reserve at least 32 bytes in low WRAM. Use native mode with
16-bit accumulator and index registers, binary arithmetic and direct page
zero. PB must name the configured bank and DB its low-WRAM mirror.
Check every data-dependent access against the port's memory and device
contracts. The generated code can keep CPU state in locals between calls.

The runtime requires unobserved WRAM, no active debugger, fast bus level
2, fast WRAM calls, minimal activation stack and entry diagnostics, and
latest-block tracking. Disable ROM shadowing, trace recording, semantic
dispatch tracing and watchdog instrumentation. See the admission tests
in [cpu_state.c](../runtime/src/core/cpu_state.c) and the return contract
in [script.h](../runtime/include/snesrecomp/game/script.h).

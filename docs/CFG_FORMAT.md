# Bank configuration format

`v2regen` reads `bankNN.cfg` files from the directory passed with `--cfg-dir`.
`NN` is hexadecimal and must agree with the file's `bank = NN` declaration.
Blank lines and text after `#` are ignored. Numeric addresses are hexadecimal
unless a directive explicitly describes a decimal count.

Use CPU addresses in both LoROM and HiROM configurations. For example,
`bankc0.cfg` with `bank = C0` can name `func Example 0100 entry_mx:1,1`
when `$C0:0100` maps to HiROM code. Do not subtract a file header or
collapse mirrored program banks in the configuration. The loader handles
copier headers and the decoder maps each access.

## Minimal bank

```text
bank = 00
auto_vectors

func ResetHandler 8000 entry_mx:1,1
func NmiHandler   8520
func IrqHandler   8525
```

Each configured bank needs at least one reachable entry point unless entries
will be promoted into it from cross-bank discovery.

## Directives

### `bank = NN`

Declares the 8-bit logical bank. Required once per file.

### `includes = header1.h header2.h`

Adds project headers to the generated bank translation unit. Use this for C
declarations required by HLE hooks or project-specific helpers.

### `auto_vectors`

Seeds entries from the SNES vector table for the configured bank where
applicable. Reset is seeded at its architectural M1/X1 state. Native NMI and
IRQ preserve the interrupted status widths, so all four M/X variants are
seeded and registered for live-state dispatch. An explicit `func` at a vector
PC replaces the automatic variants when a project has proved a narrower
interrupt-state invariant.

### `auto_rtl_tables`

Opt in per bank to discover loops that dispatch through packed three-byte
records (bank, low address, high address). The decoder checks both indexed
loads, the null test, the synthetic return frame and the return path that
increments X by three. It scans up to 256 aligned records, skipping empty
separators because the initial X is unknown. It stops at mapping boundaries,
invalid records and declared data targets.

The same directive also recognizes a separate form where an 8-bit selector
is doubled, added to the original byte with carry clear, then transferred
to X. For this form, only decoded adjacent `LDA #byte` and `JSL` callers
provide candidates. The compiler evaluates the 8-bit binary arithmetic,
reads just the selected word and bank, and validates the decrement and
return sequence. It never infers intervening records or an array length.
Variable selectors and decimal-mode arithmetic still use the original
instructions and may need additional declared entries.

The resulting entries are candidates for decoding. The original stack writes,
RTL and runtime dispatch remain intact. Handlers use the M/X widths at RTL.
The continuation admits all four return widths. Explicit `func` declarations
take precedence. Declare other targets explicitly when the table is larger
or constructed at runtime.

### `auto_rtl_fields`

Use this in the bank containing an RTL dispatcher that reads a three-byte
callback from an indexed direct-page field. The compiler looks across
decoded banks for all three parts of the protocol.

- A writer stores a literal 16-bit X or Y and an 8-bit bank in adjacent slots.
- A pair of overlapping word copies moves those bytes into the field.
- A dispatcher loads the indexed word and bank, tests for a null word, and
  pushes the return address and decremented handler address before RTL.

Only a matched field also admits literal updates written directly to that
field. Both stores must use the same addressing mode and index register.
Enable `auto_rtl_fields` in any additional producer bank that uses
absolute indexed stores to the same fields. In those banks only, a pair
of absolute X or Y stores at the same numeric offsets as the
direct-page field can suggest a callback, even though the index and bank
at runtime may identify a different object.

Another three-byte field accessed with long,X addressing qualifies
when its reader uses the same bank scratch and branches on a nonzero word
to the exact same decoded address store before RTL. An individual long,X
writer must store a word and bank at the matching full 24-bit offsets.

Opted-in producer banks can also initialize two adjacent triples with
absolute,X stores. The decoded path must write the primary direct-page
callback first, then both bank bytes, then the two address words in the
same order. Both corresponding long,X readers must use adjacent triples
in one bank and join the same dispatcher for that primary field.
The recognized protocol uses a 16-bit index and dispatches with
M1/X0. Return widths remain open. Matching offsets suggests candidate
callbacks. It cannot establish the runtime values of D, DB or X. The
generated code still reads and dispatches the actual pointer. Authored
entries and overrides take precedence.

### `func NAME START [options...]`

Declares a named entry at a 16-bit PC. `NAME` must be a valid C identifier.
Supported options are:

- `end:PPPP`: exclusive decode boundary;
- `entry_mx:M,X`: entry accumulator/index width flags (`0` = 16-bit,
  `1` = 8-bit);
- `exit_mx:M,X`: asserted exit widths;
- `tail_call:PPPP`: known tail-call PC; and
- `entry_s_offset:N`: signed stack-entry adjustment.

Use canonical `0`/`1` M/X values. Compatibility parsing masks integer inputs
for these two options to their low bit.

Example:

```text
func UpdateObject 8123 end:8234 entry_mx:0,1 exit_mx:1,0
```

### `name BBPPPP NAME`

Assigns a C name to a 24-bit address. An in-bank name also promotes the address
to an entry when no `func` already exists there.

### `exclude_range START END`

Excludes a half-open 16-bit address range from executable decoding.

### `data_region BANK START END`

Marks a half-open range as data. Discovery stops when a branch or fall-through
would begin decoding an instruction inside the range. The incoming edge remains
visible so emission can diagnose a transfer into data. An explicit function
entry still starts decoding at its declared PC.

### `exit_mx_at BBPPPP M X`

Pins the exit M/X state for the function at a 24-bit address. Use `0` or `1`;
the compatibility parser masks integer inputs to their low bit.

### `force_variant_at BBPPPP M X`

Forces a specific M/X variant at a verified dispatch/call site. Duplicate
sites are rejected.

### `indirect_dispatch SITE COUNT idx:REG [options...]`

Describes a `JSR (abs,X)`-style table that static analysis cannot safely infer.
`SITE` is a 16-bit PC, `COUNT` is 1..4096, and `REG` is `A`, `X`, or `Y`.
Optional fields are:

- `tables:BASE[,BASE...]`: one to three 16-bit table bases;
- `transfer:call|tail`: explicit host-stack/control-transfer intent;
- `ret:PPPP`: known continuation PC for a call-shaped PHA/RTS construct; and
- `sep:NN`: SEP mask applied by the dispatch shape.

```text
indirect_dispatch B8C0 26 idx:A tables:B8D0 transfer:call ret:B8C2 sep:20
```

Use `transfer:tail` for `JMP` dispatches and `transfer:call` for `JSR` or
PHA/RTS call constructs. `transfer:tail` and `ret:` are contradictory and are
rejected. For compatibility, `transfer:` may be omitted: `JMP` and `JSR`
retain their architectural meanings, while a PHA/RTS declaration with `ret:`
is treated as a call and one without `ret:` as a terminal tail dispatch.

### `rts_dispatch SITE TARGET...`

Declares the targets of a pushed-address/RTS computed dispatch:

```text
rts_dispatch 9000 9010 9020
```

Use `v2regen rts-webs --suggest` to census candidate continuation patterns,
then verify each shape before adding it.

### `hle_func PC C_FUNCTION`

Replaces the function at a 16-bit PC with a project-provided C function.

### `hle_func_if PC C_FUNCTION C_PREDICATE [source [family=NAME|entry=standalone]]`

Calls the project-provided C function only when the predicate returns true for
the live `CpuState`; otherwise the decoded native body executes. The predicate
must not mutate CPU or emulated state. Use this for deliberately bounded HLE
domains that still need an exact native fallback.

The optional final `source` qualifier changes both hook signatures from
`(CpuState *cpu)` to `(CpuState *cpu, RecompCompiledEntry source)`. Include
`snesrecomp/game/compiled_entry.h` for the value type (`generated_support.h`
also provides it). Its `entry_pc24`,
`compiled_m` and `compiled_x` are constant facts about this generated wrapper,
independent of the live CPU widths, current instruction PC or diagnostic name.
A child or tail entering another wrapper receives that wrapper's own facts.
The qualifier changes neither the fallback body nor stack/return ownership.
For example:

```text
hle_func_if 8123 HostFoo HostFooEnabled source
```

Hooks without the qualifier retain the one-argument ABI. Source-aware mode is
recorded in JSON only when enabled.

The default policy intercepts the whole entry: incoming decoded edges must enter
its wrapper. The explicit `source entry=standalone` policy instead guards only
an already declared standalone wrapper:

```text
func Suffix 8123 entry_mx:0,0
hle_func_if 8123 Hook Admit source entry=standalone
```

Exactly one explicit `func` at that PC must appear in the same cfg, before or
after the hook. A `name`, auto-promotion, discovery or hook alone does not declare
it. Its width, end, exit, stack and tail options remain authoritative. Repeated
or conflicting standalone declarations and same-PC `hle_func`, `hle_spc_upload`
or `hle_dispatch` replacements are errors. The qualifiers must appear exactly
as `source entry=standalone`; other entry values, missing/repeated/reordered
qualifiers and mixtures with `family=NAME` are errors.

Standalone refusal executes the authentic decoded fallback. Admission uses the
same immutable compiled tuple, predicate, hook and pop/finish return envelope
as ordinary source-aware hooks. Inherited inline regions retain their original
instructions, blocks, producer/callback context, physical returns and supplied
return ownership, without a new activation, hook, frame, tail or width dispatch.
Live M/X, S, host-return hints and diagnostic names do not define compiled entry
identity. Existing sibling, end, resume, width and successor rules still apply;
the qualifier creates no root or demanded variant.

This guard remains an authored ownership and native-return/body-override safety
barrier. Omitting its hard predecessor interception never permits raw-ROM helper
mining, sharing or pruning to erase the standalone guard. Its obligation identity
adds `:entry=standalone`, and JSON records `standalone_entry` only when true.
Direct `EmitBank` callers must supply the existing root and must not also list it
in `Decode.HLEEntryPCs`; that contradictory policy is rejected. A direct
`EmitFunction` call declares its root but still requires Function, Predicate and
SourceAware and rejects family or competing replacements. All existing syntax,
ABI, default interception and omitted-false JSON remain unchanged.

#### Native families

A last `family=NAME` qualifier, valid only after `source` and at most once,
makes the entry a member of a native family. `NAME` matches
`^[a-z][a-z0-9_]*$`. Every compiled width of the entry keeps its signature
line, its prologue down to `_compiled_entry` and both hook declarations; the
rest is split on the game-agnostic macro `SNESRECOMP_NATIVE_FAMILY_<NAME>`
(`NAME` upper-cased):

```c
#if SNESRECOMP_NATIVE_FAMILY_GAME_RANDOM
  RecompReturn _r = HostFoo(cpu, _compiled_entry);
  RecompStackPop();
  return cpu_finish_hle_return(cpu, _r, _entry_s, _hrv);
#else
  /* the predicate guard and decoded body, unchanged */
#endif
}
```

With the macro set, the hook runs unconditionally, the predicate is never
called, and the wrapper returns exactly as the admitted guard does; the
decoded body is not compiled. With it unset or 0 the wrapper behaves as
without the qualifier. The family is recorded in JSON only when present, and
the game contract (`snesbuild doctor`) names it in both obligations; the
predicate stays owed by builds without the macro.

A family entry must own all of its decoded body: an entry whose body is a
resumable-region helper (owned or entered), an unconditional `hle_func` or
SPC stub, or whose blocks another generated definition also traces, is a
regen error naming the entry. Every regen run, full or `--only-banks`, writes
`native_families.json` beside the generated units from all bank cfgs and the
units on disk. The manifest is absent when no family is declared. Each
`families.<name>` holds `macro` and `entries[]`, one per entry ordered by
`pc24` (the 24-bit entry PC as a number), with `function`, `predicate`,
`wrappers` (the generated wrapper names), `tu` (the unit defining them) and
`block_pcs` (every `cpu_trace_block` PC the wrappers trace, sorted, as numbers).
For example:

```text
hle_func_if 84C0 HostStep HostStepAdmitted source family=game_random
```

This attaches to a function entry; it does not intercept an arbitrary decoded
instruction inside another function. Add and verify explicit `func` boundaries
when replacing a prefix or shared continuation. Inspect incoming branches and
fall-throughs in the generated code.

A branch-only HLE may call `cpu_hle_tailcall_request` with full 24-bit target
and source addresses, then immediately return `RECOMP_RETURN_TAILCALL`.
The generated wrapper retains its original hardware-stack/return context and
owns its activation pop. For a paired caller, the wrapper drives its own branch
through the native return before the caller resumes; an unpaired branch is
left to the outer dispatch loop. A nonlocal return from a nested child is not
the wrapper's own branch and must retain its escape semantics. Game hooks must
not pop generated frames, repair the stack or call wrapper epilogue helpers.

### `hle_dispatch PC C_FUNCTION`

Routes a dispatch site to a project-provided C function.

### `hle_spc_upload PC [short|long]`

Marks a verified SPC upload routine for the bundled upload HLE path. The
optional `short` (RTS) or `long` (RTL) convention records the routine's physical
return: the stub passes immutable compiled entry facts to the upload context and
consumes two or three return bytes after the upload, including on upload failure.
Verify the convention against the native routine and its callers. The original
one-argument form retains the legacy upload API and game stack-pop callback.

### `inline_args CALL_PC BYTE_COUNT`

Use this directive for a direct JSR or JSL whose callee reads data after the
call and advances the stacked return address by a fixed number of bytes.
Give the call opcode's bank-local PC in hex and the byte count in decimal.

```text
inline_args 8120 3
```

For a three-byte JSR at $8120, the callee still receives $8122 on the stack.
The decoder resumes at $8126 after the three parameter bytes. The call runs
normally, including changes to registers, flags and memory. The declaration
is a contract for every returning path through this call site. Only use it
after verifying that the adjustment is constant and stays in the same bank.
It does not suppress other entries that explicitly target these bytes.

### `inline_args_for CALLEE_PC BYTE_COUNT`

Use this bank-local contract when one helper consumes the same number of
inline bytes at every direct absolute JSR. Give the helper's entry PC in
hex and a positive byte count in decimal.

```text
inline_args_for 9300 4
```

For example, a JSR at $8120 to $9300 pushes $8122 as usual. Its helper can
pull the word, read parameters from $8123 through $8126, add four to the
word and push it back before RTS. The decoder follows the continuation at
$8127. Every other direct JSR to $9300 in this bank uses the same rule.
An explicit `inline_args` at a call site takes precedence. JSL and indexed
indirect JSR do not inherit this contract.

Verify the stack adjustment on all returning paths, including the relevant
register widths and any custom hooks. The directive supplies that evidence
to the decoder. It does not infer a return adjustment from the callee's
first few instructions or replace the callee. The continuation must be
mapped in the current bank and cannot wrap through $FFFF.

### `cop_dispatch C_FUNCTION`

Opts this bank into game-owned COP continuation dispatch. The helper has the
signature `RecompReturn C_FUNCTION(CpuState *cpu, uint32 source_pc24,
uint32 *resume_pc24)`. It executes the software interrupt's verified semantics.
On `RECOMP_RETURN_NORMAL`, it fills the actual 24-bit resume PC, with CPU
registers, status, hardware stack and program bank set as the original
interrupt left them. Native nonlocal return/scheduler results propagate
unchanged without reading the resume PC. The helper must retain the caller's
host return context and must not pop generated activations.

This is useful for games whose COP handler consumes inline arguments or
rewrites the return frame to schedule scripts. Decoding stops at COP;
`PC + 2` is not presumed to be code. Resuming uses the existing paired tail
driver, preserving the current caller without accumulating C activations.
The continuation is an open target: declare or discover the required native
entries separately and retain live M/X. Observed targets establish coverage,
not a complete target set. A missing target remains a dispatch failure.

Without this directive, COP retains the existing `g_cpu_cop_hook` behavior
and the ordinary two-byte fall-through. BRK behavior is unchanged.

## Compatibility behavior

Unknown and historical v1-only directives are ignored so cfg files can be
migrated incrementally. Malformed values for strict v2 directives fail with a
file and line number. Run `v2regen inspect --cfg-dir recomp` before a full
regen to validate parsing and inspect the worker plan.

Treat every cfg directive as a hardware/ROM claim that needs evidence. A cfg
can make incorrect code compile cleanly; the stub census, opcode differential
tests, runtime M/X checks, and a reference-emulator comparison are the relevant
validation layers.

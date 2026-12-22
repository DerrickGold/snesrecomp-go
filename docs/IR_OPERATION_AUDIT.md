# IR operation coverage

The [coverage snapshot](../internal/ir/testdata/operation_coverage.txt) records which instruction forms can reach each optimization. It also records where combining two instructions removes an opportunity. The tests run without a ROM, a replay or a target toolchain.

## Running the audit

Run from the Go module root.

```sh
go test -count=1 ./internal/ir -run '^Test(OperationCoverage|UnknownOperationBoundaries)$' -v
```

A new operation needs a lowering or transformed fixture, a final emitter and a review of every relevant effect and optimization. Unknown operations must stop optimization across the boundary. If one reaches the final C emitter, compilation must fail. A comment for an unknown operation used to silently drop it.

The tests require agreement between the scalar checks and their C generators, a valid fallback for all merged forms, and compatible downstream proofs for leaves, pairs, spans and guarded forwarding. A changed signature, operation inventory, direct consumer or pair count requires review. To inspect an intentional change, regenerate the snapshot locally and review its diff before accepting it.

```sh
SNESRECOMP_UPDATE_IR_COVERAGE=1 go test -count=1 ./internal/ir -run '^TestOperationCoverage$'
git diff -- internal/ir/testdata/operation_coverage.txt
```

## Guarded video operations

The [video planners](../internal/ir/video.go) consume existing typed
operations. The tests check self-loop effects, live widths, fused
operands, repeated ports, boundaries and the generated support symbols.
The runtime tests compare coalesced status reads with individual bus
reads and exercise rejected guards before the first PPU write.
Use a compact shipping build to additionally compare the successful
path with individual loads and writes for every final byte value.

```sh
go test ./internal/ir ./internal/regen -run 'BeamPoll|PPUWrites|CompactVideo'
flags="-DSNESRECOMP_COMPACT_SHIPPING=1 -DSNESRECOMP_BLOCK_TRACE_MODE=2 -DSNESRECOMP_COUNT_WATCHDOG_HEADERS=0 -DSNESRECOMP_WATCHDOG=0 -DSNESRECOMP_FAST_BUS=2"
cmake -S runtime -B build/video-tests -DBUILD_TESTING=ON -DCMAKE_C_FLAGS="$flags" -DCMAKE_CXX_FLAGS="$flags"
cmake --build build/video-tests --target snesrecomp_runtime_compact_video_test
ctest --test-dir build/video-tests -R '^snesrecomp_runtime_compact_video$' --output-on-failure
```

## Guarded WRAM groups

The `gathers` pass accepts whole instructions in one block. It checks the
live direct page and bank, preserves the order of dependent pointer reads
and stores, and requires 8-bit indices. Only multiplies with known input
writes can bypass the bus. The runtime checks register and memory observers
before the first store. Unsupported instructions end the group.

```sh
go test ./internal/ir ./internal/codegen ./internal/regen -run WRAMGather
```

These tests cover both packed and native callers, unknown operations,
bank carry, status changes and the multiplier latches. The runtime CTest
targets `cpu_paged_bus_paged_words` and `hdma_storage_paged_spans` also
check hardware access accounting and transient ROM pages.

## Register and flag state tests

The inventory also tracks the consumers introduced by the
[register and flag passes](ANALYSIS_USAGE.md#experimental-register-and-flag-liveness).
The operation matrix alone cannot establish liveness across edges. Run
the following additional tests with a host C compiler and CMake.

```sh
go test -count=1 ./internal/ir ./internal/codegen ./internal/emitter ./internal/regen \
  -run '^Test(State.*|LeafGraph.*|DecisionNative|NativeSpanExecution|WholeRunExecution|SemanticCallGraphPipeline)$'
```

The tests exercise joins, back edges, partially defined values, memory
observers and speculative stack images. Host fixtures compare both packed
dispatch implementations with native instructions over all accumulator
inputs and M/X combinations. Separate fixtures run decisions, native spans
and whole runs with the original and selective state handling.

## Reading the snapshot

The decision, WRAM and call probes exercise the opt-in composed scalar policy. The default generator still uses its previous selection policy. See [experimental direct-call graphs](ANALYSIS_USAGE.md#experimental-direct-call-graphs) for the flags and required runtime settings.

The first table counts whole instruction forms containing a given operation, once per form. A form can contain many operations. A plus means all sampled forms pass that check, a tilde means some pass, and a dash means none pass. The detailed section gives the actual operation sequence and groups identical results by operand and M/X combination. A dash may be the required behavior for that path.

| Column | Question asked of the real implementation |
| --- | --- |
| E | Does the generic C emitter recognize every operation? Control flow may delegate to an enclosing emitter. |
| P | Can the compact catalog encode the instruction as a packed record? |
| H | Does the default catalog offer a compact helper? Very small instructions may remain inline. |
| T | Can the template binder parameterize this body? |
| D | Can a read-only decision block execute it before a conditional branch? |
| W | Can the guarded WRAM block prove the same body at entry? |
| C | Can the continuation code describe its modified CPU fields? |
| L | Can whole-run local tracking model every step? Bus accesses may still force a flush. |
| S | Does the native span planner recognize this step? |
| Q | Can a single-block routine containing this instruction and a plain RTS be summarized? |
| A | Can the shared packed addressing path describe the access? |
| B | Does a dependent increment or register use form a semantic pair with it? |
| F | Can the guarded forwarder reuse a direct-page read across this instruction? |
| X | Are all operations legal inside a projection payload? |
| M | Are both register widths known after compact specialization? |
| N | Can composed flag liveness discard an earlier N/Z write across this step before a later overwrite? |
| G | Can the instruction precede a branch to two plain returns in a complete graph? |
| R | Can the same prefix restart the ordinary call if one arm is opaque? |

The [fixtures](../internal/ir/operation_coverage_test.go) lower all 256 opcodes at all four M/X combinations. They use the low operand bytes of $7E0024, $802100 and $81FFFF as appropriate for the addressing mode. This gives 3,072 cases plus 60 transformed or synthetic forms. These include physical WRAM, a read with an observer, DSP projection, template parameters, stack operations and fused bodies.

The [source inventory](../internal/ir/operation_inventory_test.go) lists functions with explicit IR type switches or assertions in the top-level Go files of ir, lowering, codegen, emitter and regen. It uses the repository's conventional ir import name. A reference can also be a rejection. A function which delegates its checks can have no direct reference. The snapshot header records the current number of direct consumers. Use that list as a review index and the probes above to check behavior. No single instruction test can prove a complete graph, a single-copy return frame, an alias condition or profitability after linking.

## Higher-level graph checks

The inventory scans top-level Go files. The [region analysis](../internal/ir/regions/high.go)
lives in a subpackage and constructs expressions, data views, induction variables and
function effects from existing operations. The single-instruction matrix cannot tell
whether a whole loop, a sequence of calls or a computed return is safe to lower.

Run the graph tests together with the corresponding host C and regeneration fixtures.

```sh
go test -count=1 ./internal/ir/regions
go test -count=1 ./internal/codegen ./internal/regen \
  -run '^Test(Algorithm|Lookup|MemoryLoop|RepeatedProducts|Scatter|Fill|Dispatch)'
```

`algorithm-ir` adds the graph report. The regeneration fixture compares its compact
source with the same build without reporting, then checks whether `algorithm-loops`
places the same repeated-product helper in native and packed builds. The
`algorithm-fill` and `algorithm-dispatch` options enable additional recognizers.

Review these consumers when changing an operation or a memory proof.

- [Lookup locals](../internal/codegen/lookup_locals.go) track reads, writes and
  `IncMem` together. A partial write can invalidate a wider direct-page local.
  [Lookup emission](../internal/codegen/lookup.go) keeps stores visible to indirect
  reads and updates the live N/Z flags on increments and decrements. Check pointer
  overlap, bank carry, and rejection before the first write.
- [Algorithm memory operations](../internal/codegen/region_state.go) handle
  `Read`, `Write`, `IncMem`, `BitSetMem` and `BitClearMem` after region guards.
  Test word boundaries and the flags computed from the original memory value
  for TSB and TRB. The multiplication path also has to preserve the final
  hardware latches, access count and guest stack image.
- [Dispatch memory operations](../internal/codegen/high_dispatch.go) distinguish
  stream reads through the mapper from guarded WRAM reads and writes.
  [Computed-return analysis](../internal/ir/regions/high_targets.go) enumerates
  candidate low bytes and requires a unique complete target page. The high byte
  still needs a live check. Verify the program bank, widths, saved status,
  aliases and return-stack bytes before relying on a recovered edge.

Check both exits of a scatter helper. A retry after an accepted prefix must
resume at the first unconsumed record. Compare the final CPU and memory state
and check that the generated helper definition survives compact dependency
collection. A recognized plan alone does not demonstrate that a caller used it.

## Composition results

The [pair sweep](../internal/ir/operation_composition_test.go) tries all 256 × 256 adjacent opcodes at all four widths with operands $7E0024 and $7E0028 and disjoint temporary IDs. It runs block tuning, then semantic fusion and pairing where two instructions remain. It compares a merged result with its inputs under the same block entry facts. The counts are synthetic combinations before selection. Some pairs cannot occur in a particular program.

| Result | Disposition |
| --- | --- |
| 48 fused increment or decrement pairs recovered | The scalar option admits verified deltas, including zero. A cancelling pair still writes N/Z. |
| 8 fused accumulator shift pairs recovered | Both scalar emitters support a validated standalone ShiftRun, retaining the accumulator write width and the carry from the final shift. |
| 224 dependent pairs passed both individual WRAM checks but failed the original two-instruction block | A changed index can invalidate the entry address proof. Preserve the guard boundary. |
| 32 of 120 fused load-and-logic forms could not be packed | The original input already lacked a packed encoding. The generic emitter remains available. |

The table records the original path. Run
`go test -count=1 ./internal/ir -run '^TestProofCoverage$' -v` for the
opt-in [call proofs](ANALYSIS_USAGE.md#experimental-call-proofs). The same
3,132 forms exercise both template binders, both call summary paths and
packed INC/DEC planning. The extended checks admit 60 additional BIT
templates and 336 additional single-instruction leaves. They also model
64 packed read-modify-write forms. These sets overlap. A form with a
runtime guard can still decline on a particular input.

The [IR cases](../internal/ir/call_proofs_test.go) cover loop bounds,
changing widths, guards, joins, temporary scopes and stack depth. The
[generated C fixtures](../internal/codegen/call_proofs_test.go) check
stack images, guard rollback, both WRAM banks and final CPU flags.
The [whole-run comparison](../internal/codegen/whole_locals_test.go)
checks both bus observations when read hooks can change the write address.
The [regeneration fixture](../internal/regen/call_proofs_test.go) checks
the packed and native call boundaries with the option enabled and disabled.

For [shared calls](ANALYSIS_USAGE.md#sharing-checked-calls), run the
[IR tests](../internal/ir/shared_calls_test.go) and
[generated C tests](../internal/codegen/shared_calls_test.go) as well.

```sh
go test -count=1 ./internal/ir ./internal/codegen ./internal/regen -run '^Test(SharedCall|Proof|OperationCoverage)'
```

The tests check fixed-point forwarding after dead writes disappear, branch
and stack barriers, column reconstruction, all four entry widths, failed
guard state, exceptional returns, and stable output across worker counts.
The regeneration fixture runs with both hot and cold callers.

## Scalar and call graph checks

The [scalar dependency model](../internal/ir/scalar_effects.go) supplies register and flag reads and writes, address dependencies, bus boundaries, decimal dependencies and read-modify-write handling to continuation commits, whole-run locals and callee summaries. Width and value validation still happen before these effects are used. An observer, a stack operation or an unknown effect must end the proof. Packed status P and the live flags can have different lifetimes.

The earlier `scalar-coverage.patch` is historical evidence for compiler revisions before the `scalars` option. The current compiler includes those checks. Run the generated C fixtures with a host compiler.

```sh
go test -count=1 ./internal/ir ./internal/codegen ./internal/regen -run '^Test(OperationCoverage|UnknownOperationBoundaries|RegisterFusionNativeEquivalence|LeafGraph.*|Semantic.*)$' -v
```

The register fixture compares 65,536 inputs in four live modes. The graph fixture checks the complete CPU and WRAM after both short and long calls, including a load from the return image, successful stores and exact restoration on rejected paths. Synthetic regeneration tests exercise both gates, stable output with one and three workers and the original selection after disabling them.

## Cross-block composition checks

The [experimental composition passes](ANALYSIS_USAGE.md#experimental-nested-calls-counted-loops-and-private-continuations)
use the existing scalar contracts and recheck complete paths. The inventory
counts type checks. It cannot prove the order of guest stack writes, the
extent of a strided store, or the destinations of relocated record branches.
Run the cross-block fixtures from the module root as well.

```sh
go test -count=1 ./internal/ir ./internal/codegen ./internal/emitter ./internal/regen -run '^Test(Nested|Counted|Chain|BlockEntry|SemanticComposition)'
```

The synthetic bank exercises native and packed code with several worker
counts and checks that disabling the switches restores the original output.
Compiled C fixtures check the pushed bank and return words, failed preflight,
both index widths, overlapping memory accesses, ascending and descending
fills, observer order and branches in both halves of a joined stream.

[Block-entry tests](ANALYSIS_USAGE.md#experimental-block-entries-and-nested-call-diagnostics)
check the backward proof on joins, cycles, status changes, memory observers
and hooks. Generated C runs with threaded and switch dispatch, both index
widths, relocated edges and native helpers. Separate tests cover conflicting
owners, incompatible tracing builds and the nested failure census. The
operation table records explicit type checks. The entry proof also uses
the existing scalar effect classifier and the final transfer witness.

### Interrupt frames

Run the [interrupt frame](ANALYSIS_USAGE.md#experimental-interrupt-frames)
fixtures from the module root with CMake and a C/C++ compiler available.

```sh
go test -count=1 ./internal/ir ./internal/emitter ./internal/regen -run '^TestInterrupt'
```

The flow tests cover shared returns, unresolved edges, mismatched
widths and a long jump into a mirrored bank. A synthetic ROM combines
direct and wrapped handlers with status polls and ordered PPU writes.
It checks both native and packed builds, permutes the pass list and
changes the worker count. The compiled fixture compares final CPU state,
WRAM and activation balance with scalar execution for all four M/X modes,
all 256 saved status values and four stack or emulation cases. It changes
a saved byte inside the handler to catch restores that reuse stale values.

The same command covers [interrupt routes](ANALYSIS_USAGE.md#experimental-interrupt-routes).
The fixtures check the one-level discovery limit, a shared callee with
ordinary callers, both compact route layouts, and composition with save
groups and video passes. A separate table fixture checks that disabling
phase specialization still lets a nested call qualify inside a phase body.
The three independent flags together must reproduce the shorthand output. The C comparisons exercise phase indices, missing
slots, live M/X, physical return bytes, program banks and exceptional exits.
Runtime CPU tests also compare vector dispatch with a stale registry index,
a missing slot and pending return state.

The [register programming passes](ANALYSIS_USAGE.md#experimental-interrupt-register-programming)
use the same test command. The generation fixture checks nested and
unrelated copies, flag order, independent selection, worker counts and
the declarations and definitions of all selected helper families. The
compiled fixture compares ordinary, native and packed output at all four
M/X settings. It includes a real transfer, a source outside the low WRAM
mirror, a non-I/O bank and an active observer. The runtime compact video
test also compares byte and word setup on every DMA channel in shipping
mode and checks that rejected guards leave the clock unchanged.

### Coverage and shared preflight

The [effectiveness report](ANALYSIS_USAGE.md#optimization-effectiveness)
records absolute-bank store candidates even when another pass consumes the
same instructions. The operation inventory includes this diagnostic matcher.
Its presence does not imply that a rewrite is legal.

```sh
go test ./internal/ir ./internal/regen ./internal/emitter ./cmd/optreport \
  -run 'WriteProof|OptimizationReport|InterruptRegisterProgram|MeasuredWork|RejectStaleMeasurements|StaticOnly'
```

The compiled test compares four implementations to scalar execution across
4,096 combinations of widths, inputs and runtime conditions. It includes
adjacent DMA, PPU and timer plans and a range failure in a later plan.
The other fixtures exercise changes to an index, incompatible widths,
a transfer trigger, the last legal word in the mirror, mixed pass order,
worker count, shared helpers, incomplete returns and stale profiles.

## Semantic migration inventory

Run from the compiler root. These reports use Go source and the pass
registry. They need no project configuration or game image.

```sh
go run ./cmd/semanticaudit > /tmp/semantic-functions.csv
go run ./cmd/semanticaudit -passes > /tmp/semantic-passes.csv
go test ./cmd/semanticaudit
```

The first report indexes named functions under `internal` by source file,
receiver, name and line. It records distinct IR types in assertions and
type switches, decoded field names, direct IR function calls, option
references and selected guard fields. An operation is a struct in `ir.go`
or any struct of package `ir` that `EmitOperation` has a case for, such as
`ShiftRun`. The type argument of a generic helper counts as a check of
its caller, as in `single[ir.Return]`. Add `-core` for the narrower scope
of the reports before phase 17, which saw only `ir.go` and no generic
helpers. Compare counts within one scope. Functions with no evidence are
omitted. Use `-root /path/to/another/checkout` to compare source trees
with the same scanner. Join on file and qualified function name, ignoring
line movement. Type dispatch can be necessary in fact producers, reporting
and final lowering. A call into IR can be unrelated to selection. Field
names such as Mode may also occur on unrelated types. This is a syntactic
inventory and does not follow function pointers or transitive callers.

The second report enumerates the running compiler's pass registry, with
requirements resolved for the full set and defaults resolved independently
for each compact shipping level without native exceptions. Conditional
requirements can differ in other builds. References include the switch
adapter and semantic option decoder. For an actual configuration use its
optimization manifest to check enablement and exercise. The operation
snapshot above separately tracks sampled forms and explicit checks in
its audited packages.

### Shared producers and remaining direct checks

Phases 14 to 16 added producers that own a 65C816 rule and enumerate the
operations it applies to: `FieldEffects`, `ValueUses`, `StackEffect`,
`ImplicitRead` and `ReplacesPackedNZ`. They appear in the source inventory
like any other function with direct checks. A consumer that calls one of
them no longer needs its own case list, so its entry shrinks or disappears.
`StackFacts`, `accumulatorShift`, `writeLeafStatus` and `beginLookupLocals`
left the inventory this way.

A direct check that remains is not a migration defect by itself. The
census records one row per listed function in
`results/semantic-ownership-functions.csv`, with its owner and one purpose:
shared fact, emission, analysis policy, target constraint, report, or a
rule that is still decided twice. `results/semantic-ownership-passes.csv`
gives the same status for each registered switch and each unconditional
step. A row marked as duplicated names the rule and what blocks replacing
it. Read a function before trusting its row. The table carries the type
count of both scopes. The scanner does not see a rule in a function with
no type check, a numeric literal that stands for a shared constant, or a
mask decoded from an instruction before lowering.

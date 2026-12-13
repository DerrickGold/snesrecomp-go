# Recompiler workflows

Run the examples from a game project with `v2regen` and `snesbuild` on
`PATH`. Adjust the example bank addresses, file names and M/X flags for
your project. The examples that run `./build/MyGame` assume a frontend
which accepts a ROM path and a frame limit. The CLI does not supply that
frontend. See [project integration](PROJECT_INTEGRATION.md) for the adapter
contract and [build settings](BUILD_FLAGS.md) for toolchain options.

## Discover code and regenerate

```sh
mkdir -p build saves
v2regen rom-info --rom game.sfc
v2regen inspect --rom game.sfc --cfg-dir recomp --jobs 8
v2regen disasm 00:8000 --rom game.sfc --mx 1,1 --until-flow --raw
v2regen xref 00:9000 --rom game.sfc --cfg-dir recomp --kind branch
v2regen xref 0020 --rom game.sfc --cfg-dir recomp --kind write --wram-mirrors
v2regen xref 00:9000 --rom game.sfc --cfg-dir recomp --data-words --target-minus-one
v2regen poll-census --rom game.sfc --cfg-dir recomp --registers 4210,4212
v2regen emit-function --rom game.sfc --cfg-dir recomp --bank 00 --start 8000 --m 1 --x 1
```

Decoded cross-references require rooted instruction boundaries. Raw-word
hits have unknown ownership. `--target-minus-one` includes words used as
pushed return addresses. The polling census can include interrupt-written
WRAM addresses automatically. Use `--interrupt-sync=false` to restrict it
to the explicit registers.

```sh
snesbuild analyze --root . --rom game.sfc
snesbuild regen --root . --rom game.sfc
v2regen stub-census --gen-dir src/gen
v2regen link-audit --gen-dir src/gen --src-dir src --tailcalls \
  --runtime-dir snesrecomp-go/runtime/src
```

To run individual generation stages, use the following commands.

```sh
v2regen regen --rom game.sfc --cfg-dir recomp --out-dir src/gen --jobs 8
v2regen sync-funcs --cfg-dir recomp --gen-dir src/gen --out recomp/funcs.h
v2regen metadata --gen-dir src/gen --cfg-dir recomp --out saves/gen_meta.json
```

The function header gives authored C access to exported definitions,
including discovered entries with sparse width variants. Private helpers
remain local to generated units. Pass `--gen-dir ''` to `sync-funcs` only
for declarations derived entirely from configuration.

## Compare analysis results

These commands work with LoROM and HiROM. Keep a database with the exact
ROM and configuration it describes. Use a new directory for `materialize`.
The parent directory must already exist.

```sh
v2regen rts-webs --rom game.sfc --cfg-dir recomp --suggest --yield-helpers
v2regen analyze --rom game.sfc --cfg-dir recomp --out-analysis build/facts.json
v2regen regen --rom game.sfc --cfg-dir recomp \
  --out-dir build/from-db --analysis-db build/facts.json
v2regen regen --rom game.sfc --cfg-dir recomp \
  --out-dir build/from-analysis --experimental-proven-analysis
snesbuild materialize --root . --rom game.sfc --out-dir build/reduced
```

`materialize` compares generated output from the full and reduced
configurations, preserving authored overrides and HLE. Keep the exported
database alongside the reduced configuration. See the
[equivalence checks](ANALYSIS_USAGE.md#materializing-a-reduced-configuration).

## Diagnose dispatch and control flow

Build a trace-capable frontend with the runtime recorder enabled. Records
can include computed targets observed immediately before a trap. These
establish the attempted destination. Confirm entry width, return ownership
and continuation semantics before adding a new root.

```sh
SNESRECOMP_TRACE_FILE=saves/dispatch.jsonl \
SNESRECOMP_TRACE_CHANNELS=dispatch ./build/MyGame game.sfc --frames 2400

snesbuild dispatch-census --root . --trace saves/dispatch.jsonl \
  --rom game.sfc --out-analysis saves/dispatch-analysis.json
snesbuild analyze --root . --rom game.sfc \
  --dispatch-analysis saves/dispatch-analysis.json
v2regen trace-inspect saves/dispatch.jsonl --summary
v2regen trace-inspect saves/dispatch.jsonl --diagnose \
  --metadata saves/gen_meta.json --rom game.sfc
```

Keep `SNESRECOMP_SEMANTIC_DISPATCH_TRACE` off for a dispatch census.
For changes that should preserve lowered block identities, set
`SNESRECOMP_EDGE_DIGEST` to separate file paths for two runs of the same
input. Compare the first differing per-frame digest and the state artifacts.
Block identity includes generated function names. A deliberate change to
lowering can change this digest even when game state matches.

## Inspect memory and audio

```sh
v2regen trace-diff final oracle.jsonl recomp.jsonl
v2regen trace-diff sequence oracle.jsonl recomp.jsonl --skip-zp
v2regen trace-diff aligned oracle.jsonl recomp.jsonl --clock-low 0x88 --clock-high 0x89
v2regen mx-diff recomp_mx.txt oracle_mx.txt --offset 0
v2regen wram get --symbols docs/ram-map.md --file saves/dump_wram.bin 20 0100
v2regen chr-render rom game.sfc 0x10000 0x8000 build/chr.png --cols 16
v2regen spc-disasm 0800 08F0 --input game.sfc --upload-block 0x010000
```

Use your project's symbol map and the actual ROM offset of an SPC upload.
For a live audio audit, start recording before runner initialization and
exit normally after audio begins.

```sh
SNESRECOMP_APU_AUDIT_PREFIX=saves/audio \
  ./build/MyGame game.sfc --frames 2400
snesbuild apu-audit --root . --prefix saves/audio --strict
```

The runner writes `.aram`, `.dsp`, `.written` and `.audio.jsonl` files.
The audit checks BRR stream reads, wrapping ARAM addresses, loop pointers,
key-on evidence and writes that replace unread CPU-to-APU values. Capture
close to a failure if banks change during play. A silent capture without
retained key-on evidence is inconclusive.

## Verify generation and execution

```sh
v2regen baseline capture --source src/gen \
  --archive build/baseline/generated-src.tar.gz \
  --metadata build/baseline/generated-src.json
v2regen baseline verify --actual src/gen --archive build/baseline/generated-src.tar.gz
v2regen opcode-diff --cache-dir tools/oracle/harte_cache \
  --runtime-dir snesrecomp-go/runtime/src --all
snesbuild replay-bench --suite tools/runner-bench.json \
  --binary build/game --rom game.sfc --config config.ini \
  --runs 7 --warmups 1 --output build/runner-baseline.json
```

The opcode differential harness expects locally cached
[Tom Harte processor tests](https://github.com/SingleStepTests/ProcessorTests).
Replay benchmarks use a project-owned suite. Include state artifacts in
each workload. Keep generated snapshots, traces and captures private.

## Cross-compile a frontend

```sh
snesbuild toolchain fetch
snesbuild sdl stage --root . --target x86_64-windows-gnu
snesbuild build --hermetic --root . --target x86_64-windows-gnu
```

Use a complete SDK for each target. `sdl stage` stages base SDL3. If a
frontend also uses SDL3_ttf, supply both sets of headers and libraries via
`--sdl-include` and `--sdl-lib`. See the
[manifest example](PROJECT_INTEGRATION.md#hermetic-builds-snesbuild-build---hermetic).

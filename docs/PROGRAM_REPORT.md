# The program report

```sh
snesbuild regen -O2 --program-report build/program.json
v2regen regen ... --program-report program.json
```

One JSON file with what the recompiler knows about a game that can help to
arrange it on some platform: which routines there are, how often they run and
when, what calls what, which helper functions and which memory they use. It
works with every kind of output and does not change the generated C.

The report has facts and estimates and no advice. What is worth a place in fast
memory, or may load late, depends on the platform, so its tooling decides.

[Read it](#read-it) · [Fields](#fields) · [How good the estimates are](#how-good-the-estimates-are) · [Versions](#versions)

## Read it

Parts of the report point to each other by index, so nothing has to be searched
for. This prints the ten helper functions a game uses most, and the fallbacks
that can go to slow memory:

```python
import json
r = json.load(open("program.json"))
for h in sorted(r["helpers"], key=lambda h: -h["uses"])[:10]:
    print(h["name"], round(h["uses"]))
fallbacks = [x["fallback"] for x in r["routines"] if "fallback" in x]
startup = [x["function"] for x in r["routines"] if x["runs"]["startup"] and not x["runs"]["main_loop"]
           and not x["runs"]["interrupt"] and not x["runs"]["unknown"]]
```

```json
{
 "version": 1,
 "rom": {"sha256": "…", "mapper": "LoROM", "bytes": 1048576},
 "routines": [
  {"pc": 33088, "m": 0, "x": 0, "function": "Busy_M0X0", "fast": "sr_promoted_008140_m0x0", "fallback": "Busy_M0X0_ordinary",
   "instructions": 5, "fast_instructions": 5, "runs": {"startup": 0, "main_loop": 8, "interrupt": 0, "unknown": 0},
   "inside": 1, "weight": 64, "calls": [{"routine": 3, "times": 1}], "helpers": [{"helper": 0, "places": 2}]}
 ],
 "helpers": [{"name": "sr_promoted_call_open", "uses": 16}],
 "work_ram": [{"first": 0, "bytes": 32, "reads": 16, "writes": 8, "indexed": 0}],
 "hardware": [{"first": 8448, "bytes": 256, "reads": 0, "writes": 1, "indexed": 0}],
 "rom_reads": []
}
```

## Fields

**Unit of time.** `main_loop` numbers are for one pass of the main loop, which
in most games is one frame. The main loop is a loop that nothing leaves.

| Field | Meaning |
| --- | --- |
| `version` | Version of this format |
| `rom` | `sha256`, `mapper` and `bytes` of the image, and `chip` if the cartridge has a coprocessor: `dsp` |
| `routines` | Every routine that has C, at every register width |
| `helpers` | Functions of the runtime, or shared by routines, that routines call |
| `work_ram` | Accesses to work RAM, by 32 bytes |
| `hardware` | Accesses to $2000 to $7FFF in the system banks, by 256 bytes: the registers, and what the cartridge has there |
| `rom_reads` | Places in the ROM that indexed reads start from |
| `packed_executor` | Optional static handler ranking and effective split, present only when an executor was emitted |

**Packed executor**

`handler_uses` lists the static instruction counts in descending order used
by `--experimental-packed-fast-count`. Each distinct retained run contributes
once, after family grouping and pairing, before whole-run selection and
placement swaps. The list includes handlers that require an escaped ID.
These counts measure instructions in the ranked runs, independent of how
often the game executes them.

`primary_handlers` gives the actual primary count, or the full length when
unsplit. `secondary_calls` is true only for a split with a separate function
for each secondary handler. A placement tool may choose a new cutoff only
when `auto_split` is true. Use 1 through `min(253, len(handler_uses) - 1)`.
A positive requested cutoff, a placement file or fewer than two handlers
disable automatic splitting. Without a placement file, `-fpacked-families`
groups templates before applying the cutoff. Regenerate with the same
options plus `--experimental-packed-fast-count=N` and
`--experimental-packed-secondary-calls`. Check that `handler_uses` is
unchanged, `primary_handlers` equals N and `secondary_calls` is true.
Measure the new executor before accepting a split.

**A routine**

| Field | Meaning |
| --- | --- |
| `pc`, `m`, `x` | Guest address as a number, and the width flags at its entry |
| `function` | C function that callers use |
| `fast` | Its optimized body, with `-fpromote-state` |
| `fallback` | The ordinary body that the fast one goes back to. It rarely runs |
| `why_not_fast` | Why it has no fast body, for example `left_out:budget` |
| `shared_part` | Code that several fast bodies share. It has no `function` |
| `instructions`, `fast_instructions` | Guest instructions in it, and in its fast body. As Thumb code at `-Os` one takes about 12 to 15 bytes |
| `runs` | How often it runs: `startup` before the main loop, `main_loop` in one pass, `interrupt` in one interrupt, `unknown` if only a pointer leads to it. All zero means that nothing leads to it |
| `inside` | How often an average instruction of it runs in one run, because of loops |
| `weight` | One number to rank routines by, for an average instruction. A pass of the main loop counts eight times as much as startup |
| `calls` | Other routines it goes to. `routine` is an index in `routines`, `times` is for one run of the caller, and `jump` marks a transfer that does not come back |
| `helpers` | Helper functions that the body which normally runs calls. `helper` is an index in `helpers`, `places` counts the places in its C |

**A helper** has a `name`, and `uses`, the estimated calls from all routines in
one pass of the main loop with one interrupt of each kind. `generated` marks one
that the recompiler wrote for this game. What helpers call themselves is not
counted.

**A line of work RAM** starts at `first`, from 0 to 0x1FFE0, and has `bytes`
bytes. `reads` and `writes` are for one pass of the main loop. `indexed` counts
those that start in this line and can end in another, because the index is not
known. The guest stack is not in it. A page of `hardware` has the same fields,
and `first` is an address from $2000 to $7F00. A chip that a board puts into the
ROM area is not in it.

**A ROM read** has the `offset` in the image and its `sites`: the `pc`, the
address the game uses (`cpu_base`), the `index` register, and the most bytes one
access reads (`max_decoded_read_bytes`) and the index can add
(`max_decoded_index_bytes`), each 0 if unknown.

## How good the estimates are

They come from the program alone. A loop counts its blocks eight times, and a
routine runs as often as everything that leads to it. Compare numbers with each
other, do not add them up to milliseconds. In recordings of three games the
first 30% of the code by `weight` did 46% to 86% of the work. A profile of the
real game is better. `--promote-list` takes one, see
[PROMOTED_CODE.md](PROMOTED_CODE.md#choose-the-routines).

## Versions

New fields can appear at any time, so ignore what you do not know. `version`
goes up when a field changes its meaning or goes away.

## Indexed jumps and calls

The optional `indexed_jumps` array describes decoded JMP (abs,X) and JSR
(abs,X) sites. Each row gives the owning routine, site, M/X widths, operation,
program-bank table address, decoder bound and whether dispatch is open.
The input list is the last twelve instructions at most in this block and
width context. It includes instructions unrelated to X. Unsupported effects
forget previous facts. Min and max are inclusive. Stride and residue describe
a low-bit congruence. An exact value has stride zero.

Open sites sample at most 32 possible table slots. Each records its source,
the candidate destination, membership in the existing dispatch and whether
that PC was decoded with the same M/X. The prefix lists at most four
mnemonics. It stops at control flow, data, padding, width changes or an
invalid mapping. A stop reason also identifies unconstrained byte indexes,
dynamic tables, bank ends and sampling limits. The underlying ROM view can
differ from live RAM and mapped devices. These observations never introduce
a new root or turn an open dispatch into a closed one.

## Physical ROM coverage

`coverage` partitions the normalized ROM into contiguous half-open ranges
with a `start`, exclusive `end` and `kind`. Decoded includes instruction
operands and all decoded widths. Data comes from configured data regions.
Overlap means both claimed the same byte. Unclassified can include assets,
padding or undiscovered code. Physical offsets merge mirrors and map copied
code back to its original ROM. The report counts unmapped instruction bytes
separately and lists unresolved indirect transfers from retained graphs.

An indexed jump slot has a physical `source_offset` and a target
`rom_offset` when mapped. Use these to locate gaps. Probed table slots and
candidate prefixes never mark coverage. The map is static and cannot
establish execution, code generation or a valid entry into a decoded operand.
Compare only snapshots with matching ROM hashes, sizes and mapping.

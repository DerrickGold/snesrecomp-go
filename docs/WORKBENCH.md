# Local compiler workbench

## Start in any folder

Run the built CLI in an empty folder, a cartridge collection or a game project.

```sh
v2regen serve
```

Open the printed loopback URL. Select **Open ROM** or drag a local `.sfc`
or `.smc` onto the page. No catalog, project configuration, target hardware
or frontend is required. The ROM goes only to this local process. Uploaded
copies are temporary. Closing the server with Ctrl+C removes them.

At startup the server lists regular cartridge files in the current directory
and one level of visible subdirectories. To scan another directory pass
`--root /path/to/folder`. A sibling `recomp/` directory containing
`bankXX.cfg` files is used for a single image or for `game.sfc` when
multiple images share a folder. The file picker always starts a fresh
project. Reopen a configured folder from the project list to use its edits.

## Bootstrap a portable project

1. Choose a supported cartridge. Fresh imports use the compiler's ROM loader,
   mapper checks and reset vector. Headered images may have a 512-byte copier
   header. Unsupported layouts and special chips may require another compiler
   or explicit project configuration.
2. Bank 00 uses `auto_vectors` for reset and native interrupts. Other mapped
   bank files enable cross-bank discovery. **Download bank files** exports
   this initial configuration even before generation. Use it to add known
   entry points and widths, dispatch tables or data ranges by hand.
3. Select **Standard C** for ordinary portable C, or **Compact C** for the
   shipping profile and compact semantic experiments. Generate IR runs in
   an isolated directory with unresolved stubs allowed. The page shows the
   actual compiler plan. Some switches require compact mode.
4. After a successful fresh import, **Download starter project** exports
   editable bank files, generated C, headers, program and IR reports, and
   the regeneration command. Extract into a new folder. Place your original
   image there as `game.sfc` and run `v2regen serve` in that directory.
   The archive omits the ROM. Generated files can contain cartridge-derived
   code and data, so keep them local unless you have distribution rights.

This produces a partial static translation for the [C runtime](../runtime/README.md).
The workbench does not recover original sources, prove complete decoding,
or supply a game's frame loop, system integration or assets. Inspect generated
traps and unresolved dispatches before using the code. No ROM or bank files
in the source folder are modified during analysis.

## Optional project catalog

Use a trusted local file called `games.json` to supply projects requiring
custom arguments or a different compiler. Pass both `--root` and `--projects`
to combine discovery and a catalog. Catalog entries take precedence on
name collisions. Open ROM remains available in either mode.

```json
[
  {
    "name": "Local project",
    "rom": "project/game.sfc",
    "config": "project/recomp",
    "args": ["--jobs", "4", "--allow-stubs"]
  }
]
```

From the module directory run the following command.

```sh
go run ./cmd/v2regen serve --projects /path/to/games.json
```

Open the printed loopback URL. Use `--port 8080` for a fixed port. Stop with
Ctrl+C. The page has no external dependencies. It permits a single active
generation at a time. Cancel stops the current compiler subprocess. The last
successful result stays available until another succeeds or the process exits.

Names must be unique. ROM, config and optional compiler executable paths
resolve relative to the catalog. The default executable is the running
v2regen. An optional `compiler` must implement the same report formats.
Use absolute paths for any file-valued extra arguments because the subprocess
works in a private temporary directory. Keep level, report and output options
out of the catalog. Catalog builds retain compact code by default. Use the shipping
profile for passes that require it.

Treat the catalog like a build script. Only use trusted executables, inputs
and arguments. The browser can upload cartridge data and select projects, levels and pass
overrides. It cannot supply server file paths or shell commands. The server listens
on IPv4 loopback only and expects its own origin. Use it as a single-user
developer tool on a trusted machine.

## Inspect a build

* Choose a project, level and optional overrides. Auto delegates to the
  project and level. On and Off request explicit overrides. The Passes tab
  shows what the resolver actually chose. Conflicting prerequisites produce
  a compiler diagnostic.
* The IR tab searches guest PCs and function names. Changed blocks have a
  different serialized sequence after semantic rewriting. Select a width
  variant to compare the operations. The displayed aggregate counts come
  from the optimization manifest, which excludes some wrappers.
* The coverage map uses physical, header-free offsets. Its gaps can be data
  or padding. Indexed jumps show raw probes, including overlapping words.
  A jump PC opens the block list. A target offset opens its range. A probed
  destination has no effect on discovery or code generation.
* The IR delta in the heading compares consecutive generations for the same
  ROM. It measures static operations. Linked size and runtime need independent
  measurement.

## Export without a browser

Add `--ir-report blocks.jsonl` to `v2regen regen` to request a JSON line per
lowered block in the final function variants. Each record has a name, owner
and block decode keys, and a Before array. Each instruction carries a PC,
mnemonic and tagged operations with their typed fields and SSA IDs. After
is omitted for identical sequences. Before is captured after initial lowering,
compact tuning and applicable NZ pruning. After includes semantic and graph
state passes, before region and backend selection. A fused instruction can
represent several guest PCs. Stubs without lowered blocks have no rows.

IR reports can be large and increase compilation memory. The server retains
an index of block metadata and reads instruction detail on demand. For ROM
coverage alone request the [program report](PROGRAM_REPORT.md). Neither
report is required by the runtime.

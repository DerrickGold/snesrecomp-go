# Attribution and provenance

## Python source

`snesrecomp-go` is a Go port of the Python SNES static recompiler. The
recompiler and the portable runner have separate source histories.

- Original project: [`mstan/snesrecomp`](https://github.com/mstan/snesrecomp),
  created and primarily developed by Matthew Stanley.
- Development fork:
  [`DerrickGold/snesrecomp`](https://github.com/DerrickGold/snesrecomp).
- Snapshot audited while preparing this standalone module:
  [`0caf875dfcb02b8fb78a4e6a1e71280a4d48535b`](https://github.com/DerrickGold/snesrecomp/commit/0caf875dfcb02b8fb78a4e6a1e71280a4d48535b)
  (2026-07-16).

The Python history credits Matthew Stanley (Matt Stanley), Derrick Gold and
other contributors. The Go implementation carries forward algorithms, bank
configuration semantics, the generated ABI and runtime contracts. Comments
about matching Python behavior refer to this lineage. Building and running
the toolchain does not require Python or the original checkout.

See the [project integration guide](docs/PROJECT_INTEGRATION.md) for the
current toolchain and [runtime provenance](runtime/PROVENANCE.md) for the
independently developed runner.

## Prior-project acknowledgements

The Python project's README credits the following work, which informed the
recompiler ecosystem from which this port grew:

- [`snesrev`](https://github.com/snesrev), especially `snesrev/zelda3` and
  `snesrev/smw`, for the recompiled-port model, runner ecosystem, utilities,
  ROM verification path, and default input layout on which the historical
  runtime was based.
- [`IsoFrieze/SMWDisX`](https://github.com/IsoFrieze/SMWDisX) for the Super
  Mario World disassembly used by the source project during conformance work;
  SMWDisX in turn credits mikeyk's original disassembly and loveemu's SPC700
  work.
- The RetroArch/libretro project for `libretro.h` used by external oracle
  tooling. That header is not part of this module.

## Licensing

[LICENSE](LICENSE) and [LICENSE_SCOPE.md](LICENSE_SCOPE.md) describe the MIT
grant for this project's code and documentation. Eric Tomasso's
[Snaggletooth](https://github.com/etroimcasso/Snaggletooth) contributed the
S-DSP accuracy core, its generated tables and the uPD77C25 implementation
used by DSP-1. [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) records the
source revisions, affected files, related translator work, and additional
acknowledgements. The [upstream MIT notice](runtime/licenses/Snaggletooth-LICENSE.txt)
is also distributed with the runner.

Game ROMs, cartridge firmware, their translations and extracted content
remain separate from this repository.

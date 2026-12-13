# License scope

The MIT grant in [`LICENSE`](LICENSE) applies to the original source code,
build logic, tests, and documentation in this module. In particular, it covers
the project-authored portable runner under [`runtime/`](runtime/): the CPU and
generated-code ABI, memory and cartridge mapping, DMA, PPU, APU/SPC700, host
audio and video services, save state, tracing, launcher, public component API,
and integration support.

The runner's S-DSP accuracy core, generated tables and uPD77C25 core
include work by Eric Tomasso from the MIT-licensed
[Snaggletooth](https://github.com/etroimcasso/Snaggletooth) project.
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) identifies the affected
files, the DSP-1 translation helpers and other source-level notices.
The upstream [MIT license and copyright](runtime/licenses/Snaggletooth-LICENSE.txt)
are included with the runtime.

The module license does not relicense material for which this repository does
not own the necessary rights. This includes the following material.

- game ROMs, cartridge firmware and translations derived from them
- extracted audio, graphics, memory captures or other game content

Third-party files or components carrying their own notices remain governed by
those notices. Their presence does not narrow the MIT grant for the original
code identified above.

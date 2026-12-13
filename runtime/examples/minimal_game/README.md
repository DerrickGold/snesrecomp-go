# Minimal linked-game example

`game_module.c` is a compile-checked example of the smallest valid linked game:
immutable identity and execution tables, registration before runner creation,
opaque runner access, capability/extent checks, generation acquisition, and an
authentic-width begin-frame policy. It also defines the two symbols marked in
`snesrecomp/game/required_symbols.h`; the example lock pair is valid only for a
single-threaded APU and must be replaced when a frontend mixes audio elsewhere.

Replace `ExampleRunFrame` with the recompiled game's frame entry point. Add
lifecycle, state-provider, and audio tables only when the project implements
their corresponding module capability. Widescreen projects should extend
`ExampleBeginAuthenticFrame` using the ordered workflow in
`../../docs/GAME_ENHANCEMENT_INTEGRATION.md`.

The standalone runtime build compiles this module using only the public
include root. In the full repository, the [counter example](../../../examples/counter/README.md)
links it with a generated routine and executes it using a synthetic ROM.
The runtime conformance test also exercises the linked contract with
synthetic data.

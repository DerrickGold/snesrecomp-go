# Run a recompiled 65816 routine

This example builds its own 32 KiB LoROM and runs the generated code on the
host. It needs Go 1.27.4 or newer, CMake 3.20 or newer, a native build tool
and C11 and C++20 compilers. It uses the runner in this checkout. No other
repository, ROM, display or audio device is required.

From the repository root, run the following commands.

```sh
cmake -S examples/counter -B build/counter -DCMAKE_BUILD_TYPE=Release
cmake --build build/counter --config Release
ctest --test-dir build/counter -C Release -V
```

Look for these three lines in the test output.

```text
WRAM[$0020] = 1
WRAM[$0020] = 2
WRAM[$0020] = 3
```

## How it works

1. [mkrom.go](mkrom.go) writes a synthetic cartridge image with a LoROM
   header. At `00:8000` a routine loads the byte at `$20`, clears carry,
   adds one, stores the result and returns with `RTS`.
2. [bank00.cfg](recomp/bank00.cfg) names the routine `Increment` and
   declares 8-bit accumulator and index registers on entry. At configure
   time [CMake](CMakeLists.txt) runs `snesbuild regen`. Inspect
   `build/counter/game/src/gen/bank00_v2.c` and
   `build/counter/game/recomp/funcs.h` to see what it generated.
3. [main.c](main.c) registers the [minimal game module](../../runtime/examples/minimal_game/README.md),
   initializes the runner and calls `Increment`. Each call uses
   `cpu_push_jsr_return_frame` to give `RTS` a valid return to the host.
   The executable checks the byte after every call and exits with an error
   if it differs from the expected value.

To try [compact generation](../../README.md#build-and-optimization-flags),
add `-DCOMPACT_CODE=ON` to the configure command and repeat the build and
test. Use `-DCOMPACT_CODE=OFF` to switch back. Reconfigure after editing
the generator. All generated game files stay under the build directory.

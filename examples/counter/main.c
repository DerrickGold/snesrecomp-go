#include <stdint.h>
#include <stdio.h>

#include "example_game.h"
#include "funcs.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/runtime.h"

int main(int argc, char **argv) {
    static uint8_t image[32 * 1024];
    if (argc != 2) {
        fprintf(stderr, "usage: counter PATH_TO_SYNTHETIC_ROM\n");
        return 1;
    }
    FILE *file = fopen(argv[1], "rb");
    if (!file) {
        perror(argv[1]);
        return 1;
    }
    int complete = fread(image, 1, sizeof image, file) == sizeof image &&
                   fgetc(file) == EOF && !ferror(file);
    fclose(file);
    if (!complete || ExampleRegisterGame() != SR_RESULT_OK ||
        !SnesInit(image, (int)sizeof image)) {
        fprintf(stderr, "Could not initialize the counter example\n");
        return 1;
    }

    // Reset starts in 8-bit mode, matching entry_mx:1,1 in bank00.cfg.
    cpu_state_init(&g_cpu, g_ram);
    g_ram[0x20] = 0;
    for (unsigned expected = 1; expected <= 3; ++expected) {
        // Pair the routine's RTS with a host return frame, just as JSR would.
        cpu_push_jsr_return_frame(&g_cpu);
        Increment(&g_cpu);
        unsigned actual = g_ram[0x20];
        printf("WRAM[$0020] = %u\n", actual);
        if (actual != expected) {
            fprintf(stderr, "Expected %u, got %u\n", expected, actual);
            SnesShutdown();
            return 1;
        }
    }
    SnesShutdown();
    return 0;
}

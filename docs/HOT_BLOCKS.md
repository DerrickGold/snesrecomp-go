# Choosing native exceptions for packed runs

When `-fpacked-runs` or `-Oz` packs frequently executed blocks, the smaller
program can take longer to run. Without `compact-hot-pcs.txt` in the config
directory the generator warns and continues. Start with [static
analysis](ANALYSIS_USAGE.md#inventorying-code-regions-before-paging). Use
execution counts only if you need additional evidence for the size/speed
trade-off. Unseen code stays eligible for packing. Counts never determine
reachability.

## Collect on a host

Include [hot_blocks.h](../runtime/include/snesrecomp/host/hot_blocks.h) in
a host test harness. It is header-only and adds no instrumentation to
ordinary builds. Use one collector per replay. With the standard runner,
keep full block tracing support (`SNESRECOMP_BLOCK_TRACE_MODE=SNESRECOMP_BLOCK_TRACE_FULL`)
and use the existing execution-block events. This C11 example assumes the
host has checked its runner API for `SR_RUNNER_CAP_EVENT_OBSERVERS`.

```c
#include <snesrecomp/runner.h>
#include <snesrecomp/host/hot_blocks.h>

void profile(const SnesRunnerApi *api, SrRunnerHandle *runner,
             void (*run_replay)(void), const char *path) {
    SrHotBlocks *counts = sr_hot_blocks_create(600);
    if (!counts) exit(EXIT_FAILURE);
    SrEventSubscription sub = {
        .struct_size = SR_EVENT_SUBSCRIPTION_V2_SIZE,
        .event_mask = SR_EVENT_MASK_EXECUTION_BLOCK,
        .callback = sr_hot_blocks_observe,
        .user_data = counts
    };
    uint64_t id;
    if (api->subscribe_events(runner, &sub, &id) != SR_RESULT_OK)
        exit(EXIT_FAILURE);
    run_replay();
    if (api->unsubscribe_events(runner, id) != SR_RESULT_OK)
        exit(EXIT_FAILURE);
    FILE *out = fopen(path, "w");
    if (!out) exit(EXIT_FAILURE);
    bool ok = sr_hot_blocks_write(counts, out);
    sr_hot_blocks_destroy(counts);
    if (fclose(out) != 0 || !ok) exit(EXIT_FAILURE);
}
```

Install and remove the subscription with producers stopped. If a port
owns an inline clock path that bypasses runner events, call
`sr_hot_blocks_count(counts, tick, token)` at each block entry in the host
wrapper, before forwarding the unchanged token to its usual checkpoint.
Choose one observation method to avoid double counting. The counter strips
the clock tag and preserves all 24 address bits, including RAM and mirrored
banks. It rejects backwards ticks and empty captures. Reset between replays
by creating a fresh collector.

Each output row contains a six-digit guest PC, peak hits divided by window
length, and total hits. With a span of 600, ticks 0–599 and 600–1199 are
separate windows. A partial final window uses the full denominator so a
single short burst cannot dominate the list. A host tick here means one
runner frame call, regardless of the number of pictures drawn. Measure
target performance with profiling disabled.

## Select and rebuild

```sh
v2regen hot-blocks --rate 1 build/intro.hot build/action.hot > build/native-pcs.txt &&
    mv build/native-pcs.txt recomp/compact-hot-pcs.txt
```

Use a fresh output path. Review the result before replacing hand-maintained
selections. The command takes the maximum rate across all windows and
captures for each PC. It also accepts older rows with decimal peak rates.
The default threshold keeps at least one execution per tick in any window.
Lowering it usually increases code size. Repeat `--exclude 018000-01800f`
or `--exclude 028000` before the filenames to omit inclusive ranges or
single PCs already handled by port hooks. Regenerate with compact mode and
compare both size and execution time on the target.

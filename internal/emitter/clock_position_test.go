package emitter

import "testing"

func TestClockWindowPositions(t *testing.T) {
	const enter = "    if (region_dp + cpu->X > 8100u || !sr_clock_window_open(real, 0x7e3a71u, &window)) return 0;"
	const branch = "        if (_Z == 1) { if (!sr_clock_window_next(&window, 0x02f006u, 2u, 96u + ((region_dp & 255u) ? 6u : 0u))) { result = 3u; goto finish; } goto node_3; }"
	const other = `    if (!sr_clock_window_open(real, 0x008000u, &window)) return 0;
    if (!sr_clock_window_open(real, 0x7e3a71u + 0, &window)) return 0;
    if (!sr_clock_window_next(&window, 0x02f006u + 0, 2u, 96u)) return 0;
    if (!sr_clock_window_next(&window, pc, 2u, 0x7e3a71u)) return 0;
    if (!sr_clock_window_next(&window, 0x02f006u, 4u, 96u)) return 0;
    if (!sr_clock_window_next(&other, 0x02f006u, 2u, 96u)) return 0;
    printf("!sr_clock_window_open(real, 0x7e3a71u, &window)");
/* !sr_clock_window_next(&window, 0x02f006u, 2u, 96u) */
// !sr_clock_window_next(&window, 0x02f006u, 2u, 96u)
#define DEMO !sr_clock_window_open(real, 0x7e3a71u, &window)
#define SAMPLE \
    if (!sr_clock_window_open(real, 0x7e3a71u, &window)) return 0;
`
	tags := map[uint32]uint8{0x7e3a71: 255, 0x02f006: 1}
	source := enter + "\n" + branch + "\n" + other + "    cpu_trace_block(cpu, 0x7E3A71);\n"
	want := "    if (region_dp + cpu->X > 8100u || !sr_clock_window_open(real, 0xFF7E3A71u, &window)) return 0;\n" +
		"        if (_Z == 1) { if (!sr_clock_window_next(&window, 0x0102F006u, 2u, 96u + ((region_dp & 255u) ? 6u : 0u))) { result = 3u; goto finish; } goto node_3; }\n" +
		other + "    cpu_trace_block_clocked(cpu, 0xFF7E3A71u);\n"
	if got := ClockPositions(source, tags); got != want {
		t.Fatalf("unsafe clock window change:\n%s", got)
	}
	if ClockPositions(source, nil) != source || ClockPositions(want, tags) != want {
		t.Fatal("clock window positions changed twice or without tags")
	}
}

func TestClockPositions(t *testing.T) {
	const native = "    cpu_trace_block(cpu, 0x7E3A71);"
	const packed = "    sr_compact_run_block(cpu, sr_compact_sequence_0123456789abcdef01234567, 0x02F006u);"
	const other = `    cpu_trace_block(cpu, 0x008000);
    cpu_trace_block(cpu, 0x7E3A71 + 0);
    cpu_trace_block(cpu, 0x7E3A71); /* annotation */
    cpu_trace_block(cpu, args->v0);
    cpu_trace_block(cpu, (owner_entry & 0xFFFFFFu));
    sr_compact_run_block(cpu, sr_compact_sequence_0123456789abcdef01234567, head_pc);
    sr_compact_run_block(cpu, other, 0x02F006u);
    sr_compact_run_block(cpu, sr_compact_sequence_0123456789abcdef01234567, 0x02F006u + 0);
    cpu_trace_block(cpu, 0x027E3A71);
    cpu_trace_block(cpu, 0x7e3a71u);
    printf("    cpu_trace_block(cpu, 0x7E3A71);");
/*
    cpu_trace_block(cpu, 0x7E3A71);
    sr_compact_run_block(cpu, sr_compact_sequence_0123456789abcdef01234567, 0x02F006u);
*/
// continued \
    cpu_trace_block(cpu, 0x7E3A71);
#define SAMPLE \
    cpu_trace_block(cpu, 0x7E3A71);
`
	tags := map[uint32]uint8{0x7e3a71: 255, 0x02f006: 1}
	source := native + "\n" + other + packed + "\n"
	want := "    cpu_trace_block_clocked(cpu, 0xFF7E3A71u);\n" + other +
		"    sr_compact_run_block_clocked(cpu, sr_compact_sequence_0123456789abcdef01234567, 0x0102F006u);\n"
	if got := ClockPositions(source, tags); got != want {
		t.Fatalf("unsafe position change:\n%s", got)
	}
	if ClockPositions(source, nil) != source || ClockPositions(want, tags) != want {
		t.Fatal("clock positions changed twice or without tags")
	}
}

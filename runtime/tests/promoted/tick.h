/* Included after every generated header by the promoted-body check. */
void check_tick(void);
#define WatchdogCheck() check_tick()

/* The harness stands in for the host at a poll too. */
void check_poll_wait(CpuState *cpu, uint32 resume, uint32 address, uint32 width);
#define cpu_poll_wait check_poll_wait

/* The ordinary body ends with a diagnostic where the decoder listed no
 * continuation for the live widths. A promoted body can have one. */
RecompReturn check_missing(RecompReturn result);
#undef sr_missing_mx_variant_warn
#define sr_missing_mx_variant_warn(...) check_missing((sr_missing_mx_variant_warn)(__VA_ARGS__))
/* The same goes for an index beyond the table the port declared. */
#undef cpu_trace_dispatch_oob
#define cpu_trace_dispatch_oob(...) check_missing((cpu_trace_dispatch_oob)(__VA_ARGS__))
/* And for a computed jump to where nothing was generated. */
#undef cpu_trace_unresolved_indirect_jump
#define cpu_trace_unresolved_indirect_jump(...) check_missing((cpu_trace_unresolved_indirect_jump)(__VA_ARGS__))

/* A trace of the whole program decides which variants can be left out. The
 * ordinary runs look for ways into those. */
void check_enter(uint32 pc_mx);
#undef sr_function_enter
#if !SNESRECOMP_COMPACT_SHIPPING
#define sr_function_enter(cpu, name, pc_mx, offset) (check_enter(pc_mx), (sr_function_enter)((cpu), (name), (pc_mx), (offset)))
#else
#define sr_function_enter(cpu, name, pc_mx, offset) (check_enter(pc_mx), sr_function_enter_unnamed((cpu), (offset)))
#define sr_promoted_enter(cpu, entry, ordinary, offset) \
    (check_enter(((entry)->pc_flags & 0xffffffu) | ((entry)->pc_flags >> 25 & 1u) << 24 | ((entry)->pc_flags >> 24 & 1u) << 25), \
     sr_promoted_enter((cpu), (entry), (ordinary), (offset)))
#endif

void check_widths(int agree);
#undef SR_BLOCK_WIDTHS
#define SR_BLOCK_WIDTHS(cpu, m, x) check_widths((cpu)->m_flag == (m) && (cpu)->x_flag == (x))

/* What promoted bodies get done: a block that ran to its end, and one that was
 * handed back with the reason. */
void check_block(uint32 key);
void check_back(uint32 key, int why);
#undef SR_PROMOTED_BLOCK
#define SR_PROMOTED_BLOCK(key) check_block(key)
#undef SR_PROMOTED_BACK
#define SR_PROMOTED_BACK(key, why) check_back(key, why)

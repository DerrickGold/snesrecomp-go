package codegen

import (
	"fmt"
	"math/bits"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// Both backends enter this private loop through an ordinary guest label.
// No guest call escapes it. Guest stack bytes are still ordinary WRAM, and
// remain visible to loads. Failed speculation resumes at the last safe checkpoint.
func (c *CompactCatalog) RegionHelper(p *regions.StatePlan) (string, error) {
	if p.Dispatch != nil {
		return c.DispatchHelper(p)
	}
	if p.Fill != nil {
		return c.FillHelper(p)
	}
	if p.Scatter != nil {
		return c.ScatterHelper(p)
	}
	var b strings.Builder
	var requires []string
	pb := fmt.Sprintf(" real->PB != 0x%02xu ||", p.Root.Address>>16)
	undo := p.UndoWords
	wide := false
	if a := p.Addresses; a != nil {
		if a.IndependentPB {
			pb = ""
		}
		if a.NoRetry {
			undo = 0
		}
		if a.WideUndo {
			undo *= 2
			wide = true
		}
	}
	const enabled = leafFastPath + "#if !SNESRECOMP_REVERSE_DEBUG && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n"
	b.WriteString(enabled)
	b.WriteString(`    extern bool g_tailcall_context_valid;
    CpuState *real = cpu;
    unsigned top = real->S;
`)
	fmt.Fprintf(&b, `    if (real->emulation || !real->ram || g_tailcall_context_valid ||
        (unsigned)g_recomp_stack_top >= kRuntimeRecompStackCapacity - %du ||
        top < %du || top >= 0x2000u || top > entry_s ||%s
        real->m_flag != %du || real->x_flag != %du || !sr_unobserved_wram(0)) return 0;
`, p.MaxDepth, max(p.StackBytes, 3), pb, p.Root.M, p.Root.X)
	regionEntryAddresses(&b, p)
	if p.Algorithm != nil {
		if p.Algorithm.MirrorDB {
			b.WriteString("    if (real->DB & 0x40u) return 0;\n")
		}
		if end := p.Algorithm.DirectEnd; end > 0 {
			fmt.Fprintf(&b, "    if (real->D > 0x%xu) return 0;\n", 0x2000-end)
		}
		if p.Algorithm.NonzeroX {
			b.WriteString("    if (!real->X) return 0;\n")
		}
		if p.Algorithm.Math {
			b.WriteString("    if (!sr_unobserved_wram(1)) return 0;\n")
		}
	}
	if p.Binary {
		b.WriteString("    if (real->_flag_D) return 0;\n")
	}
	if p.Root.X != 0 {
		b.WriteString("    if ((real->X | real->Y) > 255u) return 0;\n")
	}
	// Share the invariant machine and bank tests independently of the
	// ranges. Range constants would otherwise create a gate per region.
	if p.Recovery != nil && p.Addresses != nil {
		b.WriteString("    return 1;\n#endif\n#endif\n    (void)cpu; (void)entry_s; return 0;\n")
		gate := c.helper("region_gate", "int", "CpuState *cpu, uint16 entry_s", b.String())
		requires = append(requires, gate)
		b.Reset()
		b.WriteString(enabled)
		fmt.Fprintf(&b, "    if (!%s(cpu, entry_s)) return 0;\n    CpuState *real = cpu;\n", gate)
		if p.StackBytes > 0 {
			b.WriteString("    unsigned top = real->S;\n")
		}
		regionWindows(&b, p.Addresses.Entry, "real", "return 0")
	}
	savedReturn := ", saved_returned"
	traversal := p.Traversal != nil
	if traversal {
		savedReturn = ""
		traversalEntry(&b, p)
	}
	fmt.Fprintf(&b, `#ifdef SNESRECOMP_REGION_TEST
    extern int sr_test_region(uint32, int, uint32, unsigned, unsigned, unsigned, unsigned);
    const uint32 root = 0x%06xu;
    if (!sr_test_region(root, 0, 0, 0, 0, 0, 0)) return 0;
#endif

    unsigned committed = 0, complete = 0, returned = real->host_return_valid%s;
`, p.Root.Address, savedReturn)
	if p.StackBytes > 0 && traversal {
		b.WriteString("    uint8 *low = real->ram + top + 1u;\n")
	} else if p.StackBytes > 0 {
		fmt.Fprintf(&b, "    uint8 *low = real->ram + top + 1u, image[%d];\n", p.StackBytes)
	}
	if undo > 0 {
		fmt.Fprintf(&b, "    uint32 undo[%d]; unsigned used;\n", undo)
	}
	if p.Algorithm != nil {
		b.WriteString("    uint8 *const region_ram = real->ram; const unsigned region_dp = real->D;\n    (void)region_ram; (void)region_dp;\n")
	}
	if p.Algorithm != nil && p.Algorithm.Products {
		b.WriteString("    uint8 multiplier = 0; uint16 product = 0; unsigned accesses = 0;\n")
	}
	b.WriteString(beginState(p.Inputs, fmt.Sprint(p.Root.M), fmt.Sprint(p.Root.X), !traversal))
	b.WriteString("    for (;;) {\n")
	if p.Algorithm != nil && p.Algorithm.Chain {
		b.WriteString("        if (0) goto repeat;\n")
	}
	snapshot := func() {
		b.WriteString(`        saved = state;
        saved_returned = returned;
`)
		if p.StackBytes > 0 {
			b.WriteString("        memcpy(image, low - sizeof image, sizeof image);\n")
		}
		if undo > 0 {
			b.WriteString("        used = 0;\n")
		}
	}
	if traversal {
		traversalWindows(&b, p, p.Traversal.Iteration, "cpu", "goto retry")
		if len(p.Traversal.Iteration) == 0 {
			b.WriteString("        (void)committed;\n")
		}
	} else {
		snapshot()
	}
	if p.Addresses != nil {
		regionWindows(&b, p.Addresses.Iteration, "cpu", "goto retry")
	}
	for i, n := range p.Blocks {
		if i != 0 {
			fmt.Fprintf(&b, "    rs_%d: ;\n", i)
		}
		if p.Recovery != nil {
			if id := p.Recovery.Restarts[i]; id != 0 {
				snapshot()
				fmt.Fprintf(&b, "        committed = %du;\n", id+1)
			}
		}
		depth := n.StackIn
		for index, ins := range n.Body {
			if len(ins) == 0 {
				continue
			}
			if op, ok := ir.CallStackOp(ins); ok {
				writeRegisterStack(&b, op, &depth)
				continue
			}
			x := p.Root.X
			if p.Algorithm != nil {
				x = n.XWidths[index]
			}
			// Each instruction gets a private C scope. Value IDs from the
			// decoder are local names, not part of the region's identity.
			// Keep operation indices for all address proofs and recovery edges.
			if c.Semantic.ShareRegionBodies {
				ins = ir.CanonicalValues(ins)
			}
			if err := regionInstruction(&b, ins, n.Widths[index], x, p.StackBytes != 0, p.Addresses, i, index, p.Algorithm != nil, false); err != nil {
				return "", err
			}
		}
		if depth != n.StackOut {
			return "", fmt.Errorf("region stack at %06x", n.PC)
		}
		if n.CallBytes != 0 {
			word := uint16(n.Last) + uint16(n.CallBytes)
			if n.CallBytes == 3 {
				fmt.Fprintf(&b, "        low[-%d] = 0x%02xu;\n", depth+1, n.Last>>16)
			}
			depth += n.CallBytes
			fmt.Fprintf(&b, "        low[-%d] = 0x%02xu; low[-%d] = 0x%02xu;\n", depth-1, word>>8, depth, byte(word))
		}
		if n.Return {
			b.WriteString("        returned = 1;\n")
		}
		called := 0
		if n.CallBytes > 0 {
			called = n.Depth + 1
		}
		fmt.Fprintf(&b, "#ifdef SNESRECOMP_REGION_TEST\n        sr_test_region(root, 1, 0x%06xu, %d, %d, %d, %d);\n#endif\n", n.Last, called, n.LocalWrites, n.RemovedWrites, n.CrossBlockWrites)
		edge := func(i int) string {
			if i <= regions.Leave && len(p.Exits) != 0 {
				return fmt.Sprintf("cpu_trace_block(real, 0x%06xu); complete = %d; goto finish;", n.PC, 1+regions.Leave-i)
			}
			switch i {
			case regions.Retry:
				return "goto retry;"
			case regions.Leave:
				return fmt.Sprintf("cpu_trace_block(real, 0x%06xu); complete = 1; goto finish;", n.PC)
			case 0:
				return "goto repeat;"
			default:
				return fmt.Sprintf("goto rs_%d;", i)
			}
		}
		if n.Branch != nil {
			fmt.Fprintf(&b, "        if (%s == %d) { %s }\n", regName(n.Branch.Flag), n.Branch.TakeIf, edge(n.Taken))
		}
		fmt.Fprintf(&b, "        %s\n", edge(n.Next))
	}
	b.WriteString(`    repeat:
#ifdef SNESRECOMP_REGION_TEST
        sr_test_region(root, 2, 0, 0, 0, 0, 0);
#endif
        committed = 1;
    }
`)
	if !traversal || len(p.Traversal.Iteration) > 0 {
		b.WriteString(`    retry:
#ifdef SNESRECOMP_REGION_TEST
        sr_test_region(root, 3, 0, 0, 0, 0, 0);
#endif
`)
		if wide {
			b.WriteString(`        while (used) {
            uint32 u = undo[--used];
            uint32 a = undo[--used];
            if (a & 0x20000u) sr_write_wram16(real, a & 0x1ffffu, (uint16)(u >> 16));
            else sr_write_wram8(real, a, (uint8)(u >> 16));
        }
`)
		} else if undo > 0 {
			b.WriteString(`        while (used) {
            uint32 u = undo[--used];
            if (u & 0x8000u) sr_write_wram16(real, u & 0x1fffu, (uint16)(u >> 16));
            else sr_write_wram8(real, u & 0x1fffu, (uint8)(u >> 16));
        }
`)
		}
		if p.StackBytes > 0 && !traversal {
			b.WriteString("        memcpy(low - sizeof image, image, sizeof image);\n")
		}
		b.WriteString(`
        if (!committed) return 0;
`)
		if !traversal {
			b.WriteString(`        state = saved;
        returned = saved_returned;
`)
		}
	}
	if p.Recovery != nil && len(p.Recovery.Restarts) != 0 {
		b.WriteString("        complete = committed - 1u;\n")
	}
	b.WriteString("    finish:\n")
	if p.Algorithm != nil && p.Algorithm.Products {
		b.WriteString("        if (accesses) sr_commit_multiply(multiplier, product, accesses);\n")
	}
	fmt.Fprintf(&b, "#ifdef SNESRECOMP_REGION_TEST\n        sr_test_region(root, 4, complete, 0, %d, 0, 0);\n#endif\n", bits.OnesCount16(uint16(p.Outputs)))
	if len(p.Exits) == 0 || p.Kind == "" && p.Recovery != nil {
		b.WriteString(CommitState(p.Outputs))
	} else {
		// A retry after a completed iteration needs the entire snapshot.
		// Each normal edge commits only its own dirty, live fields.
		b.WriteString("        switch (complete) {\n")
		for i, to := range p.Exits {
			fmt.Fprintf(&b, "        case %d:\n%s          break;\n", i+1, CommitState(ir.CPUFields(to.Dirty)))
		}
		b.WriteString("        default:\n" + CommitState(p.Outputs) + "          break;\n        }\n")
	}
	b.WriteString(`        real->host_return_valid = (uint8)returned;
        return complete;
      }
#endif
#endif
    (void)cpu; (void)entry_s;
    return 0;
`)
	name := c.helper("region_state", "int", "CpuState *cpu, uint16 entry_s", b.String(), requires...)
	c.mu.Lock()
	p.Helper = name
	c.mu.Unlock()
	if p.MultiExit {
		c.NoteSemantic("REGION_MULTI_EXIT", p.Root.Address)
	}
	if p.Memory != nil {
		if p.Memory.Countdown != nil {
			c.NoteSemantic("REGION_COUNTDOWN", p.Root.Address)
		}
		if p.Memory.LocalState {
			c.NoteSemantic("REGION_STACK", p.Root.Address)
		}
	}
	c.NoteSemantic("REGION_STATE", p.Root.Address)
	return name, nil
}

// Both packed and native entries use the same post-liveness operation indices.
func regionInstruction(b *strings.Builder, ins []ir.Op, m, x uint8, stack bool, plan *regions.AddressPlan, block, index int, local, dispatch bool) error {
	b.WriteString("        {\n")
	for i, raw := range ins {
		name := fmt.Sprintf("addr%d", i)
		access := plan.Access(block, index, i)
		var lines []string
		var err error
		if dispatch && dispatchMemory(b, raw, name) {
			continue
		}
		if local && !access.BusRead && !access.Hardware && algorithmMemory(b, raw, name) {
			continue
		}
		switch op := raw.(type) {
		case ir.Read:
			if access.LocalProduct {
				fmt.Fprintf(b, "          %s %s = (%s)(product >> %d); ++accesses;\n", ctype(op.Width), valueName(op.Out), ctype(op.Width), (op.Seg.Offset-0x4216)*8)
				continue
			}
			if access.Hardware {
				fmt.Fprintf(b, "          %s %s = cpu_read%d(real,%s,0x%xu);\n", ctype(op.Width), valueName(op.Out), 8*op.Width, mathBank(op.Seg), op.Seg.Offset)
				continue
			}
			if access.Preloaded && access.BusRead {
				regionAddress(b, op.Seg, op.Width, name, false, stack, plan, access)
				ptr := memoryPointer(op.Seg.Offset, op.Seg.Kind == ir.DPIndirectLong)
				bank := "real->DB"
				if op.Seg.Kind == ir.DPIndirectLong {
					bank = "(uint8)(" + name + " >> 16)"
				}
				fmt.Fprintf(b, "          %s %s = %s_table ? cpu_read%d(real, %s, (uint16)%s) : sr_read_wram%d(real, %s);\n", ctype(op.Width), valueName(op.Out), ptr, op.Width*8, bank, name, op.Width*8, name)
				continue
			}
			if access.BusRead && op.Seg.Offset >= 0x8000 {
				traversalRead(b, op, name)
				continue
			}
			regionAddress(b, op.Seg, op.Width, name, false, stack, plan, access)
			if access.BusRead {
				fmt.Fprintf(b, "          %s %s = cpu_read%d(real, real->DB, (uint16)%s);\n", ctype(op.Width), valueName(op.Out), 8*op.Width, name)
				continue
			}
			fmt.Fprintf(b, "          %s %s = sr_read_wram%d(real, %s);\n", ctype(op.Width), valueName(op.Out), 8*op.Width, name)
		case ir.Write:
			if access.LocalProduct {
				if op.Seg.Offset == 0x4202 {
					fmt.Fprintf(b, "          multiplier = (uint8)%s; ++accesses;\n", valueName(op.Src))
				} else {
					fmt.Fprintf(b, "          product = (uint16)(multiplier * (uint8)%s); ++accesses;\n", valueName(op.Src))
				}
				continue
			}
			if access.Hardware {
				fmt.Fprintf(b, "          cpu_write8(real,%s,0x%xu,(uint8)%s);\n", mathBank(op.Seg), op.Seg.Offset, valueName(op.Src))
				continue
			}
			regionAddress(b, op.Seg, op.Width, name, true, stack, plan, access)
			fmt.Fprintf(b, "          sr_write_wram%d(real, %s, (%s)%s);\n", 8*op.Width, name, ctype(op.Width), valueName(op.Src))
		case ir.IncMem:
			regionAddress(b, op.Seg, op.Width, name, true, stack, plan, access)
			old := "(undo[used - 1u] >> 16)"
			if plan != nil && plan.NoRetry {
				old = fmt.Sprintf("sr_read_wram%d(real, %s)", 8*op.Width, name)
			}
			fmt.Fprintf(b, "          %s v = (%s)(%s + (%d));\n          sr_write_wram%d(real, %s, v);\n", ctype(op.Width), ctype(op.Width), old, op.Delta, 8*op.Width, name)
			lines = setNZNoP("v", op.Width)
		case ir.RepFlags, ir.SepFlags:
			var mask, value uint8
			switch v := raw.(type) {
			case ir.RepFlags:
				mask = v.Mask
			case ir.SepFlags:
				mask, value = v.Mask, 1
			}
			if mask&1 != 0 {
				fmt.Fprintf(b, "          cpu->_flag_C = %d;\n", value)
			}
			if mask&0x20 != 0 {
				m = value
				fmt.Fprintf(b, "          cpu->m_flag = %d;\n", m)
			}
			if mask&0x10 != 0 && value != x {
				x = value
				fmt.Fprintf(b, "          cpu->x_flag = %d;\n", x)
				if x != 0 {
					b.WriteString("          cpu->X &= 255u; cpu->Y &= 255u;\n")
				}
			}
			xbit := ""
			if x != 0 {
				xbit = "CPU_P_X | "
			}
			fmt.Fprintf(b, `          cpu->P = (uint8)((cpu->_flag_N ? CPU_P_N : 0) | (cpu->_flag_V ? CPU_P_V : 0) |
              %s(cpu->m_flag ? CPU_P_M : 0) | (real->_flag_D ? CPU_P_D : 0) | (real->_flag_I ? CPU_P_I : 0) |
              (cpu->_flag_Z ? CPU_P_Z : 0) | (cpu->_flag_C ? CPU_P_C : 0));
`, xbit)
		case ir.ExchangeAccumulatorBytes, ir.Nop:
			lines, err = EmitOperation(nil, raw)
		default:
			lines, err = WRAMInstruction([]ir.Op{raw}, m, x)
		}
		if err != nil {
			return err
		}
		for _, line := range lines {
			fmt.Fprintf(b, "          %s\n", line)
		}
	}
	b.WriteString("        }\n")
	return nil
}

func mathBank(s ir.SegRef) string {
	if s.Bank == nil {
		return "real->DB"
	}
	return fmt.Sprintf("0x%02xu", *s.Bank)
}

// A closed algorithm cannot change D or replace the guest RAM. Snapshot
// those bases, not the contents. Each read still sees every preceding store
// including aliases from another field or from the guest stack.
func algorithmMemory(b *strings.Builder, raw ir.Op, name string) bool {
	var s ir.SegRef
	var w int
	switch v := raw.(type) {
	case ir.Read:
		s, w = v.Seg, v.Width
	case ir.Write:
		s, w = v.Seg, v.Width
	case ir.IncMem:
		s, w = v.Seg, v.Width
	case ir.BitSetMem:
		s, w = v.Seg, v.Width
	case ir.BitClearMem:
		s, w = v.Seg, v.Width
	default:
		return false
	}
	addr := wramOffset(s)
	if s.Kind == ir.Direct {
		addr = "region_dp + " + addr
	}
	fmt.Fprintf(b, "          const unsigned %s = %s;\n", name, addr)
	read := lookupLoad("region_ram", name, w)
	var rhs string
	switch v := raw.(type) {
	case ir.Read:
		fmt.Fprintf(b, "          %s %s = %s;\n", ctype(w), valueName(v.Out), read)
		return true
	case ir.Write:
		rhs = valueName(v.Src)
	case ir.IncMem:
		fmt.Fprintf(b, "          %s v = (%s)(%s + (%d));\n", ctype(w), ctype(w), read, v.Delta)
		for _, line := range setNZNoP("v", w) {
			fmt.Fprintf(b, "          %s\n", line)
		}
		rhs = "v"
	case ir.BitSetMem, ir.BitClearMem:
		op := "|"
		if _, clear := raw.(ir.BitClearMem); clear {
			op = "& ~"
		}
		fmt.Fprintf(b, "          %s old = %s;\n          cpu->_flag_Z = ((old & cpu->A) == 0);\n", ctype(w), read)
		rhs = "old " + op + " cpu->A"
	}
	fmt.Fprintf(b, "          region_ram[%s] = (uint8)(%s);\n", name, rhs)
	if w == 2 {
		fmt.Fprintf(b, "          region_ram[%s + 1u] = (uint8)((%s) >> 8);\n", name, rhs)
	}
	return true
}

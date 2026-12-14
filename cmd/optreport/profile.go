package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type window struct {
	Start   int64 `json:"start"`
	End     int64 `json:"end"`
	Entries int64 `json:"entries"`
	Returns int64 `json:"returns"`
}

type calls struct {
	Entries    int64 `json:"entries"`
	Zero       int64 `json:"zero"`
	One        int64 `json:"one"`
	Other      int64 `json:"other"`
	Unfinished int64 `json:"unfinished"`
}

func (c *calls) add(o calls, sign int64) {
	c.Entries += sign * o.Entries
	c.Zero += sign * o.Zero
	c.One += sign * o.One
	c.Other += sign * o.Other
	c.Unfinished += sign * o.Unfinished
}

type counters struct {
	Steps  int64 `json:"steps"`
	Jumps  int64 `json:"jumps"`
	Model  int64 `json:"model"`
	Reads  int64 `json:"reads"`
	Stores int64 `json:"stores"`
	IMiss  int64 `json:"imiss"`
	RMiss  int64 `json:"rmiss"`
	WMiss  int64 `json:"wmiss"`
}

func (c *counters) add(o counters, sign int64) {
	c.Steps += sign * o.Steps
	c.Jumps += sign * o.Jumps
	c.Model += sign * o.Model
	c.Reads += sign * o.Reads
	c.Stores += sign * o.Stores
	c.IMiss += sign * o.IMiss
	c.RMiss += sign * o.RMiss
	c.WMiss += sign * o.WMiss
}

// Read only the required numeric columns. Extra profiler columns and
// column order are independent of this tool.
func rows(file, columns string, visit func([]int64) error) error {
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	r := csv.NewReader(in)
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	fields := strings.Fields(columns)
	indexes := make([]int, len(fields))
	for i, key := range fields {
		indexes[i] = slices.Index(header, key)
		if indexes[i] < 0 {
			return fmt.Errorf("%s: missing column %s", file, key)
		}
	}
	values := make([]int64, len(indexes))
	for line := 2; ; line++ {
		record, err := r.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		for i, col := range indexes {
			values[i], err = strconv.ParseInt(record[col], 10, 64)
			if err != nil || values[i] < 0 {
				return fmt.Errorf("%s:%d: invalid %s %q", file, line, fields[i], record[col])
			}
		}
		if err := visit(values); err != nil {
			return fmt.Errorf("%s:%d: %w", file, line, err)
		}
	}
}

func (s *summary) profile(dir string) error {
	err := rows(filepath.Join(dir, "profile.csv"), "start end entries returns", func(v []int64) error {
		if s.Window != nil || v[1] <= v[0] || v[2] != v[1]-v[0] || v[2] != v[3] {
			return fmt.Errorf("expected one complete guest window")
		}
		s.Window = &window{v[0], v[1], v[2], v[3]}
		return nil
	})
	if err != nil {
		return err
	}
	if s.Window == nil {
		return fmt.Errorf("missing guest window")
	}
	pending := map[int64]*symbol{}
	for _, h := range s.Helpers {
		pending[int64(h.PC)] = h
	}
	err = rows(filepath.Join(dir, "returns.csv"), "pc entries zero one other inclusive_steps inclusive_model", func(v []int64) error {
		h := pending[v[0]]
		if h == nil {
			return fmt.Errorf("unknown or duplicate watched PC %08x, check nm file", v[0])
		}
		delete(pending, v[0])
		h.Calls = calls{v[1], v[2], v[3], v[4], v[1] - v[2] - v[3] - v[4]}
		if h.Calls.Unfinished < 0 {
			return fmt.Errorf("more returns than entries for %s", h.Name)
		}
		h.InclusiveSteps, h.InclusiveModel = v[5], v[6]
		return nil
	})
	if err != nil {
		return err
	}
	if len(pending) != 0 {
		return fmt.Errorf("missing %d watched symbols, check image and watch list", len(pending))
	}
	// Both phases are part of the guest update. Only charge the contiguous
	// address range of each function. Its callees have their own rows.
	entries := map[*symbol]int64{}
	err = rows(filepath.Join(dir, "sites.csv"), "pc steps jumps model reads stores imiss rmiss wmiss", func(v []int64) error {
		if v[0] > 0xffffffff {
			return fmt.Errorf("invalid instruction address")
		}
		pc := uint32(v[0])
		c := counters{v[1], v[2], v[3], v[4], v[5], v[6], v[7], v[8]}
		s.Overall.add(c, 1)
		i := sort.Search(len(s.Helpers), func(i int) bool { return s.Helpers[i].PC > pc }) - 1
		if i >= 0 {
			h := s.Helpers[i]
			if pc == h.PC {
				entries[h] += c.Steps
			}
			if pc-h.PC < h.Size {
				h.Exclusive.add(c, 1)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if s.Overall.Steps == 0 {
		return fmt.Errorf("empty ARM9 profile")
	}
	for _, h := range s.Helpers {
		if entries[h] != h.Calls.Entries {
			return fmt.Errorf("%s: instruction and return observers disagree on entries (%d vs %d)", h.Name, entries[h], h.Calls.Entries)
		}
	}
	return nil
}

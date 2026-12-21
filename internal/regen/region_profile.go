package regen

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
	"io"
	"os"
)

func loadRegionProfile(path, rom string) (*regions.Profile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	image, err := os.ReadFile(rom)
	if err != nil {
		return nil, err
	}
	return parseRegionProfile(data, fmt.Sprintf("%x", sha256.Sum256(image)))
}

func parseRegionProfile(data []byte, hash string) (*regions.Profile, error) {
	var file struct {
		Version int
		ROM     string `json:"rom_sha256"`
		Limit   int
		Sites   []struct {
			PC   *uint32
			M, X *uint8
			Hits uint32
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF || file.Version != 1 || file.Limit <= 0 || len(file.Sites) == 0 {
		return nil, fmt.Errorf("expected one version 1 profile with positive limit and sites")
	}
	if file.ROM != hash {
		return nil, fmt.Errorf("ROM SHA-256 mismatch")
	}
	profile := &regions.Profile{Limit: file.Limit, Hits: map[ir.HandlerKey]uint32{}}
	for i, s := range file.Sites {
		if s.PC == nil || s.M == nil || s.X == nil || *s.PC > 0xffffff || *s.M > 1 || *s.X > 1 || s.Hits == 0 {
			return nil, fmt.Errorf("invalid header at sites[%d]", i)
		}
		k := ir.HandlerKey{Address: *s.PC, M: *s.M, X: *s.X}
		if profile.Hits[k] != 0 {
			return nil, fmt.Errorf("duplicate header at sites[%d]", i)
		}
		profile.Hits[k] = s.Hits
	}
	return profile, nil
}

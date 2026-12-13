package buildinfo

import (
	"runtime"
	"runtime/debug"
	"testing"
)

func TestVersion(t *testing.T) {
	tagged := &debug.BuildInfo{
		Main:     debug.Module{Version: "v1.2.3"},
		Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc123"}},
	}
	dirty := &debug.BuildInfo{
		Main:     debug.Module{Version: "v1.2.3+dirty"},
		Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc123"}, {Key: "vcs.modified", Value: "true"}},
	}
	for _, tc := range []struct {
		info                    *debug.BuildInfo
		version, revision, want string
	}{
		{nil, "", "", "dev (revision unknown"},
		{&debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "", "", "dev (revision unknown"},
		{tagged, "", "", "v1.2.3 (revision abc123"},
		{dirty, "", "", "v1.2.3 (revision abc123, dirty"},
		{tagged, "v2.0.0", "", "v2.0.0 (revision abc123"},
		{nil, "v2.0.0", "def456", "v2.0.0 (revision def456"},
	} {
		want := "tool " + tc.want + ", " + runtime.GOOS + "/" + runtime.GOARCH + ")"
		if got := format("tool", tc.version, tc.revision, tc.info); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

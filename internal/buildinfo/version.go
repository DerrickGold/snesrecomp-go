// Package buildinfo formats the version embedded by Go in both command-line tools.
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

// String uses build metadata, never the current working directory. Release
// builds from source archives can supply either value with -ldflags -X.
func String(tool, version, revision string) string {
	info, _ := debug.ReadBuildInfo()
	return format(tool, version, revision, info)
}

func format(tool, version, revision string, info *debug.BuildInfo) string {
	var dirty bool
	if info != nil {
		if version == "" {
			version = info.Main.Version
		}
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if revision == "" {
					revision = setting.Value
				}
			case "vcs.modified":
				dirty = setting.Value == "true"
			}
		}
	}
	if strings.HasSuffix(version, "+dirty") {
		dirty = true
		version = strings.TrimSuffix(version, "+dirty")
	}
	if version == "" || version == "(devel)" {
		version = "dev"
	}
	if revision == "" {
		revision = "unknown"
	}
	if dirty {
		revision += ", dirty"
	}
	return fmt.Sprintf("%s %s (revision %s, %s/%s)", tool, version, revision, runtime.GOOS, runtime.GOARCH)
}

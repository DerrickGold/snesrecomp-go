package emitter

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// perFile calls scan once for each file, on as many cores as Go may use, and
// returns the results in the order of files. Scanning generated C takes most
// of the time of a sharing pass and no file needs another one for it. A caller
// merges the parts in order, so its output does not depend on the timing.
func perFile[T any](files []string, scan func(file string) T) []T {
	out := make([]T, len(files))
	var next atomic.Int64
	var wait sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(files)) {
		wait.Go(func() {
			for i := next.Add(1) - 1; i < int64(len(files)); i = next.Add(1) - 1 {
				out[i] = scan(files[i])
			}
		})
	}
	wait.Wait()
	return out
}

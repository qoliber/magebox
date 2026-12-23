package php

import (
	"sync"
	"syscall"
)

// maxFPMOpenFiles caps the open-file limit PHP-FPM masters start with.
const maxFPMOpenFiles = 65536

var raiseFileLimitOnce sync.Once

// raiseChildFileLimit lets PHP-FPM masters started from here open enough
// files. A master holds a socket per pool and pipes per worker: about 60
// projects on one PHP version need more than 1024 files, the soft limit a
// terminal or a systemd user session often sets, and the master then dies
// ("Too many open files") and every site on that version returns 502.
//
// Go raises its own soft limit to the hard limit at startup but gives child
// processes back the original soft limit, unless the program sets the limit
// itself. Setting it here, to the hard limit capped at maxFPMOpenFiles,
// makes the masters inherit it. Without permission to raise it, nothing
// changes.
func raiseChildFileLimit() {
	raiseFileLimitOnce.Do(func() {
		var lim syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
			return
		}
		target := lim.Max
		if target > maxFPMOpenFiles {
			target = maxFPMOpenFiles
		}
		lim.Cur = target
		_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim)
	})
}

//go:build darwin || linux

package context

import (
	"runtime"
	"syscall"
	"time"
)

func contextBenchmarkUsage() contextWorldUsage {
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) != nil {
		return contextWorldUsage{}
	}
	rss := int64(usage.Maxrss)
	if runtime.GOOS == "linux" {
		rss *= 1024
	}
	return contextWorldUsage{
		valid: true, cpu: time.Duration(usage.Utime.Nano() + usage.Stime.Nano()),
		readBlocks: int64(usage.Inblock), writtenBlocks: int64(usage.Oublock), peakRSS: rss,
	}
}

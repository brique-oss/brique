//go:build !darwin && !linux

package context

func contextBenchmarkUsage() contextWorldUsage { return contextWorldUsage{} }

//go:build !linux && !darwin && !windows

package feedback

func kernelRelease() string { return "" }

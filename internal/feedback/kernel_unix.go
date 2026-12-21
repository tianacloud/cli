//go:build linux || darwin

package feedback

import "golang.org/x/sys/unix"

func kernelRelease() string {
	var info unix.Utsname
	if unix.Uname(&info) != nil {
		return ""
	}
	return unix.ByteSliceToString(info.Release[:])
}

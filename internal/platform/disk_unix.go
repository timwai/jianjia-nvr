//go:build darwin || linux

package platform

import "golang.org/x/sys/unix"

func freeSpace(name string) (uint64, error) {
	var st unix.Statfs_t
	if e := unix.Statfs(name, &st); e != nil {
		return 0, e
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

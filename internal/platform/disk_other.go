//go:build !darwin && !linux && !windows

package platform

import "errors"

func freeSpace(name string) (uint64, error) {
	return 0, errors.New("disk availability unsupported on this platform")
}

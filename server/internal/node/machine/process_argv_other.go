//go:build !linux && !darwin && !windows

package machine

import "errors"

func ReadProcessArgv(int) ([]string, error) {
	return nil, errors.New("authoritative process arguments unsupported on this platform")
}

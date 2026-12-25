//go:build !unix && !windows

package knowledge

import "errors"

// Writing needs a lock this platform does not offer. With no writer, readers need none.
func tryLock(_ string, exclusive bool) (release func(), held bool, err error) {
	if exclusive {
		return nil, false, errors.New("knowledge repository locking is unavailable on this platform")
	}
	return func() {}, true, nil
}

//go:build !linux && !darwin && !windows

package processtable

import (
	"context"
	"errors"
)

// List: no process table here.
func List(context.Context) (map[int]Process, error) {
	return nil, errors.New("no process table on this system")
}

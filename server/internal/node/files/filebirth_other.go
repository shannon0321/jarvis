//go:build !darwin && !linux && !windows

package files

import (
	"os"
	"time"
)

// BirthTime: this system's file times say nothing of when a file was made.
func BirthTime(string, os.FileInfo) (time.Time, bool) { return time.Time{}, false }

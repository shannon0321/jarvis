//go:build !unix

package noderunner

import "os"

func fileID(os.FileInfo) uint64 { return 0 }

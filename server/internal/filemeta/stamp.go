package filemeta

import (
	"fmt"
	"os"
)

// Stamp fingerprints the last modification time and size of a file.
func Stamp(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "-;"
	}
	return fmt.Sprintf("%d.%d;", st.ModTime().UnixNano(), st.Size())
}

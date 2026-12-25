package filemeta

import (
	"os"
)

func Exists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

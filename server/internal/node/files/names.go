package files

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// ReserveNumbered creates an empty file for name in dir, or with keep the first free "stem 2.ext", "stem 3.ext"…
// as Finder names a copy; without keep a taken name is CodeExists.
func ReserveNumbered(dir, name string, keep bool) (string, error) {
	stem, ext := SplitName(name)
	for i := 1; i < 1000; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s %d%s", stem, i, ext)
		}
		p := filepath.Join(dir, n)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_ = f.Close()
			return p, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if !keep {
			return "", ExistsError(name)
		}
	}
	return "", fmt.Errorf("no free name for %s", name)
}

var plainExt = lazyre.New(`^\.[\p{L}\p{N}]{1,12}$`)

// SplitName splits off the extension and shortens the stem so the full name stays well under 255 bytes.
func SplitName(name string) (stem, ext string) {
	lower := strings.ToLower(name)
	for _, c := range [...]string{".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst"} {
		if strings.HasSuffix(lower, c) && len(name) > len(c) {
			stem, ext = name[:len(name)-len(c)], name[len(name)-len(c):]
		}
	}
	if ext == "" {
		ext = filepath.Ext(name)
		stem = strings.TrimSuffix(name, ext)
		if stem == "" || !plainExt.MatchString(ext) { // ".env", "notes. final", "a.._b"
			stem, ext = name, ""
		}
	}
	const maxStem = 180
	for len(stem) > maxStem {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	return stem, ext
}

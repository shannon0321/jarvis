package osproc

import (
	"io"
	"os"
)

// NativeExecutable: path is a regular file holding a Mach-O or ELF program.
func NativeExecutable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return false
	}
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	switch string(magic[:]) {
	case "\x7fELF",
		"\xfe\xed\xfa\xce", "\xce\xfa\xed\xfe", "\xfe\xed\xfa\xcf", "\xcf\xfa\xed\xfe", // Mach-O, 32 and 64 bit
		"\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf": // universal
		return true
	}
	return false
}

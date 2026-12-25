package filemeta

import (
	"bufio"
	"bytes"
	"errors"
)

const receiptLineLimit = 8 << 20

// ReadReceiptLine returns br's next line without its newline: nil when it is longer than receiptLineLimit. err is the last read's;
// io.EOF with a line is a last line without a newline (possibly still being written).
func ReadReceiptLine(br *bufio.Reader) ([]byte, error) {
	b, err := br.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		return bytes.TrimSuffix(b, []byte("\n")), err
	}
	l := append([]byte(nil), b...) // copied: the next read reuses b
	for errors.Is(err, bufio.ErrBufferFull) {
		b, err = br.ReadSlice('\n')
		if l != nil && len(l)+len(b) <= receiptLineLimit {
			l = append(l, b...)
		} else {
			l = nil
		}
	}
	return bytes.TrimSuffix(l, []byte("\n")), err
}

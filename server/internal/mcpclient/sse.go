package mcpclient

import (
	"bytes"
	"errors"
	"io"
)

func receiveSSE(r io.Reader, handle func(message) (bool, error)) (message, error) {
	scanner := newFrameScanner(r)
	scanner.Split(sseLineSplitter())
	var data []byte
	for first := true; scanner.Scan(); first = false {
		line := scanner.Bytes()
		if first {
			line = bytes.TrimPrefix(line, []byte{0xef, 0xbb, 0xbf})
		}
		if len(line) == 0 {
			if len(data) == 0 {
				continue
			}
			m, err := decode(bytes.TrimSuffix(data, []byte{'\n'}))
			if err != nil {
				return message{}, err
			}
			done, err := handle(m)
			if err != nil || done {
				return m, err
			}
			data = data[:0]
			continue
		}
		field, value, _ := bytes.Cut(line, []byte{':'})
		if !bytes.Equal(field, []byte("data")) {
			continue
		}
		value = bytes.TrimPrefix(value, []byte{' '})
		// Empty data is the Streamable HTTP priming event.
		if len(data) == 0 && len(value) == 0 {
			continue
		}
		if len(data)+len(value) > maxFrameBytes {
			return message{}, ErrLimit
		}
		data = append(data, value...)
		data = append(data, '\n')
	}
	err := scannerEnd(scanner)
	if errors.Is(err, ErrLimit) {
		return message{}, err
	}
	return message{}, httpReadError(err)
}

func sseLineSplitter() func([]byte, bool) (int, []byte, error) {
	skipLF := false
	return func(data []byte, atEOF bool) (int, []byte, error) {
		start := 0
		if skipLF && len(data) > 0 && data[0] == '\n' {
			start = 1
		}
		i := bytes.IndexAny(data[start:], "\r\n")
		if i >= 0 {
			i += start
			skipLF = data[i] == '\r'
			return i + 1, data[start:i], nil
		}
		if atEOF && len(data) > start {
			return len(data), data[start:], nil
		}
		return 0, nil, nil
	}
}

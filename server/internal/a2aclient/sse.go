package a2aclient

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// readEvents reads a text/event-stream (the WHATWG Server-Sent Events format, as far as A2A uses it) and calls
// dispatch with the data of each event: the event's data lines joined with "\n". Lines end in CRLF, LF or CR; a
// line starting with ':' is a comment; event, id, retry and unknown fields are ignored, as is a line that is no
// field at all; a blank line ends the event. An event with no data line is not dispatched, nor is one cut off by
// the end of the stream. One event's data may hold at most maxEvent bytes. dispatch's data is only valid during
// the call; it stops the stream by returning false or an error.
func readEvents(r io.Reader, maxEvent int, dispatch func(data []byte) (bool, error)) error {
	sc := bufio.NewScanner(r)
	// One line holds at most "data: " and maxEvent bytes, and the scanner may need one more to see a CR's LF.
	maxLine := maxEvent + len("data: ") + 2
	sc.Buffer(make([]byte, 0, min(4096, maxLine)), maxLine)
	sc.Split(scanLine)
	var (
		data    []byte
		hasData bool
		first   = true
	)
	for sc.Scan() {
		line := sc.Bytes()
		if first {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf")) // a leading BOM is not part of the stream
			first = false
		}
		if len(line) == 0 {
			if hasData {
				more, err := dispatch(data)
				if err != nil || !more {
					return err
				}
			}
			data, hasData = data[:0], false
			continue
		}
		if line[0] == ':' {
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		if string(field) != "data" {
			continue
		}
		value = bytes.TrimPrefix(value, []byte(" "))
		if hasData {
			data = append(data, '\n')
		}
		if len(data)+len(value) > maxEvent {
			return fmt.Errorf("%w: stream event over %d bytes", ErrResponseTooLarge, maxEvent)
		}
		data, hasData = append(data, value...), true
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return fmt.Errorf("%w: stream line over %d bytes", ErrResponseTooLarge, maxEvent)
		}
		return err
	}
	return nil
}

// scanLine is a bufio.SplitFunc for SSE lines: it splits at CRLF, LF or a lone CR, waiting for the next byte
// after a CR at the buffer's end to tell CRLF from CR.
func scanLine(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		switch {
		case data[i] == '\n':
			return i + 1, data[:i], nil
		case i+1 < len(data) && data[i+1] == '\n':
			return i + 2, data[:i], nil
		case i+1 < len(data) || atEOF:
			return i + 1, data[:i], nil
		}
		return 0, nil, nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

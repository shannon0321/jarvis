package a2aclient

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func collectEvents(t *testing.T, r io.Reader, maxEvent int) ([]string, error) {
	t.Helper()
	var got []string
	err := readEvents(r, maxEvent, func(data []byte) (bool, error) {
		got = append(got, string(data))
		return true, nil
	})
	return got, err
}

func TestReadEventsFollowsTheEventStreamFormat(t *testing.T) {
	t.Parallel()
	stream := "\xef\xbb\xbf: a comment\r\n" +
		"event: update\r\nid: 1\r\nretry: 10\r\ndata: a\r\ndata:b\r\ndata:  c\r\n\r\n" + // CRLF; one leading space goes
		"data: d\n\n" + // LF
		"no colon at all\nunknown: field\ndata\n\n" + // a line that is no field; a bare "data" is an empty line
		"data: e\rdata: f\r\r" + // CR
		"\n\n: only a comment\n\n" + // blank lines and a comment dispatch nothing
		"data: {\"x\":\n" + "data: 1}\n\n" +
		"data: cut off by the end" // never completed, never dispatched
	want := []string{"a\nb\n c", "d", "", "e\nf", "{\"x\":\n1}"}
	for name, r := range map[string]io.Reader{
		"whole":       strings.NewReader(stream),
		"byte a time": iotest.OneByteReader(strings.NewReader(stream)), // CR LF split across reads
	} {
		got, err := collectEvents(t, r, 1024)
		if err != nil || strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: events %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestReadEventsStopsWhenTold(t *testing.T) {
	t.Parallel()
	n := 0
	err := readEvents(strings.NewReader("data: 1\n\ndata: 2\n\n"), 1024, func([]byte) (bool, error) {
		n++
		return false, nil
	})
	if err != nil || n != 1 {
		t.Fatalf("err = %v after %d events", err, n)
	}
	stop := errors.New("stop")
	if err := readEvents(strings.NewReader("data: 1\n\n"), 1024, func([]byte) (bool, error) {
		return false, stop
	}); !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the dispatch error", err)
	}
}

func TestReadEventsBoundsEachEvent(t *testing.T) {
	t.Parallel()
	for name, stream := range map[string]string{
		"one long line":        "data: " + strings.Repeat("a", 40) + "\n\n",
		"many lines add up":    strings.Repeat("data: 0123456789\n", 4) + "\n",
		"a long non-data line": "id: " + strings.Repeat("a", 64) + "\n\n",
	} {
		got, err := collectEvents(t, strings.NewReader(stream), 32)
		if !errors.Is(err, ErrResponseTooLarge) || len(got) != 0 {
			t.Errorf("%s: events %q, err %v; want ErrResponseTooLarge", name, got, err)
		}
	}
	// Exactly at the bound is fine, and the bound is per event.
	at := "data: " + strings.Repeat("a", 32) + "\n\n"
	if got, err := collectEvents(t, strings.NewReader(at+at), 32); err != nil || len(got) != 2 {
		t.Fatalf("events at the bound: %d, %v", len(got), err)
	}
}

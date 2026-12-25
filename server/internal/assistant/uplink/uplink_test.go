package uplink

import (
	"slices"
	"strings"
	"testing"
)

func TestTheRecordKeepsTheNewestEntriesAndEveryOtherOne(t *testing.T) {
	var log []string
	for i := range 10 {
		log = append(log, "scope", "note")
		_ = i
	}
	log = Cut(log, func(e string) bool { return e == "note" }, 4)
	if n := strings.Count(strings.Join(log, ","), "note"); n != 4 || len(log) != 14 {
		t.Fatalf("%d notes, %d entries: %v", n, len(log), log)
	}
	if got := Cut([]string{"a"}, func(string) bool { return true }, 4); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("under the bound: %v", got)
	}
}

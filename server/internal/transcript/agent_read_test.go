package transcript

import (
	"reflect"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgentReadCursorsKeepWholeSequencesAcrossGaps(t *testing.T) {
	t.Parallel()
	f := &File{lines: 1002}
	for seq := 2; seq <= 1000; seq += 2 {
		f.items = append(f.items, proto.Item{Seq: seq, ID: "a"}, proto.Item{Seq: seq, ID: "b"})
	}
	history := f.End().History
	check := func(items []proto.Item, more bool, span Span, want []proto.Item, hasMore bool, from, to int) {
		t.Helper()
		if !reflect.DeepEqual(items, want) || more != hasMore || span != (Span{History: history, From: from, To: to}) {
			t.Fatalf("got items=%+v more=%t span=%+v, want items=%+v more=%t span=%d..%d", items, more, span, want, hasMore, from, to)
		}
	}
	for _, cursor := range []int{996, 997} {
		items, more, span := f.After(cursor, 1)
		check(items, more, span, f.items[996:998], true, cursor, 998)
	}
	for _, cursor := range []int{999, 1000} {
		items, more, span := f.Page(cursor, 1)
		check(items, more, span, f.items[996:998], true, 997, cursor-1)
	}
	items, more, span := f.After(998, 1)
	check(items, more, span, f.items[998:], false, 998, 1002)
	items, more, span = f.After(1002, 1)
	check(items, more, span, nil, false, 1002, 1002)
}

func BenchmarkAgentReadFile(b *testing.B) {
	f := NewFile(benchTranscript(b, 4<<20))
	if _, err := f.Refresh(); err != nil {
		b.Fatal(err)
	}
	n := f.LastSeq()
	if n < 500 {
		b.Fatal(n)
	}
	b.Run("warm", func(b *testing.B) {
		for b.Loop() {
			if _, err := f.Refresh(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("turns", func(b *testing.B) {
		for b.Loop() {
			f.PageTurns(0, 6, 2000)
		}
	})
	b.Run("before", func(b *testing.B) {
		for b.Loop() {
			f.Page(n-50, 1)
		}
	})
	b.Run("since", func(b *testing.B) {
		for b.Loop() {
			f.After(n-1, 40)
		}
	})
	b.Run("unchanged", func(b *testing.B) {
		for b.Loop() {
			f.After(n, 40)
		}
	})
}

package hub

import (
	"net/http"
	"testing"
)

// The merged lists against the code before #2807 (legacyWriteMerged), for 400 items:
//
//	go test ./internal/hub/ -run '^$' -bench 'WriteMerged' -benchmem

func BenchmarkWriteMerged(b *testing.B) {
	answers := []listAnswer{listOf("assistant", http.StatusOK, string(inboxBody(b, 400)))}
	for _, c := range []struct {
		name  string
		merge func(http.ResponseWriter, string, []listAnswer)
	}{{"decoded", legacyWriteMerged}, {"typed", writeMerged}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				answers[0].decoded = nil
				c.merge(discard(), "items", answers)
			}
		})
	}
}

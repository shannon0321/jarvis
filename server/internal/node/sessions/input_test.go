package sessions

import (
	"testing"
	"time"
)

func TestLostInputBelongsToItsSession(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	at := time.Unix(2000, 0)
	d.RecordLostInput("left", "draft", at)
	d.RecordLostInput("right", "dialog", at.Add(time.Second))
	d.ClearLostInput("right")
	if _, ok := d.LostInput("right"); ok {
		t.Fatal("delivered input stayed blocked")
	}
	if input, ok := d.LostInput("left"); !ok || input.Reason != "draft" || !input.At.Equal(at) {
		t.Fatalf("another session's input changed: %+v", input)
	}
}

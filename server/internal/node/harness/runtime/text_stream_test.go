package runtime

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBodyWindowsPreserveBoundariesAndIndependentSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w TextWindows
		var lock sync.Mutex
		var got string
		push := func(id, text string) {
			lock.Lock()
			defer lock.Unlock()
			w.Push(&lock, proto.SessionTextDelta{SessionID: id, Text: text}, func() { got += id + text })
		}
		check := func(want string) {
			lock.Lock()
			defer lock.Unlock()
			if got != want {
				t.Fatalf("text = %q, want %q", got, want)
			}
		}
		push("a", "1")
		push("a", "12")
		push("a", "123")
		push("b", "x")
		check("a1bx")
		time.Sleep(75 * time.Millisecond)
		synctest.Wait()
		check("a1bxa123")
		push("a", "4")
		push("a", "45")
		push("a", "")
		check("a1bxa123a4a45a")
		lock.Lock()
		defer lock.Unlock()
		if len(w) != 0 {
			t.Fatal("window survived final clear")
		}
	})
}

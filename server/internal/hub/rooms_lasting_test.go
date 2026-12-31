package hub

// What a shared chat does over time across two installations: an hour away, a restart in the middle of the five
// seconds, consecutive assistant calls, and the ways a chat ends.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// bothHave waits until both sides read exactly these numbered lines.
func (n *installations) bothHave(room string, a, b *installation, want ...string) {
	n.t.Helper()
	var as, bs []string
	defer func() {
		if n.t.Failed() {
			n.t.Logf("%s had %q and %s had %q", a.name, as, b.name, bs)
		}
	}()
	n.until("both have "+strings.Join(want, " / "), func() bool {
		as, bs = a.said(room), b.said(room)
		return slices.Equal(as, want) && slices.Equal(bs, want)
	})
}

func TestAnHourAwayLosesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room := n.connect(alice, bob)

		bob.off() // the member is away
		alice.say(room, "one")
		alice.say(room, "two")
		n.clock.Advance(time.Hour)
		n.until("Alice sees Bob away", func() bool { row, _ := alice.row(room); return row.AwaySince != nil })
		bob.on()
		n.bothHave(room, alice, bob, "2 one", "3 two")

		alice.off() // the host is away
		bob.say(room, "three")
		bob.say(room, "four")
		n.clock.Advance(time.Hour)
		// The failed call and the release of the two held lines run independently.
		// Reconnect only once both lines are ready for Bob's next exchange.
		n.until("Bob sees Alice away with both lines ready", func() bool {
			row, ok := bob.row(room)
			if !ok || row.AwaySince == nil {
				return false
			}
			three, _, first := bob.line(room, "three")
			four, _, second := bob.line(room, "four")
			return first && second && three.Held == "" && four.Held == ""
		})
		alice.on()
		// The listener backs off for up to a minute. Advance its clock past that
		// deadline instead of spending hundreds of HTTP requests ticking by 100 ms.
		n.clock.Advance(time.Minute)
		n.bothHave(room, alice, bob, "2 one", "3 two", "4 three", "5 four")
		n.until("nobody is away", func() bool {
			a, _ := alice.row(room)
			b, _ := bob.row(room)
			return a.AwaySince == nil && b.AwaySince == nil
		})
	})
}

// A manager that restarts while a line waits its five seconds loses nothing and sends it once.
func TestARestartInTheFiveSecondsSendsTheLineOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room := n.connect(alice, bob)
		for k, side := range []*installation{alice, bob} {
			words := "Before " + side.name + "'s restart."
			side.say(room, words)
			n.clock.Advance(2 * time.Second)
			if _, _, early := alice.line(room, words); side == bob && early {
				t.Fatal("the line left before its five seconds")
			}
			side.stop()
			side.start()
			want := strconv.Itoa(k+2) + " " + words
			n.until("the line is there once", func() bool {
				return len(alice.said(room)) == k+1 && len(bob.said(room)) == k+1 && alice.said(room)[k] == want && bob.said(room)[k] == want
			})
			n.clock.Advance(time.Minute)
		}
		if got := len(alice.said(room)); got != 2 {
			t.Fatalf("%d lines", got)
		}
	})
}

func TestConsecutiveAssistantCallsAcrossInstallations(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room := n.connect(alice, bob)
		friday, kira := n.chat(alice, room), n.chat(bob, room)
		// Keep the first call in flight while the next four cross. Otherwise
		// an idle inventory can publish the scripted answer during the burst.
		bob.awaitReply(kira)
		var calls, numbered []string
		for i := range 5 {
			call := "@Kira check item " + strconv.Itoa(i+1)
			alice.turn(friday, func() { alice.must(friday, "room_send", map[string]any{"text": call}) })
			calls = append(calls, call)
			numbered = append(numbered, strconv.Itoa(i+2)+" "+call)
		}
		n.bothHave(room, alice, bob, numbered...)
		for _, l := range bob.lines(room) {
			if eventWhat(l).What == assistantwire.RoomStopped {
				t.Fatal("a stop event crossed the link")
			}
		}
		for index, call := range calls {
			n.readsIn(bob, kira, call)
			if index == 0 {
				bob.reply(kira, "First item checked.")
			}
			turnEnded(t, bob.hub, bob.node.m.cfg.ID, kira)
		}
		if got := bob.woken(); got != len(calls) {
			t.Fatalf("Kira woke %d times for %d calls", got, len(calls))
		}
	})
}

// opens reports whether the hub of i still takes credential.
func (i *installation) opens(credential string) bool {
	_, ok := i.hub.authenticate(context.Background(), credential)
	return ok
}

// Disconnect ends the credential at the hub: at once when the member hears of it, and for a member away for more than a
// day, at the hub, which refuses its one call.
func TestDisconnectingEndsTheCredentialAtTheHub(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		connect := func() (string, string) {
			room := newRoomID("room_")
			invitation, credential := alice.invite(room)
			bob.ok(nil, http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation})
			n.compare(room, alice, bob)
			alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/agree", nil)
			bob.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/agree", nil)
			n.until("open", func() bool {
				a, _ := alice.row(room)
				b, _ := bob.row(room)
				return a.State == assistantwire.RoomStateOpen && b.State == assistantwire.RoomStateOpen
			})
			return room, credential
		}
		closedBy := func(side *installation, room, by string) {
			t.Helper()
			n.until(side.name+" sees it closed by "+by, func() bool {
				row, _ := side.row(room)
				return row.State == assistantwire.RoomStateClosed && row.ClosedBy == by
			})
		}

		// The host disconnects while the member's call waits.
		room, credential := connect()
		n.waiting()
		if !alice.opens(credential) {
			t.Fatal("the credential does not open")
		}
		alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
		closedBy(bob, room, "them")
		n.until("the host's hub refuses the credential", func() bool { return !alice.opens(credential) })

		// The member disconnects.
		room, credential = connect()
		bob.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
		closedBy(alice, room, "them")
		n.until("the host's hub refuses the credential", func() bool { return !alice.opens(credential) })

		// The host disconnects while the member is away for over a day: the hub refuses the one call it makes.
		room, credential = connect()
		bob.off()
		alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
		n.clock.Advance(25 * time.Hour)
		n.until("the host's hub refuses the credential", func() bool { return !alice.opens(credential) })
		refused := n.wire.count(http.StatusUnauthorized)
		bob.on()
		closedBy(bob, room, "them")
		n.clock.Advance(time.Hour)
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		if got := n.wire.count(http.StatusUnauthorized) - refused; got != 1 {
			t.Fatalf("%d refused calls from a source the hub does not trust", got)
		}
	})
}

func TestHubHandoverFinishesPendingSyncBeforeDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		host, member := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		n.connect(host, member)
		n.waiting()
		synctest.Wait()
		h := host.hub
		h.shutdown = newShutdownBudget(h.cfg)
		defer h.shutdown.close()
		before := n.wire.count(http.StatusOK)
		h.beginStop()
		if err := h.stopWebSockets(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := n.wire.count(http.StatusOK) - before; got != 1 {
			t.Fatalf("sync during handover: %d successful, %d unavailable", got, n.wire.count(http.StatusServiceUnavailable))
		}
	})
}

// waiting moves time on until a member's call waits at its host for news, and leaves it waiting.
func (n *installations) waiting() {
	n.t.Helper()
	armed := n.clock.Armed()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		synctest.Wait()
		select {
		case d := <-armed:
			// The host's answer waits up to RoomWaitMax from when the call came; the clock may have moved on since.
			if d > 20*time.Second && d <= assistantwire.RoomWaitMax*time.Second {
				return
			}
		default:
			n.clock.Advance(100 * time.Millisecond)
			time.Sleep(time.Millisecond)
		}
	}
	n.t.Fatal("no call waits")
}

// post is a call a test makes to i's TLS port as a colleague's computer would, with a credential.
func (i *installation) post(credential, room string, header http.Header, body any) (int, string) {
	i.net.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		i.net.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, i.front.URL+"/api/v1/a2a/rooms/"+room+"/sync", bytes.NewReader(raw))
	if err != nil {
		i.net.t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	client := &http.Client{Transport: &http.Transport{DialContext: i.net.network.dial, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		i.net.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	var said struct{ Code string }
	_ = json.Unmarshal(out, &said)
	return res.StatusCode, said.Code
}

// An invitation used a second time, taken back or whose words differ opens nothing; another key is refused.
func TestWhatAnInvitationDoesNotOpen(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob, carol := n.add("Alice", "Friday"), n.add("Bob", "Kira"), n.add("Carol", "Otto")
		join := func(side *installation, invitation string) (int, string) {
			t.Helper()
			status, code, _ := side.ask(http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation})
			return status, code
		}

		room := newRoomID("room_")
		invitation, credential := alice.invite(room)
		if status, code := join(bob, invitation); status != http.StatusOK {
			t.Fatalf("Bob: %d %s", status, code)
		}
		if status, code := join(carol, invitation); code != assistantwire.CodeRoomTaken {
			t.Fatalf("a second use: %d %s", status, code)
		}
		if status, code := alice.post(credential, room, nil, assistantwire.RoomSync{V: 1, Key: strings.Repeat("0", 64)}); code != assistantwire.CodeRoomKey {
			t.Fatalf("another key: %d %s", status, code)
		}

		// The words differ: Bob refuses them, and the chat ends on both sides with its credential.
		bob.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
		n.until("Alice sees it closed", func() bool {
			row, _ := alice.row(room)
			return row.State == assistantwire.RoomStateClosed && row.ClosedBy == "them"
		})
		n.until("the credential ends", func() bool { return !alice.opens(credential) })

		// Taken back before anybody took it: it is over.
		room = newRoomID("room_")
		invitation, credential = alice.invite(room)
		alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
		n.until("the credential ends", func() bool { return !alice.opens(credential) })
		if status, code := join(carol, invitation); code != assistantwire.CodeRoomExpired {
			t.Fatalf("a withdrawn invitation: %d %s", status, code)
		}
	})
}

// A chat's credential reaches that chat at its own assistant and nothing else, with several assistants on one hub.
func TestAChatsCredentialReachesItsChatAlone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob, carol := n.add("Alice", "Friday"), n.add("Bob", "Kira"), n.add("Carol", "Max")
		otto := alice.another("m-0d0d0d", "Otto")
		bobRoom, bobs := n.connectKeyed(alice, bob)
		carolRoom, carols := n.connectKeyed(otto, carol)
		alice.say(bobRoom, "From Friday's side.")
		otto.say(carolRoom, "From Otto's side.")
		n.until("each has its own chat's line", func() bool {
			return slices.Equal(bob.said(bobRoom), []string{"2 From Friday's side."}) && slices.Equal(carol.said(carolRoom), []string{"2 From Otto's side."})
		})
		at := func(id string) http.Header { return http.Header{ManagerHeader: {id}} }
		for what, c := range map[string]struct {
			credential, room string
			header           http.Header
			want             string
		}{
			"Bob's in Carol's chat":           {bobs, carolRoom, at("m-0d0d0d"), assistantwire.CodeRoomKey},
			"Bob's at the other assistant":    {bobs, bobRoom, at("m-0d0d0d"), assistantwire.CodeRoomUnknown},
			"Carol's in Bob's chat":           {carols, bobRoom, nil, assistantwire.CodeRoomKey},
			"Carol's at the default, for her": {carols, carolRoom, nil, assistantwire.CodeRoomUnknown},
		} {
			if status, code := alice.post(c.credential, c.room, c.header, assistantwire.RoomSync{V: 1}); code != c.want {
				t.Errorf("%s: %d %s, want %s", what, status, code, c.want)
			}
		}
		for _, call := range []struct{ method, path, body string }{
			{http.MethodGet, "/api/v1/assistant", ""},
			{http.MethodGet, "/api/v1/rooms/" + bobRoom + "/lines", ""},
			{http.MethodGet, "/api/v1/todos", ""},
			{http.MethodGet, "/api/v1/rows?set=room/assistant", ""},
			{http.MethodPatch, "/api/v1/rooms/" + bobRoom, `{"permission_mode":"bypassPermissions"}`},
		} {
			req, _ := http.NewRequest(call.method, alice.app.URL+call.path, strings.NewReader(call.body))
			req.Header.Set("Authorization", "Bearer "+bobs)
			res, err := alice.app.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != http.StatusForbidden {
				t.Errorf("the chat's credential opened %s: %d", call.path, res.StatusCode)
			}
		}
	})
}

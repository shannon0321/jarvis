package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/streams"
)

func dialErrCode(t *testing.T, err error) string {
	t.Helper()
	var re *rpc.Error
	if !errors.As(err, &re) {
		t.Fatalf("want *rpc.Error, got %T: %v", err, err)
	}
	return re.Code
}

func dial(t *testing.T, n *Node, pair string) (any, error) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"id": "v1", "pair": pair})
	return n.screenDial(context.Background(), body)
}

func TestScreenDialErrorTaxonomy(t *testing.T) {
	t.Run("no helper is video_unavailable", func(t *testing.T) {
		n := &Node{screens: newScreenLogins()} // screenStart nil
		n.screens.byID["K"] = &screenPair{result: rfbLoginSignedIn, open: true}
		_, err := dial(t, n, "K")
		if code := dialErrCode(t, err); code != "video_unavailable" {
			t.Fatalf("code = %q", code)
		}
	})

	t.Run("unsigned pair is not_signed_in", func(t *testing.T) {
		n := &Node{screens: newScreenLogins()}
		n.screenStart = func(context.Context, string, string, bool, func()) error { return nil }
		// pair K present but login not accepted
		n.screens.byID["K"] = &screenPair{result: rfbLoginFailed, open: true}
		_, err := dial(t, n, "K")
		if code := dialErrCode(t, err); code != "not_signed_in" {
			t.Fatalf("code = %q", code)
		}
		// a pair with no RFB stream at all is also not_signed_in
		if _, err := dial(t, n, "absent"); dialErrCode(t, err) != "not_signed_in" {
			t.Fatalf("absent pair should be not_signed_in")
		}
	})

	t.Run("at the cap it is busy", func(t *testing.T) {
		n := &Node{screens: newScreenLogins()}
		n.screenStart = func(context.Context, string, string, bool, func()) error { return nil }
		n.screens.byID["K"] = &screenPair{result: rfbLoginSignedIn, open: true}
		n.screens.count = maxScreenStreams
		_, err := dial(t, n, "K")
		if code := dialErrCode(t, err); code != "busy" {
			t.Fatalf("code = %q", code)
		}
	})

	t.Run("signed in and free starts the helper", func(t *testing.T) {
		n := &Node{screens: newScreenLogins()}
		var gotID, gotPair string
		n.screenStart = func(_ context.Context, id, pair string, _ bool, _ func()) error {
			gotID, gotPair = id, pair
			return nil
		}
		n.screens.byID["K"] = &screenPair{result: rfbLoginSignedIn, open: true}
		if _, err := dial(t, n, "K"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotID != "v1" || gotPair != "K" {
			t.Fatalf("screenStart got id=%q pair=%q", gotID, gotPair)
		}
		if n.screens.count != 1 {
			t.Fatalf("busy count = %d, want 1", n.screens.count)
		}
	})

	t.Run("a failed start releases the slot", func(t *testing.T) {
		n := &Node{screens: newScreenLogins()}
		n.screenStart = func(context.Context, string, string, bool, func()) error {
			return &rpc.Error{Code: "video_unavailable", Message: "no permission"}
		}
		n.screens.byID["K"] = &screenPair{result: rfbLoginSignedIn, open: true}
		if _, err := dial(t, n, "K"); dialErrCode(t, err) != "video_unavailable" {
			t.Fatalf("want video_unavailable")
		}
		if n.screens.count != 0 {
			t.Fatalf("slot not released: count = %d", n.screens.count)
		}
	})
}

// port.dial of 5900 gives the hub Screen Sharing's bytes as they come, both ways: following the login changes none.
func TestPortDialOfTheScreenIsTheRawStream(t *testing.T) {
	served := make(chan net.Conn, 1)
	swap(t, &portDialer, func(context.Context, int, string) (net.Conn, error) {
		nodeEnd, screenEnd := net.Pipe()
		t.Cleanup(func() { nodeEnd.Close(); screenEnd.Close() })
		served <- screenEnd
		return nodeEnd, nil
	})
	var hub, node *streams.Mux
	event := func(to **streams.Mux) func(string, any) error {
		return func(e string, p any) error { b, _ := json.Marshal(p); (*to).Event(e, b); return nil }
	}
	hub, node = streams.New(event(&node)), streams.New(event(&hub))
	n := &Node{screens: newScreenLogins(), streams: node}
	if err := hub.Open("p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.portDial(context.Background(), json.RawMessage(`{"id":"p1","port":5900,"pair":"K"}`)); err != nil {
		t.Fatal(err)
	}
	client, hubEnd := net.Pipe()
	defer client.Close()
	hub.Start("p1", hubEnd)
	screen := <-served
	for _, way := range []struct{ from, to net.Conn }{{screen, client}, {client, screen}} {
		sent := bytes.Repeat([]byte("RFB 003.889\n"), 4000)
		go way.from.Write(sent)
		got := make([]byte, len(sent))
		_ = way.to.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(way.to, got); err != nil || !bytes.Equal(got, sent) {
			t.Fatalf("the stream changed: %v", err)
		}
	}
}

// scriptConn is a net.Conn whose reads replay a transcript (Screen Sharing → phone) and whose writes are captured
// (phone → Screen Sharing). Only Read/Write/Close are used by the tee.
type scriptConn struct {
	net.Conn
	r      *bytes.Reader
	w      bytes.Buffer
	closed bool
}

func (s *scriptConn) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *scriptConn) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s *scriptConn) Close() error                { s.closed = true; return nil }

func TestScreenLoginObserveTee(t *testing.T) {
	logins := newScreenLogins()
	serverBytes := bytesJoin(rfbVersion, []byte{1}, []byte{rfbSecNone}, u32(0))
	clientBytes := bytesJoin(rfbVersion, []byte{rfbSecNone})
	sc := &scriptConn{r: bytes.NewReader(serverBytes)}
	wrapped := logins.observe("K", sc)

	// Drain the server direction (tees into the observer), then feed the client direction.
	_, _ = io.Copy(io.Discard, wrapped)
	if _, err := wrapped.Write(clientBytes); err != nil {
		t.Fatalf("write: %v", err)
	}

	waitWithin(t, 2*time.Second, "pair to become signed-in", func() bool { return logins.signedIn("K") })

	wrapped.Close()
	if !sc.closed {
		t.Fatalf("underlying conn not closed")
	}
	if logins.signedIn("K") {
		t.Fatalf("pair should not be signed-in after the RFB stream closed")
	}
}

package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/streams"
)

// echoVNC stands in for Screen Sharing: it greets, then sends back whatever it reads, so a test sees both
// directions of a stream through the hub.
func echoVNC(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte("RFB 003.889\n"))
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

// screenNode is a Mac's node for the live screen's two routes: port.dial and screen.dial both reach vnc. refuse, when
// set, is the error code every dial gets (busy, not_signed_in…). seen gets each request's params.
func screenNode(t *testing.T, h *Hub, vnc, refuse string, seen func(method string, params map[string]any)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h2nR, h2nW := io.Pipe()
	n2hR, n2hW := io.Pipe()
	hubSide, nodeSide := rpc.New("h", h2nW), rpc.New("n", n2hW)
	hubMux, nodeMux := streams.New(hubSide.Notify), streams.New(nodeSide.Notify)
	hubSide.OnEvent = func(e string, p json.RawMessage) { hubMux.Event(e, p) }
	nodeSide.OnEvent = func(e string, p json.RawMessage) { nodeMux.Event(e, p) }
	nodeSide.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		seen(method, p)
		if refuse != "" {
			return nil, &rpc.Error{Code: refuse, Message: "refused: " + refuse}
		}
		id, _ := p["id"].(string)
		c, err := net.DialTimeout("tcp", vnc, 2*time.Second)
		if err != nil {
			return nil, err
		}
		if err := nodeMux.Open(id); err != nil {
			c.Close()
			return nil, err
		}
		nodeMux.Start(id, c)
		return map[string]any{}, nil
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = hubSide.Serve(ctx, n2hR) }()
	go func() { defer wg.Done(); _ = nodeSide.Serve(ctx, h2nR) }()
	t.Cleanup(func() { cancel(); h2nW.Close(); n2hW.Close(); wg.Wait() })

	m := newMachine(h, MachineConfig{ID: "m1", Name: "mac"})
	m.peer, m.online, m.streams = hubSide, true, hubMux
	m.info = proto.NodeInfo{OS: "darwin"}
	h.byID["m1"] = m
	h.machines = append(h.machines, m)
	h.ext.report.Store(&extwire.Report{Machines: map[string]extwire.MachineExtras{"m1": {ScreenPort: true}}})
}

// Every live screen channel is the node's raw stream byte for byte: 5900, the video and the cursor, for noVNC (which
// offers "binary") and for a plain socket. A subprotocol the hub does not know is never selected, and its client still
// gets that stream.
func TestTheLiveScreenIsTheRawStream(t *testing.T) {
	for _, tc := range []struct {
		why       string
		route     string // port, video or cursor
		offer     []string
		wantProto string
	}{
		{"the web's noVNC", "port", []string{"binary"}, "binary"},
		{"a plain socket", "port", nil, ""},
		{"an unknown subprotocol", "port", []string{"persona-screen-link.1", "binary"}, "binary"},
		{"video", "video", nil, ""},
		{"cursor", "cursor", nil, ""},
	} {
		t.Run(tc.why, func(t *testing.T) {
			h := newTestHub(t)
			h.store = &tokenStore{memStore: *newMemStore(), rows: map[string]hubstore.DeviceToken{}, rev: map[string]bool{}}
			tok := "jd_" + randomHex(24)
			_ = h.store.CreateDeviceToken(context.Background(), hubstore.DeviceToken{ID: "dev", Name: "Browser", Kind: "web", Role: roleFull}, hashToken(tok))
			var mu sync.Mutex
			var asked map[string]any
			var askedMethod string
			screenNode(t, h, echoVNC(t), "", func(method string, p map[string]any) {
				mu.Lock()
				asked, askedMethod = p, method
				mu.Unlock()
			})
			if tc.route == "cursor" {
				h.ext.report.Store(&extwire.Report{ScreenKeepAwake: true, Machines: map[string]extwire.MachineExtras{
					"m1": {ScreenPort: true, Computer: json.RawMessage(`{"enabled":true}`)},
				}})
			}
			srv := httptest.NewServer(h.routes())
			t.Cleanup(srv.Close)

			path := "/api/v1/machines/m1/ports/5900/connect"
			if tc.route != "port" {
				path = "/api/v1/machines/m1/screen/video/connect"
			}
			q := url.Values{"token": {tok}, "pair": {"K"}}
			if tc.route == "cursor" {
				q.Set("cursor", "1")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+path+"?"+q.Encode(),
				&websocket.DialOptions{Subprotocols: tc.offer})
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			if c.Subprotocol() != tc.wantProto {
				t.Fatalf("selected %q, want %q", c.Subprotocol(), tc.wantProto)
			}
			mu.Lock()
			_, gotKeepAwake := asked["keep_awake"]
			method := askedMethod
			mu.Unlock()
			if tc.route == "cursor" && (method != devicewire.MethodScreenCursor || gotKeepAwake) {
				t.Fatalf("cursor relay called %q with keep_awake=%t", method, gotKeepAwake)
			}
			// Both ways: Screen Sharing's greeting, then the client's bytes echoed back unchanged.
			nc := websocket.NetConn(ctx, c, websocket.MessageBinary)
			up := bytes.Repeat([]byte{0x05, 0x00, 0x01, 0x02}, 5000)
			go nc.Write(up)
			want := append([]byte("RFB 003.889\n"), up...)
			got := make([]byte, len(want))
			if _, err := io.ReadFull(nc, got); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("the raw stream changed: %v", err)
			}
		})
	}
}

// A refused video dial is an HTTP status on the handshake, which a browser can't read: with refusals=close (the web,
// #8320) it is a WebSocket that closes at once with 4000 + that status and the node's code. Without it, the status as
// before.
func TestARefusedVideoDialClosesWithItsReasonWhenAsked(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
	}{{"busy", http.StatusTooManyRequests}, {"not_signed_in", http.StatusForbidden}, {"video_unavailable", http.StatusServiceUnavailable}} {
		t.Run(tc.code, func(t *testing.T) {
			h := newTestHub(t)
			h.store = &tokenStore{memStore: *newMemStore(), rows: map[string]hubstore.DeviceToken{}, rev: map[string]bool{}}
			tok := "jd_" + randomHex(24)
			_ = h.store.CreateDeviceToken(context.Background(), hubstore.DeviceToken{ID: "dev", Name: "Browser", Kind: "web", Role: roleFull}, hashToken(tok))
			screenNode(t, h, echoVNC(t), tc.code, func(string, map[string]any) {})
			srv := httptest.NewServer(h.routes())
			t.Cleanup(srv.Close)
			u := fmt.Sprintf("ws%s/api/v1/machines/m1/screen/video/connect?token=%s&pair=K", strings.TrimPrefix(srv.URL, "http"), url.QueryEscape(tok))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			_, res, err := websocket.Dial(ctx, u, nil)
			if err == nil || res == nil || res.StatusCode != tc.status {
				t.Fatalf("without refusals=close: want %d, got %v %v", tc.status, res, err)
			}

			c, _, err := websocket.Dial(ctx, u+"&refusals=close", nil)
			if err != nil {
				t.Fatalf("with refusals=close the socket opens: %v", err)
			}
			defer c.CloseNow()
			_, _, err = c.Read(ctx)
			if got := websocket.CloseStatus(err); got != websocket.StatusCode(4000+tc.status) {
				t.Fatalf("close status: want %d, got %d (%v)", 4000+tc.status, got, err)
			}
			var ce websocket.CloseError
			if !errors.As(err, &ce) || ce.Reason != tc.code {
				t.Fatalf("close reason: want %q, got %v", tc.code, err)
			}
		})
	}
}

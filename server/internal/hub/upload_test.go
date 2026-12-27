package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// uploadNode answers file.upload.* in memory over a real rpc pair, like a node over ssh stdio.
type uploadNode struct {
	mu      sync.Mutex
	old     bool // predates file.upload.*
	calls   []string
	offsets []int64
	data    bytes.Buffer
	aborted bool
	dests   []string // the dest of each file.upload.begin
	begins  []map[string]any
	noEcho  bool   // knows file.upload.* but not dest=dir: opens it in its temp directory and says nothing
	refuse  string // file.upload.begin fails with this rpc code
	noDest  bool   // fails dest=dir as a node from before it does: "unknown upload destination"
}

func (f *uploadNode) handle(_ context.Context, method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method)
	if f.old {
		return nil, errors.New("unknown method " + method)
	}
	var p struct {
		Name   string `json:"name"`
		Dest   string `json:"dest"`
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
	}
	_ = json.Unmarshal(params, &p)
	switch method {
	case "file.upload.begin":
		f.dests = append(f.dests, p.Dest)
		var all map[string]any
		_ = json.Unmarshal(params, &all)
		f.begins = append(f.begins, all)
		if f.refuse != "" {
			return nil, &rpc.Error{Code: f.refuse, Message: "refused", Data: json.RawMessage(`{"name":"a.txt"}`)}
		}
		if f.noDest && (p.Dest == proto.UploadDestDir || p.Dest == proto.UploadDestAttachment) {
			return nil, errors.New(`unknown upload destination "` + p.Dest + `"`)
		}
		if (p.Dest == proto.UploadDestDir || p.Dest == proto.UploadDestAttachment) && !f.noEcho {
			return map[string]any{"upload_id": "u1", "dest": p.Dest}, nil
		}
		return map[string]any{"upload_id": "u1"}, nil
	case "file.upload.chunk":
		f.offsets = append(f.offsets, p.Offset)
		f.data.Write(p.Data)
		return map[string]any{"received": f.data.Len()}, nil
	case "file.upload.end":
		return proto.UploadedFile{Path: "/tmp/report-20261029-153012.pdf", Name: "report-20261029-153012.pdf", Size: int64(f.data.Len())}, nil
	case "file.upload.abort":
		f.aborted = true
		return map[string]any{"ok": true}, nil
	}
	return nil, errors.New("unknown method " + method)
}

func uploadHub(t *testing.T, f *uploadNode) http.Handler {
	t.Helper()
	_, _, mux := uploadHubOf(t, f)
	return mux
}

// uploadHubOf is uploadHub with its hub and its machine m1.
func uploadHubOf(t *testing.T, f *uploadNode) (*Hub, *Machine, http.Handler) {
	t.Helper()
	return uploadHubHandler(t, f.handle)
}

func uploadHubHandler(t *testing.T, handler rpc.Handler) (*Hub, *Machine, http.Handler) {
	t.Helper()
	h := newTestHub(t)
	toNode, nodeIn := io.Pipe()
	toHub, hubIn := io.Pipe()
	hubPeer := rpc.New("h", nodeIn)
	nodePeer := rpc.New("n", hubIn)
	nodePeer.OnRequest = handler
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); toNode.Close(); toHub.Close() })
	go hubPeer.Serve(ctx, toHub)
	go nodePeer.Serve(ctx, toNode)
	m := newMachine(h, MachineConfig{ID: "m1", Name: "box"})
	m.peer = hubPeer
	h.byID["m1"] = m
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/machines/{mid}/files", h.withMachine(h.uploadFile))
	return h, m, mux
}

func TestUploadStreamsChunks(t *testing.T) {
	f := &uploadNode{}
	mux := uploadHub(t, f)
	data := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte{7}, 12<<20)...)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=report.pdf", bytes.NewReader(data)))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out proto.UploadedFile
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Path != "/tmp/report-20261029-153012.pdf" || out.Size != int64(len(data)) {
		t.Fatalf("%+v", out)
	}
	if len(f.offsets) != 13 {
		t.Fatalf("offsets %v", f.offsets)
	}
	for i, off := range f.offsets {
		if off != int64(i*proto.UploadChunkBytes) {
			t.Fatalf("offsets %v", f.offsets)
		}
	}
	if !bytes.Equal(f.data.Bytes(), data) || f.aborted {
		t.Fatal("data or abort")
	}
}

func TestUploadRefused(t *testing.T) {
	// Over the limit: refused before the node hears of it.
	f := &uploadNode{}
	mux := uploadHub(t, f)
	req := httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=big.bin", strings.NewReader("x"))
	req.ContentLength = proto.MaxUploadBytes + 1
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"code":"too_large"`) || len(f.calls) != 0 {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, f.calls)
	}

	// A node from before file uploads: 409 node_outdated, not a bare 502.
	old := &uploadNode{old: true}
	rec = httptest.NewRecorder()
	uploadHub(t, old).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.txt", strings.NewReader("hi")))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"node_outdated"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}

	// No name.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files", strings.NewReader("hi")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("%d", rec.Code)
	}
}

// failingBody gives n bytes, then the connection drops (the app cancelled).
type failingBody struct{ n int }

func (b *failingBody) Read(p []byte) (int, error) {
	if b.n <= 0 {
		return 0, errors.New("connection reset")
	}
	k := min(len(p), b.n)
	b.n -= k
	return k, nil
}

func TestUploadCancelledAborts(t *testing.T) {
	f := &uploadNode{}
	mux := uploadHub(t, f)
	req := httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.bin", &failingBody{n: proto.UploadChunkBytes + 10})
	req.ContentLength = 5 * proto.UploadChunkBytes
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code == 200 || !f.aborted {
		t.Fatalf("%d aborted=%v calls=%v", rec.Code, f.aborted, f.calls)
	}
	for _, c := range f.calls {
		if c == "file.upload.end" {
			t.Fatal("ended a cut-short upload")
		}
	}
}

func TestUploadForTerminal(t *testing.T) {
	// dest=terminal reaches the node, which keeps the file in its Persona directory.
	f := &uploadNode{}
	mux := uploadHub(t, f)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=image.png&dest=terminal", strings.NewReader("png")))
	if rec.Code != 200 || len(f.dests) != 1 || f.dests[0] != proto.UploadDestTerminal {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, f.dests)
	}
	// Without dest the node hears none (an old node never has to understand it).
	plain := &uploadNode{}
	rec = httptest.NewRecorder()
	uploadHub(t, plain).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.txt", strings.NewReader("hi")))
	if rec.Code != 200 || len(plain.dests) != 1 || plain.dests[0] != "" {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, plain.dests)
	}

	// The terminal's limit is lower than the chat's, and the answer says what it is.
	req := httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=big.mov&dest=terminal", strings.NewReader("x"))
	req.ContentLength = proto.MaxTerminalUploadBytes + 1
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"code":"too_large"`) || len(f.dests) != 1 {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, f.dests)
	}
	var body struct {
		Limit int64 `json:"limit"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Limit != proto.MaxTerminalUploadBytes {
		t.Fatalf("limit %d", body.Limit)
	}

	// An unknown destination is refused before the node hears of it.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.txt&dest=%2Fetc", strings.NewReader("hi")))
	if rec.Code != http.StatusBadRequest || len(f.dests) != 1 {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, f.dests)
	}
}

// dest=dir hands the folder, cwd and conflict policy to the node and takes up to the bigger cap; the node's refusals
// keep their codes; a node that predates dest=dir is node_outdated, never a file quietly in its temp directory.
func TestUploadIntoFolder(t *testing.T) {
	f := &uploadNode{}
	rec := httptest.NewRecorder()
	uploadHub(t, f).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.txt&dest=dir&dir=~/proj&cwd=/w&conflict=keep", strings.NewReader("hi")))
	if rec.Code != 200 || len(f.begins) != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if b := f.begins[0]; b["dest"] != "dir" || b["dir"] != "~/proj" || b["cwd"] != "/w" || b["conflict"] != "keep" {
		t.Fatalf("begin %v", b)
	}

	// No folder: refused before the node hears of it.
	f = &uploadNode{}
	rec = httptest.NewRecorder()
	uploadHub(t, f).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.txt&dest=dir", strings.NewReader("hi")))
	if rec.Code != http.StatusBadRequest || len(f.calls) != 0 {
		t.Fatalf("%d %v", rec.Code, f.calls)
	}

	// The folder's cap is above the chat's.
	f = &uploadNode{}
	req := httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.bin&dest=dir&dir=~", strings.NewReader("x"))
	req.ContentLength = proto.MaxUploadBytes + 1
	rec = httptest.NewRecorder()
	uploadHub(t, f).ServeHTTP(rec, req)
	if rec.Code == http.StatusRequestEntityTooLarge || len(f.begins) != 1 {
		t.Fatalf("over the chat's cap: %d %s", rec.Code, rec.Body)
	}
	req = httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.bin&dest=dir&dir=~", strings.NewReader("x"))
	req.ContentLength = proto.MaxDirUploadBytes + 1
	rec = httptest.NewRecorder()
	uploadHub(t, &uploadNode{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the folder's cap: %d", rec.Code)
	}

	// The name is taken / the folder is read-only: 409 with the node's code and details.
	for _, code := range []string{proto.CodeExists, proto.CodeReadOnly} {
		rec = httptest.NewRecorder()
		uploadHub(t, &uploadNode{refuse: code}).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.txt&dest=dir&dir=~", strings.NewReader("hi")))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) || !strings.Contains(rec.Body.String(), `"name":"a.txt"`) {
			t.Fatalf("%s: %d %s", code, rec.Code, rec.Body)
		}
	}

	// Nodes from before dest=dir: one that says so, and one that ignores dest (its upload is aborted, nothing sent).
	for _, old := range []*uploadNode{{noDest: true}, {noEcho: true}} {
		rec = httptest.NewRecorder()
		uploadHub(t, old).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.txt&dest=dir&dir=~", strings.NewReader("hi")))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"node_outdated"`) || old.data.Len() != 0 {
			t.Fatalf("old node: %d %s %v", rec.Code, rec.Body, old.calls)
		}
		if old.noEcho && !old.aborted {
			t.Fatal("the ignored upload was not aborted")
		}
	}
}

// The caller stops waiting for the chunk, but the node still owns its write.
// Deferred cleanup must send abort with a live context and must never send end.
func TestUploadCancelledDuringChunkAborts(t *testing.T) {
	f := &uploadNode{}
	entered, release, settled := make(chan struct{}), make(chan struct{}), make(chan struct{})
	aborted := make(chan error, 1)
	_, _, mux := uploadHubHandler(t, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method == "file.upload.chunk" {
			close(entered)
			<-release
			defer close(settled)
		}
		out, err := f.handle(ctx, method, params)
		if method == "file.upload.abort" {
			aborted <- ctx.Err()
		}
		return out, err
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=cancelled.bin", bytes.NewReader([]byte("data"))).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { mux.ServeHTTP(rec, req); close(done) }()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("canceled upload did not settle")
		}
	}
	wait(entered)
	cancel()
	select {
	case err := <-aborted:
		if err != nil {
			t.Fatalf("abort inherited cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no abort while chunk was outstanding")
	}
	wait(done)
	if rec.Code == http.StatusOK {
		t.Fatal("canceled HTTP upload succeeded")
	}
	close(release)
	wait(settled)
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.aborted {
		t.Fatal("canceled upload was not aborted")
	}
	for _, method := range f.calls {
		if method == "file.upload.end" {
			t.Fatal("canceled upload was finalized")
		}
	}
}

// A chat attachment to keep (#8361) goes to the node with dest=attachment, up to the chat's limit. A node from before
// it never fails the send: one that refuses the destination gets the upload again without it (its temp directory, as
// chat attachments always went), one that ignores it already opened it there; neither is aborted.
func TestUploadAttachment(t *testing.T) {
	f := &uploadNode{}
	rec := httptest.NewRecorder()
	uploadHub(t, f).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.pdf&dest=attachment", strings.NewReader("hi")))
	if rec.Code != 200 || len(f.begins) != 1 || f.begins[0]["dest"] != proto.UploadDestAttachment || f.data.String() != "hi" || f.aborted {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, f.begins)
	}

	req := httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.mov&dest=attachment", strings.NewReader("x"))
	req.ContentLength = proto.MaxUploadBytes + 1
	rec = httptest.NewRecorder()
	f = &uploadNode{}
	uploadHub(t, f).ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || len(f.calls) != 0 {
		t.Fatalf("over the chat's limit: %d %v", rec.Code, f.calls)
	}

	refuses := &uploadNode{noDest: true}
	rec = httptest.NewRecorder()
	uploadHub(t, refuses).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.pdf&dest=attachment", strings.NewReader("hi")))
	if rec.Code != 200 || len(refuses.begins) != 2 || refuses.begins[1]["dest"] != nil || refuses.data.String() != "hi" || refuses.aborted {
		t.Fatalf("refusing node: %d %s %v", rec.Code, rec.Body, refuses.begins)
	}

	ignores := &uploadNode{noEcho: true}
	rec = httptest.NewRecorder()
	uploadHub(t, ignores).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.pdf&dest=attachment", strings.NewReader("hi")))
	if rec.Code != 200 || len(ignores.begins) != 1 || ignores.data.String() != "hi" || ignores.aborted {
		t.Fatalf("ignoring node: %d %s %v", rec.Code, rec.Body, ignores.calls)
	}

	old := &uploadNode{old: true}
	rec = httptest.NewRecorder()
	uploadHub(t, old).ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/machines/m1/files?name=a.pdf&dest=attachment", strings.NewReader("hi")))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"node_outdated"`) {
		t.Fatalf("node without uploads: %d %s", rec.Code, rec.Body)
	}
}

// Exercise the real HTTP handler, manager WebSocket and node RPC framing. The
// browser post body and the manager call both stay bounded as the PDF grows.
func TestUploadLargePDFAttachment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node := &uploadNode{}
		h, direct, mux := uploadHubOf(t, node)
		playManager(t, h, func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
			if method != devicewire.MethodCall {
				return map[string]any{}, nil
			}
			var p devicewire.NodeCall
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			var out json.RawMessage
			err := direct.call(ctx, p.Method, p.Params, &out)
			return out, err
		})
		h.devices.mu.Lock()
		h.devices.upOpen = map[string]bool{devicesOwner: true}
		h.devices.mu.Unlock()
		m := h.machineByID("m1")
		m.mu.Lock()
		m.peer = &busNode{h: h, id: "m1"}
		m.mu.Unlock()

		pdf := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("0123456789abcdef"), 12<<16)...)
		pdf = append(pdf, "\n%%EOF\n"...)
		limits := h.hello()["attachment_upload"].(proto.AttachmentUpload)
		const endpoint = "/api/v1/machines/m1/files?dest=attachment_part"
		next := ""
		for off := 0; off < len(pdf); off += int(limits.ChunkBytes) {
			end := min(off+int(limits.ChunkBytes), len(pdf))
			path := endpoint
			if off == 0 {
				path += "&name=report.pdf&size=" + strconv.Itoa(len(pdf))
			}
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(pdf[off:end]))
			req.Header.Set("Upload-Token", next)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("offset %d: %d %s", off, rec.Code, rec.Body)
			}
			if end == len(pdf) {
				var file proto.UploadedFile
				if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil || file.Path == "" || file.Size != int64(end) {
					t.Fatalf("receipt: %s", rec.Body)
				}
				break
			}
			var progress proto.UploadProgress
			if err := json.Unmarshal(rec.Body.Bytes(), &progress); err != nil || progress.Next == "" || progress.Received != int64(end) {
				t.Fatalf("offset %d: invalid progress", off)
			}
			next = progress.Next
		}
		node.mu.Lock()
		defer node.mu.Unlock()
		if len(node.begins) != 1 || node.dests[0] != proto.UploadDestAttachment || node.begins[0]["size"] != float64(len(pdf)) ||
			!bytes.Equal(node.data.Bytes(), pdf) || node.aborted || len(node.offsets) != 13 || node.calls[len(node.calls)-1] != "file.upload.end" {
			t.Fatalf("calls %v, offsets %v, bytes %d", node.calls, node.offsets, node.data.Len())
		}
	})
}

func TestUploadAttachmentPartLimitsAndCancellation(t *testing.T) {
	f := &uploadNode{}
	h, _, mux := uploadHubOf(t, f)
	limit := h.hello()["attachment_upload"].(proto.AttachmentUpload)
	part := make([]byte, limit.ChunkBytes)
	post := func(size int64, data []byte, token, device string) *httptest.ResponseRecorder {
		path := "/api/v1/machines/m1/files?dest=attachment_part&name=report.pdf&size=" + strconv.FormatInt(size, 10)
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
		r.Header.Set("Upload-Token", token)
		r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{ID: device, Role: roleFull}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	rec := post(limit.MaxBytes+1, part, "", "one")
	var refusal struct {
		Code  string `json:"code"`
		Limit int64  `json:"limit"`
	}
	if rec.Code != http.StatusRequestEntityTooLarge || json.Unmarshal(rec.Body.Bytes(), &refusal) != nil ||
		refusal.Code != proto.CodeTooLarge || refusal.Limit != proto.MaxUploadBytes || len(f.calls) != 0 {
		t.Fatalf("oversize: %d %s %v", rec.Code, rec.Body, f.calls)
	}
	if rec := post(limit.MaxBytes, part[:1], "", "one"); rec.Code != http.StatusBadRequest || len(f.calls) != 0 {
		t.Fatalf("short part: %d %v", rec.Code, f.calls)
	}
	var receipt proto.UploadProgress
	rec = post(limit.MaxBytes, part, "", "one")
	if json.Unmarshal(rec.Body.Bytes(), &receipt) != nil || receipt.Next == "" {
		t.Fatalf("first part: %d", rec.Code)
	}
	if rec := post(0, nil, receipt.Next, "two"); rec.Code != http.StatusConflict || f.aborted {
		t.Fatal("another device could cancel the upload")
	}
	if rec := post(0, nil, receipt.Next, "one"); rec.Code != http.StatusNoContent || !f.aborted {
		t.Fatal("cancel did not abort the partial upload")
	}
}

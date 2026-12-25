package screencursor

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestSampleRecordsEncodeTheHotspotAndClearInvalidSamples(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "spec", "fixtures", "screen-cursor", "records.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Sample json.RawMessage
		Hex    string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range cases {
		var wire bytes.Buffer
		copySamples(&wire, strings.NewReader(string(fixture.Sample)+"\n"))
		if got := hex.EncodeToString(wire.Bytes()); got != fixture.Hex {
			t.Fatalf("sample %s = %s, want %s", fixture.Sample, got, fixture.Hex)
		}
	}
}

func TestSamplerRequiresAnAuthenticatedScreenPairBeforeOpening(t *testing.T) {
	t.Parallel()
	s := New(Config{OS: "darwin", Start: func(context.Context) (Source, error) {
		t.Fatal("started an unverified pair")
		return nil, nil
	}})
	_, err := s.Serve([]byte(`{"id":"cursor","pair":"other"}`), func(pair string) bool { return pair == "signed" },
		func(string, io.Closer) bool { t.Fatal("attached an unverified pair"); return false }, nil)
	var refusal *rpc.Error
	if !errors.As(err, &refusal) || refusal.Code != "not_signed_in" || s.active.Load() != 0 {
		t.Fatalf("unauthenticated dial = %v, active = %d", err, s.active.Load())
	}
}

func TestHotspotClampsAllEdgesAndUsesTheDisplayUnion(t *testing.T) {
	t.Parallel()
	one := [][4]float64{{0, 0, 1280, 720}}
	multi := [][4]float64{{0, 0, 1280, 720}, {-600, 100, 600, 400}, {300, 720, 800, 450}}
	for _, tc := range []struct {
		name     string
		pointer  [2]float64
		displays [][4]float64
		want     [4]uint32
	}{
		{"left", [2]float64{0, 360}, one, [4]uint32{0, 360, 1280, 720}},
		{"right", [2]float64{1280, 360}, one, [4]uint32{1279, 360, 1280, 720}},
		{"top", [2]float64{640, 720}, one, [4]uint32{640, 0, 1280, 720}},
		{"bottom", [2]float64{640, 0}, one, [4]uint32{640, 719, 1280, 720}},
		{"left display corner", [2]float64{-600, 100}, multi, [4]uint32{0, 1070, 1880, 1170}},
		{"upper display corner", [2]float64{300, 1170}, multi, [4]uint32{900, 0, 1880, 1170}},
		{"outer bottom-right", [2]float64{1280, 0}, multi, [4]uint32{1879, 1169, 1880, 1170}},
		{"seam", [2]float64{0, 500}, multi, [4]uint32{600, 670, 1880, 1170}},
		{"gap", [2]float64{-300, 50}, multi, [4]uint32{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hotspot(desktopSample{Pointer: &tc.pointer, Displays: tc.displays}); got != tc.want {
				t.Fatalf("hotspot = %v, want %v", got, tc.want)
			}
		})
	}
}

type fakeSource struct {
	*io.PipeReader
	reaped *atomic.Int32
}

func (s fakeSource) Wait() error { s.reaped.Add(1); return nil }

type recordingMux struct {
	mu      sync.Mutex
	streams map[string]io.ReadWriteCloser
	aborted map[string]error
}

func (m *recordingMux) Open(string) error { return nil }
func (m *recordingMux) Start(id string, conn io.ReadWriteCloser) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streams[id] = conn
}
func (m *recordingMux) Abort(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.aborted[id] = err
}

func keepPair(string, io.Closer) bool { return true }
func signedPair(pair string) bool     { return pair == "signed" }

func dial(s *Server, mux *recordingMux, id string, attach func(string, io.Closer) bool) error {
	_, err := s.Serve(json.RawMessage(fmt.Sprintf(`{"id":%q,"pair":"signed"}`, id)), signedPair, attach, mux)
	return err
}

func cursorErrorCode(err error) string {
	var refusal *rpc.Error
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	return ""
}

func TestServeStreamsReadOnlyAndCloseReapsTheSampler(t *testing.T) {
	t.Parallel()
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	var reaped atomic.Int32
	s := New(Config{OS: "darwin", Start: func(context.Context) (Source, error) {
		return fakeSource{reader, &reaped}, nil
	}})
	mux := &recordingMux{streams: map[string]io.ReadWriteCloser{}}
	if err := dial(s, mux, "cursor", keepPair); err != nil {
		t.Fatal(err)
	}
	stream := mux.streams["cursor"]
	t.Cleanup(func() { _ = stream.Close() })
	go func() {
		_, _ = io.WriteString(writer, `{"pointer":[320,540],"displays":[[0,0,1280,720]]}`+"\n")
	}()
	var record [16]byte
	if _, err := io.ReadFull(stream, record[:]); err != nil || hex.EncodeToString(record[:]) != "00000140000000b400000500000002d0" {
		t.Fatalf("stream record = %x, %v", record, err)
	}
	if _, err := stream.Write([]byte{1}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write to read-only stream = %v", err)
	}
	if err := stream.Close(); err != nil || s.active.Load() != 0 || reaped.Load() != 1 {
		t.Fatalf("close = %v, active = %d, reaped = %d", err, s.active.Load(), reaped.Load())
	}
}

func TestServeCapsConcurrentSamplersAndRollsBackALostPair(t *testing.T) {
	t.Parallel()
	var started, reaped atomic.Int32
	s := New(Config{OS: "darwin", Start: func(context.Context) (Source, error) {
		started.Add(1)
		reader, writer := io.Pipe()
		t.Cleanup(func() { _ = writer.Close() })
		return fakeSource{reader, &reaped}, nil
	}})
	mux := &recordingMux{streams: map[string]io.ReadWriteCloser{}, aborted: map[string]error{}}
	t.Cleanup(func() {
		for _, stream := range mux.streams {
			_ = stream.Close()
		}
	})
	var calls sync.WaitGroup
	errs := make(chan error, 8)
	for i := range cap(errs) {
		calls.Go(func() { errs <- dial(s, mux, fmt.Sprint(i), keepPair) })
	}
	calls.Wait()
	close(errs)
	busy := 0
	for err := range errs {
		if cursorErrorCode(err) == "busy" {
			busy++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if busy != 4 || len(mux.streams) != 4 || started.Load() != 4 {
		t.Fatalf("busy = %d, streams = %d, starts = %d", busy, len(mux.streams), started.Load())
	}
	for _, stream := range mux.streams {
		_ = stream.Close()
		break
	}
	if err := dial(s, mux, "lost-pair", func(string, io.Closer) bool { return false }); cursorErrorCode(err) != "not_signed_in" {
		t.Fatalf("attach after pair ended = %v", err)
	}
	if mux.streams["lost-pair"] != nil || cursorErrorCode(mux.aborted["lost-pair"]) != "not_signed_in" || s.active.Load() != 3 || reaped.Load() != 2 {
		t.Fatalf("rollback = %v, active = %d, reaped = %d", mux.aborted, s.active.Load(), reaped.Load())
	}
	if err := dial(s, mux, "replacement", keepPair); err != nil || s.active.Load() != 4 {
		t.Fatalf("replacement = %v, active = %d", err, s.active.Load())
	}
}

// Package screencursor samples the macOS WindowServer pointer independently of video encoding.
package screencursor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const maxStreams = 4

type streamMux interface {
	Open(string) error
	Start(string, io.ReadWriteCloser)
	Abort(string, error)
}

// Source delivers AppKit samples. Close unblocks reads, and Wait reaps the sampler.
type Source interface {
	io.ReadCloser
	Wait() error
}

type Config struct {
	OS    string
	Start func(context.Context) (Source, error)
}

// Server limits the independent samplers without consuming video slots.
type Server struct {
	platform string
	start    func(context.Context) (Source, error)
	active   atomic.Int32
}

func New(cfg Config) *Server {
	if cfg.OS == "" {
		cfg.OS = runtime.GOOS
	}
	if cfg.Start == nil {
		cfg.Start = startNative
	}
	return &Server{platform: cfg.OS, start: cfg.Start}
}

func (s *Server) Serve(raw json.RawMessage, signedIn func(string) bool, attach func(string, io.Closer) bool, mux streamMux) (any, error) {
	var request devicewire.ScreenDial
	if err := json.Unmarshal(raw, &request); err != nil || request.ID == "" || request.Pair == "" {
		return nil, errors.New("screen.cursor: need id and pair")
	}
	if !signedIn(request.Pair) {
		return nil, &rpc.Error{Code: "not_signed_in", Message: "the paired screen-sharing stream has not signed in"}
	}
	if s.platform != "darwin" {
		return nil, &rpc.Error{Code: "video_unavailable", Message: "the system pointer is not available on this node"}
	}
	if s.active.Add(1) > maxStreams {
		s.active.Add(-1)
		return nil, &rpc.Error{Code: "busy", Message: "too many screen pointer streams"}
	}
	stream, err := s.open()
	if err != nil {
		s.active.Add(-1)
		return nil, err
	}
	if err := mux.Open(request.ID); err != nil {
		_ = stream.Close()
		return nil, err
	}
	if !attach(request.Pair, stream) {
		_ = stream.Close()
		err := &rpc.Error{Code: "not_signed_in", Message: "the paired screen-sharing stream closed"}
		mux.Abort(request.ID, err)
		return nil, err
	}
	mux.Start(request.ID, stream)
	return struct{}{}, nil
}

type readStream struct {
	*io.PipeReader
	stop     func()
	finished <-chan struct{}
}

func (s *readStream) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func (s *readStream) Close() error {
	err := s.PipeReader.Close()
	s.stop()
	<-s.finished
	return err
}

func (s *Server) open() (*readStream, error) {
	ctx, cancel := context.WithCancel(context.Background())
	source, err := s.start(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	read, write := io.Pipe()
	finished := make(chan struct{})
	stop := sync.OnceFunc(func() {
		cancel()
		_ = source.Close()
	})
	go func() {
		defer close(finished)
		defer s.active.Add(-1)
		defer write.Close()
		copySamples(write, source)
		stop()
		_ = source.Wait()
	}()
	return &readStream{PipeReader: read, stop: stop, finished: finished}, nil
}

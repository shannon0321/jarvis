package mcpclient

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

const stdioQueueSize = 32

// NewStdio takes ownership of a bidirectional stdio connection. Close must unblock
// both Read and Write. For a child process, the launcher supplies a connection
// whose Close also stops and reaps the isolated process group.
func NewStdio(conn io.ReadWriteCloser) *Client {
	s := &stdioTransport{
		conn: conn, done: make(chan struct{}),
		writes: make(chan writeRequest), controls: make(chan any, stdioQueueSize),
		pending: make(map[uint64]*pendingCall),
	}
	s.workers.Go(s.read)
	s.workers.Go(s.write)
	return &Client{transport: s, oldestVersion: "2024-11-05"}
}

type stdioTransport struct {
	conn      io.ReadWriteCloser
	workers   sync.WaitGroup
	stopOnce  sync.Once
	done      chan struct{}
	endErr    error
	closeErr  error
	writes    chan writeRequest
	controls  chan any
	pendingMu sync.Mutex
	pending   map[uint64]*pendingCall
}

type writeRequest struct {
	ctx   context.Context
	frame []byte
	done  chan writeResult
}

type writeResult struct {
	started bool
	err     error
}

type pendingCall struct {
	reply    chan message
	progress chan Progress
}

// report keeps recent updates when the consumer is busy. Only the reader sends
// progress, so dropping the oldest update always leaves room for the newest.
func (p *pendingCall) report(update Progress) {
	select {
	case p.progress <- update:
		return
	default:
	}
	select {
	case <-p.progress:
	default:
	}
	p.progress <- update
}

func (s *stdioTransport) exchange(ctx context.Context, _ session, req request, progress func(Progress)) (response, error) {
	p := &pendingCall{reply: make(chan message, 1)}
	if progress != nil {
		p.progress = make(chan Progress, stdioQueueSize)
	}
	s.pendingMu.Lock()
	s.pending[req.id] = p
	s.pendingMu.Unlock()
	defer s.remove(req.id)

	written := s.send(ctx, req.frame)
	if written.err != nil {
		if written.started {
			return response{}, uncertain(req, written.err)
		}
		return response{}, written.err
	}

	var interrupted error
	for interrupted == nil {
		select {
		case reply := <-p.reply:
			// The reader queues earlier progress before publishing the response.
			for len(p.progress) > 0 && ctx.Err() == nil {
				progress(<-p.progress)
			}
			return response{message: reply}, nil
		case update := <-p.progress:
			if ctx.Err() == nil {
				progress(update)
			}
		case <-ctx.Done():
			interrupted = ctx.Err()
		case <-s.done:
			interrupted = s.endErr
		}
	}
	s.remove(req.id)
	select {
	case reply := <-p.reply:
		return response{message: reply}, nil
	default:
	}
	if ctx.Err() != nil && req.method != "initialize" {
		s.queueControl(cancellation(req.id))
	}
	return response{}, uncertain(req, interrupted)
}

func (s *stdioTransport) notify(ctx context.Context, _ session, v any) error {
	frame, err := encode(v)
	if err != nil {
		return err
	}
	return s.send(ctx, frame).err
}

func (s *stdioTransport) send(ctx context.Context, frame []byte) writeResult {
	job := writeRequest{ctx: ctx, frame: frame, done: make(chan writeResult, 1)}
	select {
	case <-ctx.Done():
		return writeResult{err: ctx.Err()}
	case <-s.done:
		return writeResult{err: s.endErr}
	case s.writes <- job:
		return <-job.done
	}
}

func (s *stdioTransport) queueControl(v any) {
	select {
	case <-s.done:
	case s.controls <- v:
	default:
		s.stop(fmt.Errorf("%w: stdio control queue", ErrLimit))
	}
}

func (s *stdioTransport) write() {
	for {
		select {
		case <-s.done:
			return
		case job := <-s.writes:
			job.done <- s.writeFrame(job.ctx, job.frame)
		case v := <-s.controls:
			ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
			frame, err := encode(v)
			if err == nil {
				err = s.writeFrame(ctx, frame).err
			}
			cancel()
			if err != nil {
				s.stop(err)
			}
		}
	}
}

func (s *stdioTransport) writeFrame(ctx context.Context, frame []byte) writeResult {
	if err := ctx.Err(); err != nil {
		return writeResult{err: err}
	}
	select {
	case <-s.done:
		return writeResult{err: s.endErr}
	default:
	}
	// Closing the endpoint interrupts a blocked write to an unresponsive peer.
	var writing atomic.Bool
	writing.Store(true)
	interrupt := context.AfterFunc(ctx, func() {
		if writing.Swap(false) {
			s.stop(ctx.Err())
		}
	})
	n, err := s.conn.Write(append(frame, '\n'))
	writing.Store(false)
	interrupt()
	if err == nil && n != len(frame)+1 {
		err = io.ErrShortWrite
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		s.stop(err)
	}
	return writeResult{started: true, err: err}
}

func (s *stdioTransport) read() {
	scanner := newFrameScanner(s.conn)
	scanner.Split(scanStdioLine)
	for scanner.Scan() {
		m, err := decode(scanner.Bytes())
		if err != nil {
			s.stop(err)
			return
		}
		if reply := m.serverReply(); reply != nil {
			s.queueControl(reply)
			continue
		}
		if m.Method == "" {
			id := m.responseID()
			s.pendingMu.Lock()
			if p := s.pending[id]; p != nil {
				delete(s.pending, id)
				p.reply <- m
			}
			s.pendingMu.Unlock()
			continue
		}
		id, update := m.progress()
		s.pendingMu.Lock()
		if p := s.pending[id]; p != nil && p.progress != nil {
			p.report(update)
		}
		s.pendingMu.Unlock()
	}
	s.stop(scannerEnd(scanner))
}

func scanStdioLine(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, bytes.TrimSuffix(data[:i], []byte{'\r'}), nil
	}
	if atEOF && len(data) != 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

func (s *stdioTransport) remove(id uint64) {
	s.pendingMu.Lock()
	delete(s.pending, id)
	s.pendingMu.Unlock()
}

func (s *stdioTransport) stop(err error) {
	s.stopOnce.Do(func() {
		s.endErr = err
		close(s.done)
		s.closeErr = s.conn.Close()
	})
}

func (s *stdioTransport) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *stdioTransport) close(session) error {
	s.stop(ErrClosed)
	s.workers.Wait()
	return s.closeErr
}

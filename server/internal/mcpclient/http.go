package mcpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
)

const (
	sessionHeader  = "Mcp-Session-Id"
	versionHeader  = "Mcp-Protocol-Version"
	maxStreamBytes = 2 * maxFrameBytes
)

var errHTTPTransport = errors.New("MCP HTTP transport failed")
var errConnectionRefused = errors.New("MCP connection refused")

// DiscoveryFailure returns a diagnostic code without exposing endpoint, headers or upstream text.
func DiscoveryFailure(err error) string {
	var status *HTTPError
	switch {
	case errors.Is(err, errConnectionRefused):
		return "connection_refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &status) && status.StatusCode == http.StatusUnauthorized:
		return "http_401_auth_required"
	default:
		return "protocol"
	}
}

// HTTPError reports a peer's HTTP status without exposing the endpoint or headers.
type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("MCP HTTP status %d", e.StatusCode)
}

// ParseHTTPEndpoint validates the URL form. A loopback transport must also
// constrain the address it dials, since localhost can be resolved by the OS.
func ParseHTTPEndpoint(endpoint string, loopback bool) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("MCP endpoint must be an HTTP(S) URL without userinfo or fragment")
	}
	if loopback {
		host := strings.TrimSuffix(u.Host, ":"+u.Port())
		if host != "localhost" && host != "127.0.0.1" && host != "[::1]" || strings.Contains(endpoint, "#") {
			return nil, errors.New("Node MCP endpoint must be a loopback URL without a fragment")
		}
	}
	return u, nil
}

// NewHTTP opens a Streamable HTTP client for an HTTP or HTTPS endpoint. It copies
// the headers. A caller-supplied transport must send requests without replaying
// them. A nil transport uses http.DefaultTransport.
func NewHTTP(endpoint string, headers http.Header, transport http.RoundTripper) (*Client, error) {
	u, err := ParseHTTPEndpoint(endpoint, false)
	if err != nil {
		return nil, err
	}
	lifetime, stop := context.WithCancel(context.Background())
	h := &httpTransport{
		endpoint: u.String(), headers: headers.Clone(), lifetime: lifetime, stop: stop,
		client: http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	return &Client{transport: h, oldestVersion: "2025-03-26"}, nil
}

type httpTransport struct {
	endpoint string
	headers  http.Header
	client   http.Client
	lifetime context.Context
	stop     context.CancelFunc

	controlMu sync.Mutex
	controls  sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

func (h *httpTransport) exchange(ctx context.Context, s session, req request, progress func(Progress)) (response, error) {
	if err := ctx.Err(); err != nil {
		return response{}, err
	}
	if h.lifetime.Err() != nil {
		return response{}, ErrClosed
	}
	requestCtx, release := h.requestContext(ctx)
	defer release()
	reply, err := h.receive(requestCtx, s, req, progress)
	if err == nil {
		return reply, nil
	}
	if status, ok := err.(*HTTPError); ok && status.StatusCode < 500 && status.StatusCode != http.StatusRequestTimeout {
		return response{}, err
	}
	if ctx.Err() != nil {
		if req.method != "initialize" {
			h.queueCancellation(s, req.id)
		}
		return response{}, uncertain(req, ctx.Err())
	}
	return response{}, uncertain(req, err)
}

func (h *httpTransport) receive(ctx context.Context, s session, req request, progress func(Progress)) (response, error) {
	res, err := h.send(ctx, s, http.MethodPost, req.frame)
	if err != nil {
		return response{}, err
	}
	defer res.Body.Close()
	if err := checkStatus(res); err != nil {
		return response{}, err
	}
	if req.method == "initialize" {
		s.id = res.Header.Get(sessionHeader)
		if !visibleASCII(s.id) {
			return response{}, ErrProtocol
		}
	}
	mediaType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	switch mediaType {
	case "application/json":
		if res.ContentLength > maxFrameBytes {
			return response{}, ErrLimit
		}
		frame, err := io.ReadAll(io.LimitReader(res.Body, maxFrameBytes+1))
		if err != nil {
			return response{}, httpReadError(err)
		}
		m, err := decode(frame)
		if err != nil {
			return response{}, err
		}
		if m.Method != "" || m.responseID() != req.id {
			return response{}, ErrProtocol
		}
		return response{message: m, sessionID: s.id}, nil
	case "text/event-stream":
		body := &io.LimitedReader{R: res.Body, N: maxStreamBytes + 1}
		m, err := receiveSSE(body, func(m message) (bool, error) {
			if m.Method == "" {
				if m.responseID() != req.id {
					return false, ErrProtocol
				}
				return true, nil
			}
			if reply := m.serverReply(); reply != nil {
				if err := h.postNotification(ctx, s, reply); err != nil {
					return false, fmt.Errorf("MCP upstream reply: %w", err)
				}
				return false, nil
			}
			if progress != nil {
				if id, update := m.progress(); id == req.id && ctx.Err() == nil {
					progress(update)
				}
			}
			return false, nil
		})
		if body.N == 0 {
			return response{}, ErrLimit
		}
		return response{message: m, sessionID: s.id}, err
	default:
		return response{}, ErrProtocol
	}
}

func visibleASCII(s string) bool {
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func (h *httpTransport) requestContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(h.lifetime, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (h *httpTransport) notify(ctx context.Context, s session, v any) error {
	ctx, release := h.requestContext(ctx)
	defer release()
	return h.postNotification(ctx, s, v)
}

func (h *httpTransport) postNotification(ctx context.Context, s session, v any) error {
	frame, err := encode(v)
	if err != nil {
		return err
	}
	res, err := h.send(ctx, s, http.MethodPost, frame)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return checkStatus(res)
}

func (h *httpTransport) queueCancellation(s session, id uint64) {
	h.controlMu.Lock()
	defer h.controlMu.Unlock()
	if h.lifetime.Err() != nil {
		return
	}
	h.controls.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
		defer cancel()
		_ = h.postNotification(ctx, s, cancellation(id))
	})
}

func (h *httpTransport) send(ctx context.Context, s session, method string, frame []byte) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, h.endpoint, bytes.NewReader(frame))
	if err != nil {
		return nil, errHTTPTransport
	}
	// A POST body cannot be reconstructed even if caller headers include an idempotency key.
	r.GetBody = nil
	for name, values := range h.headers {
		for _, value := range values {
			r.Header.Add(name, value)
		}
	}
	r.Header.Set("Accept", "application/json, text/event-stream")
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Del(sessionHeader)
	r.Header.Del(versionHeader)
	if s.id != "" {
		r.Header.Set(sessionHeader, s.id)
	}
	if s.version != "" {
		r.Header.Set(versionHeader, s.version)
	}
	res, err := h.client.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil, errConnectionRefused
		}
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return nil, context.DeadlineExceeded
		}
		return nil, errHTTPTransport
	}
	return res, nil
}

func (h *httpTransport) closed() bool { return h.lifetime.Err() != nil }

func (h *httpTransport) close(s session) error {
	h.closeOnce.Do(func() {
		h.controlMu.Lock()
		h.stop()
		h.controlMu.Unlock()
		h.controls.Wait()
		if s.id == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
		defer cancel()
		res, err := h.send(ctx, s, http.MethodDelete, nil)
		if err != nil {
			h.closeErr = err
			return
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed && res.StatusCode != http.StatusNotFound {
			h.closeErr = checkStatus(res)
		}
	})
	return h.closeErr
}

func checkStatus(res *http.Response) error {
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return &HTTPError{StatusCode: res.StatusCode}
	}
	return nil
}

func httpReadError(err error) error {
	switch {
	case errors.Is(err, io.EOF):
		return io.EOF
	case errors.Is(err, io.ErrUnexpectedEOF):
		return io.ErrUnexpectedEOF
	default:
		return errHTTPTransport
	}
}

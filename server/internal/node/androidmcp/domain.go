// Package androidmcp owns the node's built-in Android MCP process and phone observations.
package androidmcp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
)

const (
	Capability   = nodeproto.AndroidMCP
	StatusMethod = nodeproto.AndroidStatus
	Source       = nodeproto.AndroidSource
	IdleTimeout  = 5 * time.Minute
)

func Supported() bool { return runtime.GOOS == "linux" || runtime.GOOS == "darwin" }

type Command struct {
	Path string
	Args []string
	Dir  string
	Env  []string
}

type Executor interface {
	LookPath(string) (string, error)
	Output(context.Context, Command) ([]byte, error)
	Start(context.Context, Command) (io.ReadWriteCloser, error)
}

type Clock interface {
	WithTimeout(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

type Dependencies struct {
	Home     string
	Executor Executor
	Clock    Clock
}

type Domain struct {
	exec    Executor
	clock   Clock
	cache   string
	home    string
	path    string
	sdk     string
	install chan struct{}
}

func New(deps Dependencies) *Domain {
	if deps.Executor == nil {
		deps.Executor = hostExecutor{}
	}
	if deps.Clock == nil {
		deps.Clock = hostClock{}
	}
	sdk := os.Getenv("ANDROID_HOME")
	if sdk == "" && runtime.GOOS == "darwin" {
		sdk = filepath.Join(deps.Home, "Library", "Android", "sdk")
	}
	return &Domain{
		exec: deps.Executor, clock: deps.Clock, home: deps.Home, path: os.Getenv("PATH"), sdk: sdk,
		cache: filepath.Join(deps.Home, ".persona", "tools", "mobile-mcp"), install: make(chan struct{}, 1),
	}
}

type hostClock struct{}

func (hostClock) WithTimeout(ctx context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, duration)
}

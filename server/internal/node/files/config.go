package files

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Clock supplies cache timestamps and the deadline used by concurrent stat calls.
type Clock interface {
	Now() time.Time
	Timer(time.Duration) (<-chan time.Time, func())
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }
func (wallClock) Timer(d time.Duration) (<-chan time.Time, func()) {
	timer := time.NewTimer(d)
	return timer.C, func() { timer.Stop() }
}

// DiscoveryPolicy bounds implicit reads to the selected folder.
type DiscoveryPolicy interface {
	Allows(scope, path string) bool
	CanGitWalk(scope string) bool
}

// Config supplies the node's path policy, filesystem operations and Git commands.
type Config struct {
	Home         string
	AgentSecret  func(string) bool
	Logf         func(string, ...any)
	Workspaces   func(context.Context) (proto.WorkspacesResponse, error)
	RecentDirs   func() []proto.RecentDir
	GitSignature func(context.Context, string) string
	AfterWrite   func()
	Discovery    DiscoveryPolicy
	// ConversationPath maps a resolved path an agent conversation names in a profile of its own (an Antigravity
	// session's brain under its isolated home) to where the node keeps it, and the conversation's folder the result
	// must stay in; ok false leaves the path as it is (resolve).
	ConversationPath func(path string) (mapped, root string, ok bool)

	RealPath      func(string) (string, error)
	StatPath      func(string) (string, os.FileInfo, error)
	OffLimits     func(string) error
	TooManyLinks  error
	ExplainDenied func(string, error) error
	GitCommand    func(context.Context, string, ...string) *exec.Cmd
	IgnoreCommand func(context.Context, string) *exec.Cmd
	Open          func(string) (ReadHandle, error)
	Size          func(os.FileInfo) int64
	IsSysfs       func(ReadHandle) (bool, error)
	StatTimeout   time.Duration
	Clock         Clock
}

// Service handles file operations and watches through the node path policy.
type Service struct {
	config            Config
	findMu            sync.Mutex
	finds             map[string]*findEntry
	namesMu           sync.Mutex
	users             map[int]string
	groups            map[int]string
	dataDirOnce       sync.Once
	dataDirsByPath    []string
	fsw               fsWatcher
	mfUps             machineFileUploads
	fileOps           fileOperations
	uploadMaxBytes    int64
	beforeWriteVerify func()
	afterPreviewRead  func()
}

func New(config Config) *Service {
	if config.Open == nil {
		config.Open = func(path string) (ReadHandle, error) { return os.Open(path) }
	}
	if config.Size == nil {
		config.Size = os.FileInfo.Size
	}
	if config.IsSysfs == nil {
		config.IsSysfs = fileReadIsSysfs
	}
	if config.StatTimeout == 0 {
		config.StatTimeout = 3 * time.Second
	}
	if config.Clock == nil {
		config.Clock = wallClock{}
	}
	svc := &Service{config: config, finds: map[string]*findEntry{}, users: map[int]string{}, groups: map[int]string{}}
	if config.RealPath == nil {
		svc.config.RealPath = svc.RealPath
	}
	if config.StatPath == nil {
		svc.config.StatPath = svc.StatSafe
	}
	if config.OffLimits == nil {
		svc.config.OffLimits = svc.OffLimitsResolved
	}
	if config.TooManyLinks == nil {
		svc.config.TooManyLinks = ErrTooManyLinks
	}
	if config.ExplainDenied == nil {
		svc.config.ExplainDenied = func(_ string, err error) error { return err }
	}
	svc.fileOps.now = config.Clock.Now
	return svc
}

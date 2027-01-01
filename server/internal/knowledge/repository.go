package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/knowledgeindex"
	"github.com/shannon0321/jarvis/server/internal/mcptrace"

	"golang.org/x/sync/semaphore"
	"golang.org/x/sync/singleflight"
)

type Store struct {
	Mode   string `json:"mode"`
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
	URL    string `json:"url,omitempty"`
	Branch string `json:"branch"`
}

type Status struct {
	Mode      string `json:"mode"`
	Mounted   bool   `json:"mounted"`
	GitRepo   bool   `json:"git_repo"`
	Branch    string `json:"branch"`
	Sync      string `json:"sync"`
	Documents int    `json:"documents"`
	Chunks    int    `json:"chunks"`
	Revision  string `json:"revision"`
}

type Git func(ctx context.Context, dir string, args ...string) (string, error)

type gitWithInput func(ctx context.Context, dir, stdin string, args ...string) (string, error)

type Options struct {
	StateDir string
	Now      func() time.Time
	Git      Git
}

type Engine struct {
	cacheMu   sync.Mutex
	cached    atomic.Pointer[searchSnapshot]
	documents singleflight.Group
	// access admits one writer at a time in this process. Readers never take it.
	access   *semaphore.Weighted
	state    string
	now      func() time.Time
	run      Git
	runInput gitWithInput
	// budget bounds one write, and patience the part of it spent waiting for other writers.
	budget, patience time.Duration
	nameTimeout      time.Duration
	checkoutMu       sync.Mutex
	checkouts        checkoutCache
	observe          func(event, detail string) // set by tests
}

func New(opts Options) *Engine {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	var runInput gitWithInput
	if opts.Git == nil {
		opts.Git = runGit
		runInput = runGitInput
	}
	return &Engine{access: semaphore.NewWeighted(1), state: opts.StateDir, now: opts.Now, run: opts.Git, runInput: runInput,
		budget: writeBudget, patience: lockBudget}
}

// Every Git call is bounded, so a hung remote or hook cannot hold an operation open.
const (
	gitLocalTimeout   = 30 * time.Second
	gitNetworkTimeout = 60 * time.Second
	gitCloneTimeout   = 2 * time.Minute
	// gitWaitDelay is how long a cancelled Git has to exit, and then its helpers to release its pipes.
	gitWaitDelay = 5 * time.Second
)

// gitSubcommand is the command args run, past any leading -c settings.
func gitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] != "-c" {
			return args[i]
		}
		i++
	}
	return ""
}

func gitTimeout(args []string) time.Duration {
	switch gitSubcommand(args) {
	case "clone":
		return gitCloneTimeout
	case "fetch", "push":
		return gitNetworkTimeout
	}
	return gitLocalTimeout
}

func gitCommand(ctx context.Context, dir string, args []string) *exec.Cmd {
	// Ignore alternate repositories and index files inherited from a caller's
	// Git hook. Scope protocols to ordinary Git transports.
	cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs", "-c", "protocol.ext.allow=never"}, args...)...)
	cmd.Dir = dir
	for _, item := range cmd.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if !strings.HasPrefix(key, "GIT_") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	// SIGTERM lets Git remove its lock files. Windows has no such signal.
	cmd.Cancel = func() error {
		if cmd.Process.Signal(syscall.SIGTERM) != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = gitWaitDelay
	return cmd
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	bounded, cancel := context.WithTimeout(ctx, gitTimeout(args))
	defer cancel()
	out, err := gitCommand(bounded, dir, args).Output()
	// ErrWaitDelay follows a successful exit: a helper that outlives Git, such as an
	// SSH ControlPersist master, kept a pipe open.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if bounded.Err() != nil {
			return "", fmt.Errorf("git %s timed out", gitSubcommand(args))
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s failed (exit %d)", gitSubcommand(args), exit.ExitCode())
		}
		return "", fmt.Errorf("git %s could not start", gitSubcommand(args))
	}
	return string(out), nil
}

func (e *Engine) load() (Store, error) {
	var s Store
	f, err := os.Open(filepath.Join(e.state, "store.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s, errors.New("knowledge store is not mounted")
	}
	if err != nil {
		return s, errors.New("could not open knowledge configuration")
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(&s) != nil {
		return s, errors.New("invalid knowledge configuration")
	}
	if err := s.validate(); err != nil {
		return Store{}, err
	}
	return s, nil
}

func (s Store) validate() error {
	if !filepath.IsAbs(s.Path) || strings.TrimSpace(s.Branch) == "" || strings.HasPrefix(s.Branch, "-") {
		return errors.New("store requires a repository directory and branch")
	}
	switch s.Mode {
	case "local":
		if s.Remote != "" || s.URL != "" {
			return errors.New("local store cannot publish to a remote")
		}
	case "remote":
		if strings.TrimSpace(s.Remote) == "" || strings.HasPrefix(s.Remote, "-") || !allowedURL(s.URL) {
			return errors.New("remote store requires a named Git remote and a URL without embedded credentials")
		}
	default:
		return errors.New("store mode must be local or remote")
	}
	return nil
}

func allowedURL(value string) bool {
	if strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\x00") || strings.Contains(value, "::") {
		return false
	}
	if filepath.IsAbs(value) {
		return true
	}
	if !strings.Contains(value, "://") {
		server, path, ok := strings.Cut(value, ":")
		return ok && server != "" && path != "" && !strings.ContainsAny(server, "/\\ ")
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return u.User == nil
	case "ssh":
		_, password := u.User.Password()
		return !password
	default:
		return false
	}
}

// Configure binds an existing checkout or initializes a new local checkout.
func (e *Engine) Configure(ctx context.Context, s Store) error {
	return e.configure(ctx, s, nil)
}

var ErrStoreRevision = errors.New("knowledge store configuration changed")

func (e *Engine) Reconfigure(ctx context.Context, s Store, expected string) error {
	return e.configure(ctx, s, &expected)
}

func storeRevision(s Store) string {
	data, _ := json.Marshal(s)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// Check is what Reconfigure refuses before it touches anything: s with its defaults filled in must be a store.
func (e *Engine) Check(s Store) error {
	_, err := e.normalize(s)
	return err
}

// normalize is s with its defaults filled in (the local checkout, origin, the knowledge branch), checked.
func (e *Engine) normalize(s Store) (Store, error) {
	if s.Path == "" && s.Mode == "local" {
		s.Path = filepath.Join(e.state, "repo")
	}
	if s.Mode == "remote" && s.Remote == "" {
		s.Remote = "origin"
	}
	if s.Branch == "" {
		s.Branch = "knowledge"
	}
	path, err := filepath.Abs(s.Path)
	if err != nil || s.Path == "" {
		return s, errors.New("a Git checkout is required")
	}
	s.Path = path
	return s, s.validate()
}

func (e *Engine) configure(ctx context.Context, s Store, expected *string) error {
	s, err := e.normalize(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.state, 0700); err != nil {
		return errors.New("could not prepare knowledge state directory")
	}
	ctx, cancel := context.WithTimeout(ctx, e.budget)
	defer cancel()
	waits := waiter{left: e.patience}
	release, err := e.queue(ctx, &waits)
	if err != nil {
		return err
	}
	defer release()
	if err := waits.lock(ctx, filepath.Join(e.state, "store.lock"), true, func() error {
		return e.bind(ctx, s, expected)
	}); err != nil {
		return err
	}
	// Searches only read the index, so build it now rather than leave each of them to
	// tokenize the corpus. It is derived: if this fails, they do.
	if r, err := e.open(ctx, s); err == nil {
		if idx, err := e.openIndex(ctx); err == nil {
			defer idx.Close()
			_ = waits.snapshot(ctx, idx, func(tx *knowledgeindex.Tx) error { return reindex(ctx, r, tx) })
		}
	}
	return nil
}

func (e *Engine) bind(ctx context.Context, s Store, expected *string) error {
	if _, err := os.Lstat(filepath.Join(e.state, "store.json")); err == nil {
		current, err := e.load()
		if err != nil {
			return err
		}
		if expected != nil && *expected != storeRevision(current) {
			return ErrStoreRevision
		}
		if current == s {
			return e.validateMount(ctx, s)
		}
		if expected == nil {
			return errors.New("knowledge store is already mounted")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("could not inspect knowledge configuration")
	} else if expected != nil && *expected != "" {
		return ErrStoreRevision
	}
	if err := e.validateMount(ctx, s); err != nil {
		if !emptyDirectory(s.Path) {
			return err
		}
		if err := e.initialize(ctx, s); err != nil {
			return err
		}
		if err := e.validateMount(ctx, s); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicFile(filepath.Join(e.state, "store.json"), data); err != nil {
		return errors.New("could not save knowledge configuration")
	}
	return nil
}

func (e *Engine) initialize(ctx context.Context, s Store) error {
	if s.Mode == "local" {
		if err := os.MkdirAll(s.Path, 0700); err != nil {
			return errors.New("could not create knowledge checkout")
		}
		_, err := e.run(ctx, s.Path, "init", "--initial-branch", s.Branch)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
		return errors.New("could not prepare knowledge checkout directory")
	}
	_, err := e.run(ctx, filepath.Dir(s.Path), "clone", "--no-tags", "--single-branch", "--branch", s.Branch, "--origin", s.Remote, "--", s.URL, s.Path)
	return err
}

func (e *Engine) validateMount(ctx context.Context, s Store) error {
	r, err := e.open(ctx, s)
	if err == nil && r.Mode == "remote" {
		return r.checkRemote(ctx)
	}
	return err
}

func emptyDirectory(path string) bool {
	entries, err := os.ReadDir(path)
	return errors.Is(err, os.ErrNotExist) || err == nil && len(entries) == 0
}

type repo struct {
	Store
	engine *Engine
	lock   string // the write lock, in the checkout's Git directory
	git    Git
}

func (r repo) call(ctx context.Context, args ...string) (string, error) {
	return r.git(ctx, r.Path, args...)
}

func (e *Engine) open(ctx context.Context, s Store) (repo, error) {
	r, err := e.checkout(ctx, s)
	if err != nil {
		return r, err
	}
	branch, err := r.call(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || strings.TrimSpace(branch) != s.Branch {
		return r, errors.New("knowledge checkout is on a different branch")
	}
	return r, nil
}

func (e *Engine) checkout(ctx context.Context, s Store) (repo, error) {
	r := repo{Store: s, engine: e, git: e.run}
	top, err := r.call(ctx, "rev-parse", "--show-toplevel")
	if err != nil || !sameDirectory(strings.TrimSpace(top), s.Path) {
		return r, errors.New("knowledge checkout must be a Git root")
	}
	dir, err := r.call(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return r, err
	}
	r.lock = filepath.Join(strings.TrimSpace(dir), "persona-knowledge.lock")
	return r, nil
}

func sameDirectory(a, b string) bool {
	first, firstErr := os.Stat(a)
	second, secondErr := os.Stat(b)
	return firstErr == nil && secondErr == nil && os.SameFile(first, second)
}

func (e *Engine) indexFile() string {
	return filepath.Join(e.state, "projection-"+projectionRules+".db")
}

// openIndex opens the index for a writer.
func (e *Engine) openIndex(ctx context.Context) (*knowledgeindex.Index, error) {
	idx, err := knowledgeindex.Open(ctx, e.indexFile())
	if err == nil {
		// Earlier builds kept a projection with postings here. It is derived, so nothing is lost.
		for _, suffix := range []string{"", "-wal", "-shm"} {
			_ = os.Remove(filepath.Join(e.state, "index.db"+suffix))
		}
	}
	return idx, err
}

// view reads the store. It takes no lock and waits for no writer: what it reads of the checkout
// goes through repo.stable, repo.committed or Engine.indexed.
func (e *Engine) view(ctx context.Context, f func(repo) error) error {
	s, err := e.load()
	if err != nil {
		return err
	}
	r, err := e.open(ctx, s)
	if err != nil {
		return err
	}
	return f(r)
}

func (r repo) pendingLock() string {
	return filepath.Join(filepath.Dir(r.lock), "persona-knowledge.pending.lock")
}

// tryRead admits a reader only while no writer is changing the checkout or on its way in.
func (r repo) tryRead() (func(), bool, error) {
	release, held, err := tryLock(r.pendingLock(), false)
	if err != nil || !held {
		return nil, false, err
	}
	release()
	return tryLock(r.lock, false)
}

// stable runs f while no writer can be changing the checkout, or reports false without waiting.
func (r repo) stable(f func() error) (bool, error) {
	release, held, err := r.tryRead()
	if err != nil || !held {
		return false, err
	}
	defer release()
	return true, f()
}

// quiet is stable for diagnostics that walk the whole checkout: they report busy rather than wait.
func (r repo) quiet(f func() error) error {
	stable, err := r.stable(f)
	if err == nil && !stable {
		return ErrBusy
	}
	return err
}

// diagnose is view for a diagnostic that needs a quiet checkout from start to end.
func (e *Engine) diagnose(ctx context.Context, f func(repo) error) error {
	return e.view(ctx, func(r repo) error {
		return r.quiet(func() error { return f(r) })
	})
}

// committed reads a file as the last complete version has it: with read while no writer can be
// changing the checkout, else from Git's HEAD.
func (r repo) committed(ctx context.Context, name string, read func() ([]byte, error)) (data []byte, err error) {
	stable, err := r.stable(func() (err error) {
		data, err = read()
		return err
	})
	if err != nil || stable {
		return data, err
	}
	return r.head(ctx, name)
}

// head is a file's content in HEAD, or nil when HEAD has no regular file of that name.
func (r repo) head(ctx context.Context, name string) ([]byte, error) {
	listed, err := r.call(ctx, "ls-tree", "-z", "HEAD", "--", name)
	if err != nil {
		return nil, err
	}
	entry, _, _ := strings.Cut(listed, "\t")
	fields := strings.Fields(entry)
	if len(fields) != 3 || fields[1] != "blob" || !strings.HasPrefix(fields[0], "100") {
		return nil, nil
	}
	data, err := r.call(ctx, "cat-file", "blob", fields[2])
	if err != nil {
		return nil, err
	}
	return []byte(data), nil
}

// The locks, their order and what each covers are described in locking.go.
type writer struct {
	repo
	open  func(context.Context, Store) (repo, error)
	waits waiter
}

// queue admits this process's writers one at a time, in the order they came.
func (e *Engine) queue(ctx context.Context, waits *waiter) (func(), error) {
	start := time.Now()
	bounded, cancel := context.WithTimeout(ctx, waits.left)
	defer cancel()
	err := e.access.Acquire(bounded, 1)
	spent := time.Since(start)
	waits.left -= spent
	mcptrace.LockWait(ctx, spent)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, ErrBusy
	}
	return func() { e.access.Release(1) }, nil
}

// write runs one mutating operation within the write budget, after the writers ahead of it. f
// takes the write lock, with writer.exclusive, only around its local changes.
func (e *Engine) write(ctx context.Context, open func(context.Context, Store) (repo, error), f func(context.Context, *writer) error) error {
	if _, err := os.Lstat(filepath.Join(e.state, "store.json")); errors.Is(err, os.ErrNotExist) {
		return errors.New("knowledge store is not mounted")
	}
	ctx, cancel := context.WithTimeout(ctx, e.budget)
	defer cancel()
	w := &writer{open: open, waits: waiter{left: e.patience}}
	release, err := e.queue(ctx, &w.waits)
	if err != nil {
		return err
	}
	defer release()
	return w.waits.lock(ctx, filepath.Join(e.state, "store.lock"), false, func() error {
		s, err := e.load()
		if err != nil {
			return err
		}
		if w.repo, err = open(ctx, s); err != nil {
			return err
		}
		return w.waits.lock(ctx, filepath.Join(filepath.Dir(w.lock), "persona-knowledge.queue.lock"), true, func() error {
			return f(ctx, w)
		})
	})
}

// exclusive runs f under the write lock and the index's writer, the part of a write readers can
// notice. Only local work belongs in it. The index is brought up to the checkout before, so readers
// have a complete version while f changes files, and in the same transaction as f's changes, so they
// then see the new one.
func (w *writer) exclusive(ctx context.Context, f func(context.Context, repo) error) error {
	idx, err := w.engine.openIndex(ctx)
	if err != nil {
		return err
	}
	defer idx.Close()
	// Best effort: a page that cannot be parsed must not block the write that repairs it.
	_ = w.waits.snapshot(ctx, idx, func(tx *knowledgeindex.Tx) error { return reindex(ctx, w.repo, tx) })
	return w.waits.lock(ctx, w.pendingLock(), true, func() error {
		return w.waits.lock(ctx, w.lock, true, func() error { return w.change(ctx, idx, f) })
	})
}

// change is exclusive once the write lock is held.
func (w *writer) change(ctx context.Context, idx *knowledgeindex.Index, f func(context.Context, repo) error) error {
	held := time.Now()
	defer func() { mcptrace.LockHold(ctx, time.Since(held)) }()
	changed := false
	err := w.waits.snapshot(ctx, idx, func(tx *knowledgeindex.Tx) error {
		r, err := w.open(ctx, w.Store)
		if err != nil {
			return err
		}
		if err := f(ctx, r); err != nil {
			return err
		}
		changed = true
		// The change is made: finish the index even if the caller is gone.
		return project(context.WithoutCancel(ctx), r, tx)
	})
	if changed {
		w.engine.cached.Store(nil)
		return nil // an index that could not follow names an older commit: readers see that, and the next write mends it
	}
	return err
}

func (r repo) clean(ctx context.Context) error {
	out, err := r.call(ctx, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return err
	}
	if out != "" {
		return errors.New("knowledge checkout has uncommitted changes")
	}
	for _, name := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer"} {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(r.lock), name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("knowledge checkout has a Git operation in progress")
		}
	}
	return nil
}

func (r repo) checkRemote(ctx context.Context) error {
	for _, flags := range [][]string{{"--all"}, {"--all", "--push"}} {
		out, err := r.call(ctx, append(append([]string{"remote", "get-url"}, flags...), r.Remote)...)
		if err != nil || strings.TrimSuffix(out, "\n") != r.URL {
			return errors.New("knowledge remote no longer matches its configured destination")
		}
	}
	return nil
}

// local runs a write that needs no network wholly under the write lock.
func (e *Engine) local(ctx context.Context, open func(context.Context, Store) (repo, error), f func(context.Context, repo) error) error {
	return e.write(ctx, open, func(ctx context.Context, w *writer) error {
		return w.exclusive(ctx, f)
	})
}

// settled checks for uncommitted changes while no writer is changing the checkout.
func (w *writer) settled(ctx context.Context) error {
	return w.waits.lock(ctx, w.lock, false, func() error { return w.clean(ctx) })
}

// fetch downloads the branch. Like push it runs outside the write lock.
func (w *writer) fetch(ctx context.Context) (string, error) {
	if err := w.settled(ctx); err != nil {
		return "", err
	}
	if err := w.checkRemote(ctx); err != nil {
		return "", err
	}
	if _, err := w.call(ctx, "fetch", "--no-tags", "--no-recurse-submodules", "--", w.Remote, "refs/heads/"+w.Branch); err != nil {
		return "", err
	}
	out, err := w.call(ctx, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	return strings.TrimSpace(out), err
}

// due is a file beside the locks. It is there while a commit that was to be published has not got
// out, and names the commit the remote was at: what the checkout has beyond that waits for a push.
func (r repo) due() string { return filepath.Join(filepath.Dir(r.lock), "persona-knowledge.due") }

// refresh brings the checkout up to its remote and returns the commit that is at; only what changes
// files takes the write lock. Commits that a failed push left here stay on top. A write that
// publishes stops at any other: somebody kept it back, or took it back from the remote.
func (w *writer) refresh(ctx context.Context, publishes bool) (string, error) {
	if w.Mode == "local" {
		return "", nil
	}
	remote, err := w.fetch(ctx)
	if err != nil {
		return "", err
	}
	within := func(commit, other string) bool {
		_, err := w.call(ctx, "merge-base", "--is-ancestor", commit, other)
		return err == nil
	}
	ahead := !within("HEAD", remote)
	since, _ := os.ReadFile(w.due())
	left := len(since) > 0 && within(string(since), remote)
	current := within(remote, "HEAD")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !ahead {
		_ = os.Remove(w.due())
	} else if publishes && !left {
		return "", errors.New("the knowledge checkout has commits its remote lacks, and no failed push left them there; publish them with personad knowledge repo push, or take them back")
	}
	if current {
		return remote, nil
	}
	return remote, w.exclusive(ctx, func(ctx context.Context, r repo) error {
		if err := r.clean(ctx); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Stopped half way, a merge would leave the checkout for the owner to repair. HEAD stays on its
		// branch all the while, so that others can read.
		ctx = context.WithoutCancel(ctx)
		_, err := r.call(ctx, "merge", "--ff", "--no-edit", remote)
		if err == nil || !ahead {
			return err
		}
		_, abortErr := r.call(ctx, "merge", "--abort")
		return errors.Join(fmt.Errorf("the unpublished commits here do not fit with the remote, merge them in the knowledge checkout by hand: %w", err), abortErr)
	})
}

// push publishes the checkout. The remote refuses it when it has moved on since the refresh.
func (w *writer) push(ctx context.Context) error {
	if w.Mode == "local" {
		return nil
	}
	_, err := w.call(ctx, "push", "--no-follow-tags", "--recurse-submodules=no", "--", w.Remote, "HEAD:refs/heads/"+w.Branch)
	if err == nil {
		_ = os.Remove(w.due())
	}
	return err
}

func (e *Engine) Sync(ctx context.Context, publish bool) error {
	return e.write(ctx, e.open, func(ctx context.Context, w *writer) error {
		if _, err := w.refresh(ctx, false); err != nil || !publish {
			return err
		}
		return w.push(ctx)
	})
}

func atomicFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".knowledge-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

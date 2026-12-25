package knowledge

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
)

type TransactionOptions struct {
	source    string
	owner     bool // the owner's word: may change a rule
	Message   string
	NoPublish bool
	DryRun    bool
}

type planner func(context.Context, repo, *os.Root, *ChangeResult) (map[string]update, error)

// transact runs one write. Fetching and pushing, planning and verification happen outside the
// write lock; under it the plan is checked against the checkout again, applied, committed and
// indexed.
func (e *Engine) transact(ctx context.Context, opts TransactionOptions, plan planner) (ChangeResult, error) {
	result := ChangeResult{Status: "ok", Paths: []string{}, Recall: []RecallResult{}}
	if !validMessage(opts.Message) || opts.source != "" && (!validMessage(opts.source) || len(opts.source) > 128) {
		return result, errors.New("a descriptive knowledge commit message is required")
	}
	err := e.write(ctx, e.open, func(ctx context.Context, w *writer) error {
		if err := w.settled(ctx); err != nil {
			return err
		}
		if redact(opts.Message, w.Path) != opts.Message || redact(opts.source, w.Path) != opts.source {
			return errors.New("commit message contains sensitive data")
		}
		root, err := os.OpenRoot(w.Path)
		if err != nil {
			return errors.New("could not open knowledge checkout")
		}
		defer root.Close()
		publish := !opts.NoPublish && w.Mode == "remote"
		if publish {
			mode, err := profilePublishMode(root)
			if err != nil {
				return err
			}
			publish = mode == "push"
		}
		remote := ""
		if !opts.DryRun {
			if remote, err = w.refresh(ctx, publish); err != nil {
				return err
			}
		}
		base, _ := w.call(ctx, "rev-parse", "--verify", "HEAD")
		changes, err := plan(ctx, w.repo, root, &result)
		if err != nil {
			return err
		}
		if !opts.owner && rulesTouched(changes) {
			return ErrOwnerOnly
		}
		result.Paths = sortedKeys(changes)
		if opts.DryRun {
			result.Status = "dry_run"
			return nil
		}
		if len(changes) == 0 {
			return nil
		}
		for _, change := range changes {
			if slices.Equal(change.before, change.after) {
				return errors.New("knowledge transaction contains an unchanged file")
			}
		}
		message := cmp.Or(result.message, opts.Message)
		if opts.source != "" {
			message += "\n\nKnowledge-Source: " + opts.source
		}
		if err := w.exclusive(ctx, func(ctx context.Context, r repo) error {
			if err := r.unchanged(ctx, root, base, changes); err != nil {
				return err
			}
			result.Commit, err = r.commit(ctx, root, changes, message)
			return err
		}); err != nil {
			result.Ref = ""
			return err
		}
		if opts.source != "" {
			result.Status = "committed"
		}
		if !publish {
			_ = os.Remove(w.due()) // from here on, only a person publishes what is here
			return nil
		}
		// The commit is made, and nobody has to do anything about a push that fails.
		_ = atomicFile(w.due(), []byte(remote))
		if err := w.push(ctx); err != nil {
			result.PublishError = err.Error() + "; the next write sends the commit along"
			return nil
		}
		result.Published = true
		if opts.source != "" {
			result.Status = "published"
		}
		return nil
	})
	if err != nil && result.Commit == "" {
		result.Status = "rejected"
	}
	return result, err
}

// unchanged reports ErrRevision when the checkout moved from what a write was planned against.
func (r repo) unchanged(ctx context.Context, root *os.Root, base string, changes map[string]update) error {
	head, _ := r.call(ctx, "rev-parse", "--verify", "HEAD")
	if err := ctx.Err(); err != nil {
		return err
	}
	if head != base {
		return ErrRevision
	}
	for _, name := range sortedKeys(changes) {
		data, err := root.ReadFile(name)
		if before := changes[name].before; before == nil {
			if !errors.Is(err, fs.ErrNotExist) {
				return ErrRevision
			}
		} else if err != nil || !bytes.Equal(data, before) {
			return ErrRevision
		}
	}
	return nil
}

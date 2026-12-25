package instructionfiles

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
)

// Stage and journal the operation before publishing. Exchanging existing files
// retains the actual displaced inode, even when an editor replaced it after the
// preflight read. Creating a missing file uses a no-overwrite hard link.
func replace(root *os.Root, path string, state *baseline, name, before, text string, next snapshot) (*Prepared, error) {
	if before == next.SHA256 {
		if state.Files[name] == next {
			return nil, nil
		}
		state.Files[name] = next
		return nil, save(path, state)
	}
	tmp, err := stageFile(root, text)
	if err != nil {
		return nil, err
	}
	p := &replacement{Name: name, Stage: tmp, Before: before, Next: next}
	state.Pending = p
	if err := save(path, state); err != nil {
		root.Remove(tmp)
		return nil, err
	}
	if before == "" {
		err = root.Link(p.Stage, name)
	} else {
		err = exchange(root, p.Stage, name)
	}
	if errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrNotExist) {
		return recoverReplacement(root, path, state)
	}
	if err != nil {
		return nil, err
	}
	return recoverReplacement(root, path, state)
}

func stageFile(root *os.Root, text string) (string, error) {
	tmp := ".persona-instructions-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, writeErr := io.WriteString(f, text)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		root.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

func recoverReplacement(root *os.Root, path string, state *baseline) (*Prepared, error) {
	p := state.Pending
	current, err := read(root, p.Name)
	if errors.Is(err, errFileShape) {
		return conflict(p.Name, "file_type_or_size", p.Before, "", p.Next.SHA256), nil
	}
	if err != nil {
		return nil, err
	}
	displaced, err := read(root, p.Stage)
	if err != nil && !errors.Is(err, errFileShape) {
		return nil, err
	}
	switch {
	case current.hash == p.Next.SHA256 && (displaced.hash == p.Before && err == nil || p.Before == "" && displaced.hash == p.Next.SHA256):
		state.Files[p.Name] = p.Next
	case current.hash == p.Before && displaced.hash == p.Next.SHA256:
		// The journal was durable, but the replacement did not happen.
	case current.hash != p.Next.SHA256 && displaced.hash == p.Next.SHA256:
		// The target changed before publication, or a prior run already put
		// the displaced local edit back and exited before clearing the intent.
		if err := clear(root, path, state); err != nil {
			return nil, err
		}
		return conflict(p.Name, "changed_during_prepare", p.Before, current.hash, p.Next.SHA256), nil
	case current.hash == p.Next.SHA256 && (displaced.hash != "" || errors.Is(err, errFileShape)):
		// A different inode won the race before the exchange. Put it back
		// and report the conflict. Both versions survive until this completes.
		if err := exchange(root, p.Stage, p.Name); err != nil {
			return nil, err
		}
		if displacedAgain, err := read(root, p.Stage); err != nil || displacedAgain.hash != p.Next.SHA256 {
			return recoveryConflict(p, displaced.hash), nil
		}
		if err := clear(root, path, state); err != nil {
			return nil, err
		}
		return conflict(p.Name, "changed_during_prepare", p.Before, displaced.hash, p.Next.SHA256), nil
	default:
		// On ambiguous recovery the stage may hold a local edit. Keep it.
		return recoveryConflict(p, current.hash), nil
	}
	return nil, clear(root, path, state)
}

func recoveryConflict(p *replacement, local string) *Prepared {
	out := conflict(p.Name, "changed_during_prepare", p.Before, local, p.Next.SHA256)
	out.Conflict.RecoveryFile = p.Stage
	return out
}

func clear(root *os.Root, path string, state *baseline) error {
	name := state.Pending.Stage
	state.Pending = nil
	if err := save(path, state); err != nil {
		return err
	}
	if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

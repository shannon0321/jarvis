package machine

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// logRotation pins the exact file observed during the bounded inventory.
type logRotation struct {
	root, path string
	info       fs.FileInfo
}

func (r logRotation) Remove(active map[string]bool) error {
	if active[r.path] {
		return fs.ErrPermission
	}
	rel, err := filepath.Rel(r.root, r.path)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Lstat(rel)
	if err != nil {
		return err
	}
	if !os.SameFile(r.info, current) || current.Size() != r.info.Size() || !current.ModTime().Equal(r.info.ModTime()) {
		return fs.ErrPermission
	}
	return root.Remove(rel)
}

// Recognize numbered and timestamped log rotations only. A generic
// archive, recovery backup or a live *.log is never a rotation.
func rotated(name string) (string, bool) {
	if strings.HasPrefix(name, ".") {
		return "", false
	}
	base, suffix, ok := strings.Cut(strings.ToLower(name), ".log")
	if !ok || base == "" || len(suffix) < 2 || suffix[0] != '.' && suffix[0] != '-' {
		return "", false
	}
	for _, ext := range []string{".gz", ".xz", ".zst", ".bz2", ".zip"} {
		if strings.HasSuffix(suffix, ext) {
			suffix = strings.TrimSuffix(suffix, ext)
			if suffix == "" {
				return base, true
			}
			break
		}
	}
	digits := false
	for _, c := range suffix[1:] {
		if c >= '0' && c <= '9' {
			digits = true
			continue
		}
		if !strings.ContainsRune(".-_tz", c) {
			return "", false
		}
	}
	return base, digits
}

// scanLogRotations walks realDir (never following symlinks) and partitions files into
// reclaimable rotated/closed logs vs protected active/current or open log files.
func scanLogRotations(ctx context.Context, realDir string, maxDepth int, budget *int, activePaths map[string]bool) (totalBytes, reclaimableBytes int64, totalCount int, cleanable []logRotation, protectedCount int, complete bool) {
	info, err := os.Lstat(realDir)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return 0, 0, 0, nil, 0, true
	}
	type frame struct {
		path  string
		depth int
	}
	// Keep the latest three closed rotations per log in the current
	// layout. The legacy directory still implements explicit archive cleanup.
	retain := filepath.Base(realDir) == "log"
	groups := map[string][]logRotation{}
	stack := []frame{{path: realDir, depth: 0}}
	complete = true
	for len(stack) > 0 {
		if ctx.Err() != nil {
			return totalBytes, reclaimableBytes, totalCount, cleanable, protectedCount, false
		}
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		dirEntries, err := os.ReadDir(cur.path)
		if err != nil {
			complete = false
			continue
		}
		for _, e := range dirEntries {
			if ctx.Err() != nil {
				return totalBytes, reclaimableBytes, totalCount, cleanable, protectedCount, false
			}
			if *budget <= 0 {
				return totalBytes, reclaimableBytes, totalCount, cleanable, protectedCount, false
			}
			*budget--
			if e.Type()&fs.ModeSymlink != 0 {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				complete = false
				continue
			}
			child := filepath.Join(cur.path, e.Name())
			totalCount++
			if fi.IsDir() {
				if cur.depth < maxDepth {
					stack = append(stack, frame{path: child, depth: cur.depth + 1})
				} else {
					complete = false
				}
				continue
			}
			totalBytes += fi.Size()
			base, ok := rotated(e.Name())
			if !fi.Mode().IsRegular() || activePaths[child] || !ok {
				protectedCount++
				continue
			}
			if retain {
				key := filepath.Join(cur.path, base)
				groups[key] = append(groups[key], logRotation{realDir, child, fi})
				continue
			}
			reclaimableBytes += fi.Size()
			cleanable = append(cleanable, logRotation{realDir, child, fi})
		}
	}
	if complete {
		for _, files := range groups {
			slices.SortFunc(files, func(a, b logRotation) int {
				if byTime := b.info.ModTime().Compare(a.info.ModTime()); byTime != 0 {
					return byTime
				}
				return strings.Compare(a.path, b.path)
			})
			for i, f := range files {
				if i < 3 {
					protectedCount++
					continue
				}
				reclaimableBytes += f.info.Size()
				cleanable = append(cleanable, f)
			}
		}
	}
	return totalBytes, reclaimableBytes, totalCount, cleanable, protectedCount, complete
}

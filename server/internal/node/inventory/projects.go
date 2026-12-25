package inventory

import (
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// Projects returns what filepath.Glob returns for root/*/*.jsonl (mains), root/*/*/subagents/*.jsonl (subs) and
// root/*/*/subagents/workflows/*/agent-*.jsonl (flows: a workflow run's agents), root holding no glob metacharacters:
// the same names in the same order (sorted per directory, as Glob reads them), any kind of file matching the last
// part. Glob stats each candidate directory; here a directory entry that is a regular file is passed over without one,
// a directory is read at once, and only anything else (a symlink, or a kind the system does not report) is stat'ed
// first, so a link reaches what Glob reaches through it.
func (d *Directories) Projects(root string, now time.Time) (mains, subs, flows []string) {
	projects := d.read(root, fs.ModeDir, now)
	for _, project := range projects {
		dir := filepath.Join(root, project.Name())
		for _, e := range d.read(dir, project.Type(), now) {
			path := filepath.Join(dir, e.Name())
			if strings.HasSuffix(e.Name(), ".jsonl") {
				mains = append(mains, path)
			}
			for _, sub := range d.read(path, e.Type(), now) {
				if sub.Name() != "subagents" {
					continue
				}
				agents := filepath.Join(path, sub.Name())
				for _, a := range d.read(agents, sub.Type(), now) {
					if strings.HasSuffix(a.Name(), ".jsonl") {
						subs = append(subs, filepath.Join(agents, a.Name()))
					}
					if a.Name() != "workflows" {
						continue
					}
					runs := filepath.Join(agents, a.Name())
					for _, run := range d.read(runs, a.Type(), now) {
						dir := filepath.Join(runs, run.Name())
						for _, f := range d.read(dir, run.Type(), now) {
							if strings.HasPrefix(f.Name(), "agent-") && strings.HasSuffix(f.Name(), ".jsonl") {
								flows = append(flows, filepath.Join(dir, f.Name()))
							}
						}
					}
				}
			}
		}
	}
	return mains, subs, flows
}

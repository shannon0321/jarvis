package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

// visualizationMaxBytes is the hard cap for one fragment, mirroring the Codex visualize plugin's own size contract;
// a file this large is not a visualization it would have written.
const visualizationMaxBytes = 1 << 20

// ReadVisualization resolves a native fragment within the owning session's Codex home.
func ReadVisualization(home, path, sessionID string, mainThread func() string) (string, error) {
	// Both sides are symlink-resolved before the prefix check: the home itself may be reached through a link
	// ("/home/me" -> "/srv/home/me"), and the marker records the physical path Codex saw, so comparing it against
	// the unresolved root rejects every fragment on such machines.
	base, err := filepath.EvalSymlinks(filepath.Join(home, "visualizations"))
	if err != nil {
		return "", err
	}
	clean, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, clean)
	if err != nil || rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("visualization path outside %s: %s", base, path)
	}
	// visualizations/<YYYY>/<MM>/<DD>/<codex session id>/<file>
	parts := strings.Split(rel, string(os.PathSeparator))
	if len(parts) != 5 || parts[4] == "" || !nodeclient.ValidSessionID(parts[3]) {
		return "", fmt.Errorf("unexpected visualization layout: %s", rel)
	}
	if parts[3] != sessionID && parts[3] != mainThread() {
		return "", fmt.Errorf("visualization session %s does not own %s", sessionID, parts[3])
	}
	st, err := os.Stat(clean)
	if err != nil {
		return "", err
	}
	if st.IsDir() || st.Size() > visualizationMaxBytes {
		return "", fmt.Errorf("visualization %s is not a readable fragment under %d bytes", clean, visualizationMaxBytes)
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

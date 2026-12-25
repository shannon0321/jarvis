package node

import (
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
)

// assistantProfileWrite is the seed's atomic write, replaced by the retry test.
var assistantProfileWrite = writeFileAtomic

func (n *Node) prepareAssistantProfile(configPath string) error {
	return n.profileSeeder.Prepare(configPath, assistantProfileSettings{n: n})
}

type assistantProfileSettings struct{ n *Node }

func (s assistantProfileSettings) ProfileSources() []assistantrt.ProfileSource {
	defaultDir := s.n.defaultClaudeDir()
	legacyDir := filepath.Join(s.n.home, ".claude")
	dirs := s.n.claudeConfigDirs()
	sources := make([]assistantrt.ProfileSource, 0, len(dirs))
	for _, dir := range dirs {
		sources = append(sources, assistantrt.ProfileSource{SettingsPath: settingsFile(dir), Authoritative: dir == defaultDir || dir == legacyDir})
	}
	return sources
}

func (assistantProfileSettings) ReadProfileSettings(path string) (map[string]any, error) {
	return harness.ReadSettings(path)
}

func (assistantProfileSettings) WriteProfileSettings(path string, body []byte) error {
	return assistantProfileWrite(path, body)
}

func (s assistantProfileSettings) IgnoredProfileSource(path string, err error) {
	s.n.logger.Printf("assistant profile seed: ignoring unrelated source %s: %v", path, err)
}

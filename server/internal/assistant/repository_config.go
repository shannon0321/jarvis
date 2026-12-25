package assistant

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// repositoryManagerConfig is what manager.json says about repositories.
type repositoryManagerConfig struct {
	Targets []repository.TrustedTarget `json:"repository_trusted_targets"`
	GitHub  struct {
		Proxy string `json:"proxy"`
	} `json:"github"`
}

var errRepositoryConfig = errors.New("manager.json cannot be read")

// readRepositoryConfig reads manager.json's repository sections; none without a manager.json.
func (s *Service) readRepositoryConfig() (repositoryManagerConfig, error) {
	var cfg repositoryManagerConfig
	if s.repositoryConfig == "" {
		return cfg, nil
	}
	raw, err := managerconf.ReadFile(s.repositoryConfig)
	if err != nil || raw != nil && (len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(raw, &cfg) != nil) {
		return cfg, errRepositoryConfig
	}
	return cfg, nil
}

func (c repositoryManagerConfig) checker() repository.Checker {
	return repository.Checker{TrustedTargets: c.Targets, GitHubProxy: c.GitHub.Proxy}
}

package assistantskills

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/identity"
)

const (
	legacyKnowledgeSkill = "knowledge"
	knowledgeDigestFile  = ".persona-knowledge-digest"
)

// legacyKnowledgeLink identifies the link written by the former installation command.
func legacyKnowledgeLink(path string) bool {
	target, err := os.Readlink(path)
	return err == nil && isLegacyKnowledgeTarget(target)
}

func isLegacyKnowledgeTarget(target string) bool {
	return target == filepath.Join(identity.HomeDir(), "knowledge", "skill")
}

// retireKnowledgeSkill leaves local edits and user skills alone. Only the assistant's
// copies and links are touched; the target of a legacy link may be outside this directory.
func retireKnowledgeSkill(dir, user string) error {
	at := filepath.Join(dir, legacyKnowledgeSkill)
	if ownsKnowledgeSkill(dir) {
		if err := os.RemoveAll(at); err != nil {
			return err
		}
	} else if target, err := os.Readlink(at); err == nil &&
		(isLegacyKnowledgeTarget(target) || target == filepath.Join(user, legacyKnowledgeSkill) && legacyKnowledgeLink(target)) {
		if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(filepath.Join(dir, knowledgeDigestFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func ownsKnowledgeSkill(dir string) bool {
	saved, err := os.ReadFile(filepath.Join(dir, knowledgeDigestFile))
	at := filepath.Join(dir, legacyKnowledgeSkill)
	return err == nil && skillDirectory(at) && matchesSkillDigest(at, saved)
}

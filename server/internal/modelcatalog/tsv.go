package modelcatalog

import (
	"bufio"
	"io"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// TSVModels parses the model and label columns of a tab-separated catalog.
func TSVModels(r io.Reader) ([]proto.AgentModel, error) {
	var models []proto.AgentModel
	seen := map[string]bool{}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		id, rest, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "\t")
		if !ok || id == "" || strings.IndexFunc(id, unicode.IsSpace) >= 0 || seen[id] {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimLeft(rest, "\t"), "\t")
		if name == "" {
			name = id
		}
		seen[id] = true
		models = append(models, proto.AgentModel{ID: id, Name: name})
	}
	return models, scanner.Err()
}

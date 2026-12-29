package slashcommands

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func builtins(lines string) []proto.SlashCommand {
	var rows []proto.SlashCommand
	for line := range strings.SplitSeq(lines, "\n") {
		name, description, ok := strings.Cut(line, " ")
		if ok {
			rows = append(rows, proto.SlashCommand{Name: name, Description: description, Source: proto.SlashBuiltin})
		}
	}
	return rows
}

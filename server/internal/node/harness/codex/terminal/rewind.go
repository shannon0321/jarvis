package terminal

import (
	"context"
	"errors"
	"strings"
)

type RewindTurn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Items  []struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"items"`
}

var ErrRepeatedTurnPage = errors.New("native history repeated its cursor")

// Read oldest first. A target's occurrence and prompts_after count user inputs, while legacy rollback counts turns.
func ReadRewindTurns(ctx context.Context, call func(context.Context, string, any, any) error, id string, methodMissing func(error) bool) ([]RewindTurn, error) {
	var turns []RewindTurn
	cursor := ""
	seen := map[string]bool{}
	for {
		var page struct {
			Data       []RewindTurn `json:"data"`
			NextCursor string       `json:"nextCursor"`
		}
		params := map[string]any{"threadId": id, "sortDirection": "asc", "itemsView": "full", "limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		err := call(ctx, "thread/turns/list", params, &page)
		if methodMissing(err) && cursor == "" {
			var old struct {
				Thread struct {
					Turns []RewindTurn `json:"turns"`
				} `json:"thread"`
			}
			err = call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": true}, &old)
			return old.Thread.Turns, err
		}
		if err != nil {
			return nil, err
		}
		turns = append(turns, page.Data...)
		if page.NextCursor == "" {
			return turns, nil
		}
		if seen[page.NextCursor] {
			return nil, ErrRepeatedTurnPage
		}
		seen[page.NextCursor], cursor = true, page.NextCursor
	}
}

type RewindMatch uint8

const (
	RewindMatched RewindMatch = iota
	RewindInProgress
	RewindLaterInput
	RewindInputMismatch
)

func RewindTarget(turns []RewindTurn, prompt string, matchOccurrence int, promptsAfter *int) (int, string, RewindMatch) {
	type input struct {
		turn, inTurn int
		text         string
	}
	var inputs []input
	for ti, turn := range turns {
		if turn.Status == "inProgress" {
			return 0, "", RewindInProgress
		}
		n := 0
		for _, item := range turn.Items {
			if item.Type != "userMessage" {
				continue
			}
			var parts []string
			for _, part := range item.Content {
				if part.Type == "text" {
					parts = append(parts, part.Text)
				}
			}
			inputs = append(inputs, input{ti, n, strings.Join(parts, "\n")})
			n++
		}
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	occurrence := 0
	for i := len(inputs) - 1; i >= 0; i-- {
		p := inputs[i]
		if squash(p.text) != squash(prompt) {
			continue
		}
		occurrence++
		if occurrence != matchOccurrence {
			continue
		}
		if promptsAfter != nil && len(inputs)-1-i != *promptsAfter {
			break
		}
		if p.inTurn != 0 {
			return 0, "", RewindLaterInput
		}
		return p.turn, p.text, RewindMatched
	}
	return 0, "", RewindInputMismatch
}

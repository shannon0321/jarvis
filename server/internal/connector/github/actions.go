package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The one write GitHub has: a reply in a PR's or issue's thread (ThreadChat.Reply), which the user sends from the
// app. It is not one of the models' tools (Manifest.Unlisted). It goes through the hub's gate when it does not come
// from the user's own device, so Describe writes the card: where, what, who will see it.

const commentAction = "github_comment"

func (c *Connector) Actions() []proto.Tool {
	return []proto.Tool{{Name: commentAction, Description: "Comment on a GitHub pull request or issue as the user.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"repo":{"type":"string"},"number":{"type":"integer"},` +
			`"body":{"type":"string"}},"required":["repo","number","body"],"additionalProperties":false}`)}}
}

type writeArgs struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Body   string `json:"body"`
	// The thread page's reply (POST /api/v1/connectors/github/thread/reply): {chat: "owner/repo#12", text}.
	Chat string `json:"chat"`
	Text string `json:"text"`
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func (a writeArgs) ref() string { return fmt.Sprintf("%s#%d", a.Repo, a.Number) }

func parseWrite(args json.RawMessage) (writeArgs, error) {
	var a writeArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return a, fmt.Errorf("invalid arguments: %v", err)
	}
	if m := threadRef.FindStringSubmatch(a.Chat); m != nil && a.Repo == "" && a.Number == 0 {
		a.Repo, a.Number = m[1], atoi(m[2])
	}
	if a.Body == "" {
		a.Body = a.Text
	}
	a.Body = strings.TrimSpace(a.Body)
	switch {
	case !validRepo(a.Repo) || a.Number <= 0:
		return a, fmt.Errorf("repo must be owner/name and number a PR / issue number")
	case a.Body == "":
		return a, fmt.Errorf("body is required")
	}
	return a, nil
}

// Describe is the phone's card: the action, the PR / issue (with its title when GitHub answers quickly), the full
// text. Arguments it cannot read are listed as they are.
func (c *Connector) Describe(ctx context.Context, name string, args json.RawMessage) (connector.Action, string, error) {
	a, err := parseWrite(args)
	if err != nil {
		return connector.Action{Name: name}, name + " " + string(args), nil
	}
	where := a.ref()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var it struct {
		Title string `json:"title"`
	}
	if _, err := c.Get(ctx, fmt.Sprintf("/repos/%s/issues/%d", a.Repo, a.Number), &it); err == nil && it.Title != "" {
		where += "「" + it.Title + "」"
	}
	act := connector.Action{Name: name, Visible: a.Repo + " 仓库能看到的所有人（公开仓库是所有人）"}
	head := "在 GitHub 上评论 " + where
	if a.Body == "" {
		return act, head, nil
	}
	return act, head + "：\n\n" + a.Body, nil
}

// Do posts it (only once the gate let it through).
func (c *Connector) Do(ctx context.Context, name string, args json.RawMessage) (string, error) {
	done, err := c.DoRef(ctx, name, args)
	return done.Text, err
}

var _ connector.RefActions = (*Connector)(nil)

// DoRef is Do with the id GitHub gave the comment (connector.RefActions), as GitHub's answer has it, in decimal.
func (c *Connector) DoRef(ctx context.Context, name string, args json.RawMessage) (connector.DoResult, error) {
	a, err := parseWrite(args)
	if err != nil {
		return connector.DoResult{}, err
	}
	// The id is read after the post went out and must never turn it into a failure (the model would post it again), so
	// it is taken as it comes and read below, whatever it is.
	var out struct {
		ID      json.RawMessage `json:"id"`
		HTMLURL string          `json:"html_url"`
	}
	if name != commentAction {
		return connector.DoResult{}, fmt.Errorf("unknown tool %s", name)
	}
	body, _ := json.Marshal(map[string]string{"body": a.Body})
	if _, _, err := c.request(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", a.Repo, a.Number), nil, body, &out); err != nil {
		return connector.DoResult{}, err
	}
	c.forget(a.Repo, a.Number)
	text := "Commented on " + a.ref() + ": " + out.HTMLURL
	return connector.DoResult{Text: text, MessageRef: wholeID(out.ID)}, nil
}

// wholeID is an id GitHub answered as a positive whole number, in decimal; "" for anything else (none, a string, a
// fraction, an object, one past int64): no message ref, not an error.
func wholeID(raw json.RawMessage) string {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n <= 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

package external

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

// StartDesktopThread creates a thread and names it using the metadata client.
// It returns the native ID even if naming fails after creation.
func StartDesktopThread(call func(string, any, any) error, dir, title, projectID string, delivery DeliveryErrors) (string, error) {
	params := map[string]any{"cwd": dir}
	projects, err := codex.ListDesktopProjects(call)
	if err != nil {
		var rpcErr *appserver.StdioError
		if projectID != "" || !errors.As(err, &rpcErr) || rpcErr.Code != -32601 {
			return "", err
		}
	} else {
		project, err := codex.SelectDesktopProject(projects, dir, projectID)
		if err != nil {
			return "", err
		}
		if project != "" {
			params["projectId"] = project
		}
	}
	var started struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := call("thread/start", params, &started); err != nil {
		var rejected *appserver.StdioError
		if !errors.As(err, &rejected) {
			return "", delivery.Uncertain(fmt.Errorf("the desktop may have created the chat before its response was lost: %w", err))
		}
		return "", err
	}
	if !nodeclient.ValidSessionID(started.Thread.ID) {
		return "", errors.New("thread/start: no valid thread")
	}
	thread := started.Thread.ID
	return thread, call("thread/name/set", map[string]any{"threadId": thread, "name": title}, nil)
}

type DesktopWindow interface {
	Request(method string, params any, target string) (appserver.DesktopFrame, error)
}

type DesktopOwner interface {
	DesktopWindow
	Owner(string) (appserver.DesktopFrame, error)
}

func SendDesktop(window DesktopWindow, thread, owner, messageID string, input []map[string]any, delivery DeliveryErrors) error {
	turn := map[string]any{
		"conversationId": thread,
		"turnStart": map[string]any{
			"request": map[string]any{"threadId": thread, "clientUserMessageId": messageID, "input": input},
			"context": map[string]any{},
		},
	}
	if _, err := window.Request("thread-follower-start-turn", turn, owner); err != nil {
		// The owner took the request: whether the turn started is not known.
		return delivery.Uncertain(err)
	}
	return nil
}

func StopDesktop(window DesktopOwner, thread string, delivery DeliveryErrors) error {
	owner, err := window.Owner(thread)
	if err != nil {
		return delivery.Refuse("codex_read_only", "没有可停止的已观察轮次", nil)
	}
	stop := map[string]any{"conversationId": thread, "mode": "user-stop"}
	if _, err := window.Request("thread-follower-interrupt-turn", stop, owner.HandledByClient); err != nil {
		return err
	}
	return nil
}

// UpdateDesktopSettings requires a native readback from the same window
// before the caller projects any setting as applied.
func UpdateDesktopSettings(window DesktopWindow, thread, owner, model, effort string, delivery DeliveryErrors) error {
	ts := map[string]any{}
	if model != "" {
		ts["model"] = model
	}
	if effort != "" {
		ts["effort"] = effort
	}

	what := "思考强度"
	if model != "" {
		what = "模型"
	}
	f, err := window.Request("thread-follower-update-thread-settings", map[string]any{"conversationId": thread, "threadSettings": ts}, owner)
	if err != nil {
		if f.Type == "response" { // the window answered: it did not take it
			return delivery.Refuse("codex_refused", what+"没有改成：Codex App 回复「"+f.Error+"」", nil)
		}
		return fmt.Errorf("%s可能没有改成：和电脑上的 Codex App 断开了（%v），会话里显示的是它现在的设置", what, err)
	}
	var updated struct {
		Applied bool `json:"applied"`
	}
	if json.Unmarshal(f.Result, &updated) != nil || !updated.Applied {
		return delivery.Refuse("codex_refused", "Codex App 没有接受这个"+what, nil)
	}
	f, err = window.Request("thread-follower-read-model-settings", map[string]any{"conversationId": thread}, owner)
	var read struct {
		Settings *struct {
			Model           *string `json:"model"`
			ReasoningEffort *string `json:"reasoningEffort"`
		} `json:"settings"`
	}
	if err != nil || json.Unmarshal(f.Result, &read) != nil || read.Settings == nil {
		return fmt.Errorf("%s可能没有改成：Codex App 没有读回设置", what)
	}
	if model != "" && (read.Settings.Model == nil || *read.Settings.Model != model) {
		return fmt.Errorf("模型可能没有改成：Codex App 读回的模型不是 %s", model)
	}
	if effort != "" && (read.Settings.ReasoningEffort == nil || *read.Settings.ReasoningEffort != effort) {
		return fmt.Errorf("思考强度可能没有改成：Codex App 读回的设置不是 %s", effort)
	}
	return nil
}

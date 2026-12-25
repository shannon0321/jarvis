package a2aclient

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

func userText(s string) a2awire.SendMessageRequest {
	return a2awire.SendMessageRequest{Message: a2awire.Message{Parts: []a2awire.Part{a2awire.TextPart(s)}}}
}

func TestSendMessageStartsAWorkingTask(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "")
		c.NewID = func() string { return "id-1" }
		resp, err := c.SendMessage(context.Background(), userText("hello"))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Task == nil || resp.Task.ID != "task:1" || resp.Task.Status.State != a2awire.TaskStateWorking {
			t.Fatalf("response = %+v, want task:1 working", resp)
		}
		sends := m.seenSends()
		if len(sends) != 1 || sends[0].Message.MessageID != "id-1" || sends[0].Message.Role != a2awire.RoleUser {
			t.Fatalf("agent saw %+v, want messageId id-1 and ROLE_USER filled in", sends)
		}
	})
}

func TestStreamDeliversEveryEventInOrderAndStopsAtCompleted(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		var got []string
		err := m.client(binding, "").SendStreamingMessage(context.Background(), userText("stream please"),
			func(ev a2awire.StreamResponse) bool {
				got = append(got, describeEvent(ev))
				return true
			})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"task task:1 TASK_STATE_SUBMITTED",
			"status TASK_STATE_WORKING",
			"artifact report chunk 1 append=false last=false",
			"artifact report chunk 2 append=true last=true",
			"status TASK_STATE_COMPLETED",
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
}

func TestStreamStopsWhenTheCallerDoes(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		n := 0
		err := m.client(binding, "").SendStreamingMessage(context.Background(), userText("stream please"),
			func(a2awire.StreamResponse) bool { n++; return false })
		if err != nil || n != 1 {
			t.Fatalf("err = %v after %d events, want nil after 1", err, n)
		}
	})
}

func TestStreamReturnsTheErrorTheAgentStreams(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		n := 0
		err := m.client(binding, "").SendStreamingMessage(context.Background(), userText("fail stream"),
			func(a2awire.StreamResponse) bool { n++; return true })
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != a2awire.CodeUnsupportedOperation || n != 0 {
			t.Fatalf("err = %v after %d events, want an UnsupportedOperation RPCError", err, n)
		}
	})
}

func TestGetTaskAndCancelTask(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "")
		ctx := context.Background()
		resp, err := c.SendMessage(ctx, userText("work"))
		if err != nil {
			t.Fatal(err)
		}
		id := resp.Task.ID
		one := int32(1)
		task, err := c.GetTask(ctx, id, &one)
		if err != nil || task.ID != id || task.Status.State != a2awire.TaskStateWorking || len(task.History) != 1 {
			t.Fatalf("GetTask = %+v, %v", task, err)
		}
		if _, err := c.GetTask(ctx, id, nil); err != nil {
			t.Fatal(err)
		}
		if got := m.seenHistoryLengths(); strings.Join(got, ",") != "1," {
			t.Fatalf("agent saw historyLength %q, want 1 then none", got)
		}
		task, err = c.CancelTask(ctx, id)
		if err != nil || task.Status.State != a2awire.TaskStateCanceled {
			t.Fatalf("CancelTask = %+v, %v", task, err)
		}
		_, err = c.CancelTask(ctx, id)
		if !IsNotCancelable(err) || IsTaskNotFound(err) || Retryable(err) {
			t.Fatalf("second CancelTask err = %v, want TaskNotCancelable, not retryable", err)
		}
		for name, call := range map[string]func() error{
			"GetTask":    func() error { _, err := c.GetTask(ctx, "missing:1", nil); return err },
			"CancelTask": func() error { _, err := c.CancelTask(ctx, "missing:1"); return err },
			"SendMessage continuation": func() error {
				req := userText("more")
				req.Message.TaskID, req.Message.ContextID = "missing:1", "ctx-x"
				_, err := c.SendMessage(ctx, req)
				return err
			},
		} {
			if err := call(); !IsTaskNotFound(err) || Retryable(err) {
				t.Errorf("%s of a missing task: err = %v, want TaskNotFound", name, err)
			}
		}
	})
}

func TestInputRequiredIsContinuedOnTheSameTask(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "")
		ctx := context.Background()
		first, err := c.SendMessage(ctx, userText("need input"))
		if err != nil {
			t.Fatal(err)
		}
		task := first.Task
		if task.Status.State != a2awire.TaskStateInputRequired || task.Status.Message == nil {
			t.Fatalf("first send = %+v, want input required with the agent's question", task)
		}
		next := userText("the blue one")
		next.Message.TaskID, next.Message.ContextID = task.ID, task.ContextID
		second, err := c.SendMessage(ctx, next)
		if err != nil {
			t.Fatal(err)
		}
		if second.Task.ID != task.ID || second.Task.Status.State != a2awire.TaskStateCompleted {
			t.Fatalf("continuation = %+v, want %s completed", second.Task, task.ID)
		}
		sends := m.seenSends()
		if len(sends) != 2 || sends[1].Message.TaskID != task.ID || sends[1].Message.ContextID != task.ContextID {
			t.Fatalf("agent saw %+v, want the continuation to carry taskId %s and contextId %s", sends,
				task.ID, task.ContextID)
		}
	})
}

func TestTenantTravelsInParamsOrPath(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "")
		c.Interface.Tenant = "acme"
		ctx := context.Background()
		resp, err := c.SendMessage(ctx, userText("hello"))
		if err != nil {
			t.Fatal(err)
		}
		if m.seen().tenant != "acme" {
			t.Fatalf("SendMessage reached tenant %q", m.seen().tenant)
		}
		if _, err := c.GetTask(ctx, resp.Task.ID, nil); err != nil || m.seen().tenant != "acme" {
			t.Fatalf("GetTask: %v, tenant %q", err, m.seen().tenant)
		}
		if _, err := c.CancelTask(ctx, resp.Task.ID); err != nil || m.seen().tenant != "acme" {
			t.Fatalf("CancelTask: %v, tenant %q", err, m.seen().tenant)
		}
	})
}

func TestExtendedAgentCardIsReadWithTheCredential(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "")
		ctx := context.Background()
		_, err := c.GetExtendedAgentCard(ctx)
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) || rpcErr.HTTPStatus != 401 || Retryable(err) {
			t.Fatalf("without credential: err = %v, want HTTP 401, not retryable", err)
		}
		c.Credential = &Credential{PeerID: "p", SchemeID: "bearer", Origin: m.srv.URL, Kind: KindBearer,
			Secret: "card-token"}
		raw, err := c.GetExtendedAgentCard(ctx)
		if err != nil || string(raw) != mockCard {
			t.Fatalf("card = %s, %v", raw, err)
		}
	})
}

func TestRPCsNeverFollowARedirect(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "/redirect") // m.srv.Client() would follow a redirect by itself
		ctx := context.Background()
		calls := map[string]func() error{
			"SendMessage": func() error { _, err := c.SendMessage(ctx, userText("hi")); return err },
			"SendStreamingMessage": func() error {
				return c.SendStreamingMessage(ctx, userText("hi"), func(a2awire.StreamResponse) bool { return true })
			},
			"GetTask":              func() error { _, err := c.GetTask(ctx, "task:1", nil); return err },
			"CancelTask":           func() error { _, err := c.CancelTask(ctx, "task:1"); return err },
			"GetExtendedAgentCard": func() error { _, err := c.GetExtendedAgentCard(ctx); return err },
		}
		for name, call := range calls {
			if err := call(); !errors.Is(err, ErrRedirect) || Retryable(err) {
				t.Errorf("%s: err = %v, want ErrRedirect", name, err)
			}
		}
		if hits, target := m.counts(); hits != len(calls) || target != 0 {
			t.Fatalf("agent hits %d, redirect target hits %d; want %d and 0", hits, target, len(calls))
		}
	})
}

func TestOversizeResponsesAreRefused(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "/big")
		ctx := context.Background()
		if _, err := c.SendMessage(ctx, userText("hi")); !errors.Is(err, ErrResponseTooLarge) {
			t.Errorf("SendMessage: err = %v, want ErrResponseTooLarge", err)
		}
		n := 0
		err := c.SendStreamingMessage(ctx, userText("hi"), func(a2awire.StreamResponse) bool { n++; return true })
		if !errors.Is(err, ErrResponseTooLarge) || n != 0 {
			t.Errorf("stream: err = %v after %d events, want ErrResponseTooLarge", err, n)
		}
	})
}

func TestUnsupportedBindingSendsNothing(t *testing.T) {
	t.Parallel()
	m := newMockAgent(t)
	c := m.client(a2awire.ProtocolGRPC, "")
	if _, err := c.SendMessage(context.Background(), userText("hi")); !errors.Is(err, ErrUnsupportedBinding) {
		t.Fatalf("err = %v, want ErrUnsupportedBinding", err)
	}
	if hits, _ := m.counts(); hits != 0 {
		t.Fatalf("agent hit %d times", hits)
	}
}

func TestStreamEndsWithItsContext(t *testing.T) {
	t.Parallel()
	m := newMockAgent(t)
	ctx, cancel := context.WithCancel(context.Background())
	err := m.client(a2awire.ProtocolJSONRPC, "").SendStreamingMessage(ctx, userText("stream please"),
		func(a2awire.StreamResponse) bool { cancel(); return true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func describeEvent(ev a2awire.StreamResponse) string {
	switch {
	case ev.Task != nil:
		return "task " + ev.Task.ID + " " + string(ev.Task.Status.State)
	case ev.StatusUpdate != nil:
		return "status " + string(ev.StatusUpdate.Status.State)
	case ev.ArtifactUpdate != nil:
		a := ev.ArtifactUpdate
		text := ""
		if len(a.Artifact.Parts) > 0 && a.Artifact.Parts[0].Text != nil {
			text = *a.Artifact.Parts[0].Text
		}
		return "artifact " + a.Artifact.ArtifactID + " " + text + " append=" + boolString(a.Append) + " last=" +
			boolString(a.LastChunk)
	case ev.Message != nil:
		return "message " + ev.Message.MessageID
	}
	return "empty"
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

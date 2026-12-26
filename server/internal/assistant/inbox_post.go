package assistant

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// inboxPostOn: the assistant may put rows into the Inbox (the Inbox Sources page's switch; on unless turned off).
func (s *Service) inboxPostOn(ctx context.Context) bool {
	v := s.settings(ctx).InboxPost
	return v == nil || *v
}

// inboxPostRun ends run of task, one set to "every", with a row that says what it answered: its whole last reply, read
// from the conversation, as written (the session list's last_text is a line cut at 200 characters, kept only when the
// reply cannot be read). A run that failed or answered nothing puts nothing there (the failure is told as ever), nor
// does any other turn of the conversation it ran in.
func (s *Service) inboxPostRun(ctx context.Context, task schedule.Task, run schedule.ScheduleRun) {
	if !s.inboxPostOn(ctx) {
		return
	}
	machine, session := run.MachineID, run.SessionID
	sess, ok := s.session(ctx, machine, session)
	if !ok || sess.Status == proto.StatusWorking || strings.TrimSpace(sess.TurnError) != "" || strings.TrimSpace(sess.LastText) == "" {
		return
	}
	text := sess.LastText
	if _, answer := s.lastTurn(ctx, machine, session); answer != "" {
		text = wire.AssistantCardText(answer) // a view block as the words it falls back to, as last_text has it
	}
	reason := i18n.T(s.lang(context.Background()), "assistant-inbox_post.every_reason")
	if _, err := s.postToInbox(ctx, machine, session, inbox.PostArgs{Title: task.LabelIn(s.lang(context.Background())),
		Summary: text, Tier: inbox.TierFYI, Reason: reason}, time.Now()); err != nil {
		s.logf("task %s: Inbox row: %v", task.ID, err)
	}
}

// nodeUpdatesStopped is the Inbox's row that the automatic update of the computers stopped at machine (devices'
// rollout). The owner has to act on it, so it is there whatever the Inbox Sources page says of the assistant's posts.
func (s *Service) NodeUpdatesStopped(ctx context.Context, machine, name, why string) error {
	if err := s.inbox.Ready(ctx); err != nil {
		return err
	}
	l := s.lang(ctx)
	_, err := s.inbox.Post(ctx, machine, "node-update", inbox.PostArgs{
		Title:   i18n.T(l, "assistant-inbox_post.node_update_title", i18n.Args{"name": name}),
		Summary: i18n.T(l, "assistant-inbox_post.node_update_body", i18n.Args{"name": name, "why": i18n.DeploymentText(l, why)}),
		Tier:    inbox.TierAction,
		Reason:  i18n.T(l, "assistant-inbox_post.node_update_reason"),
	}, deeplink.Web(s.webBase(ctx), "/machines/"+url.PathEscape(machine)), time.Now())
	return err
}

// postToInbox fences the Inbox write against deletion of the source conversation.
func (s *Service) postToInbox(ctx context.Context, machine, session string, a inbox.PostArgs, now time.Time) (inbox.Posted, error) {
	s.conversationWrites.RLock()
	defer s.conversationWrites.RUnlock()
	if err := s.conversationAvailable(ctx, machine, session); err != nil {
		return inbox.Posted{}, err
	}
	if err := s.inbox.Ready(ctx); err != nil {
		return inbox.Posted{}, err
	}
	link := ""
	if web := s.webBase(ctx); web != "" {
		link = sessionLink(web, machine, session, true)
	}
	return s.inbox.Post(ctx, machine, session, a, link, now)
}

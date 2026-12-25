package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type taskFile = tasks.File

func taskFilePrompts(files []taskFile) []prompts.TaskFile { return tasks.FilePrompts(files) }

type taskDelivery struct{ s *Service }

func (d taskDelivery) SameMachine(a, b string) bool { return d.s.sameMachine(a, b) }
func (d taskDelivery) Home(machine string) string {
	m, _ := d.s.fleetMachine(machine)
	return m.Home
}
func (d taskDelivery) ReadFile(ctx context.Context, machine, path string) (string, []byte, error) {
	name, _, data, err := d.s.readAttachment(ctx, machine, path)
	return name, data, err
}
func (d taskDelivery) UploadFile(ctx context.Context, machine, name string, data []byte, destination string) (string, error) {
	return d.s.uploadBytesInto(ctx, machine, name, data, destination)
}
func (d taskDelivery) ReadItem(ctx context.Context, machine, session, item string) (proto.Item, error) {
	var result proto.Item
	err := d.s.call(ctx, machine, "session.item", map[string]any{"session_id": session, "item_id": item}, &result)
	return result, err
}

// deliverTaskFiles copies the files a report of task t hands over (reported: their paths) and answers all it handed over.
func (s *Service) deliverTaskFiles(ctx context.Context, t Todo, from, to string, reported []string) []taskFile {
	return s.taskWorkflow.DeliverFiles(ctx, t.ID, from, to, reported)
}

// taskFiles are the files task id handed over so far.
func (s *Service) taskFiles(id string) []taskFile { return s.taskWorkflow.TaskFiles(id) }

func (s *Service) taskAnswer(ctx context.Context, machine, session string, items []proto.Item, text string) string {
	return s.taskWorkflow.Answer(ctx, machine, session, items, text)
}

// taskReceiver is the conversation told of task t's result: its supervisor's, the reporting conversation that opened
// it, the main conversation for a quiet one, else the one that opened it. It is the one whose computer the files are
// copied to.
func (s *Service) taskReceiver(ctx context.Context, t Todo) string {
	if t.Supervision != nil && t.Supervision.Supervisor != "" {
		return t.Supervision.Supervisor
	}
	if _, ok := s.reporterOf(ctx, t.Origin); ok {
		return t.Origin
	}
	if t.Quiet {
		if here := s.settings(ctx); here.Main != "" {
			return here.Main
		}
	}
	return t.Origin
}

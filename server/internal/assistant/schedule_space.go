package assistant

import (
	"context"
)

// A scheduled task's track (#13501). A task set up from a conversation
// takes that conversation's track (selfSpace); the owner may also put a task into a track from the apps' editor
// (space on POST / PUT /api/v1/assistant/tasks). A task of a track runs in the track's directory, never in a cwd of
// its own (checkTaskExecutionSpace), its run conversation is one of the track's, and what reaches the phone follows
// the track's policy (exitPolicy with schedule.Task.Space). The health space is one such track; its behavior is unchanged.

// The topic policies of a recurring task (topic_policy): how its runs share conversations.

// taskSpaceAllowed: space is one a task may run in: the assistant's own (""), or a track with a directory of its
// own here (spaceTrack); an archived track or one without a directory is not.
func (s *Service) taskSpaceAllowed(ctx context.Context, space string) bool {
	if space == "" {
		return true
	}
	_, ok := s.spaceTrack(ctx, space)
	return ok
}

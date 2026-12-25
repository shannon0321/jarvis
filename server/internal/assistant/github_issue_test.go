package assistant

import (
	"context"
	"strconv"
	"sync"
)

type testIssueState func(context.Context, string, int) (string, error)

func (f testIssueState) IssueState(ctx context.Context, repo string, number int) (string, error) {
	return f(ctx, repo, number)
}

type fakeIssueForge struct {
	mu            sync.Mutex
	issueState    string
	issueStates   map[string]string
	issueStateErr error
}

func (f *fakeIssueForge) IssueState(_ context.Context, repo string, number int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.issueStateErr != nil {
		return "", f.issueStateErr
	}
	if f.issueStates != nil {
		if st, ok := f.issueStates[repo+"#"+strconv.Itoa(number)]; ok {
			return st, nil
		}
	}
	if f.issueState != "" {
		return f.issueState, nil
	}
	return "open", nil
}

// GitHub's answers as the forge reads them: a merged PR's merge commit; compare's status (ahead / identical: the hub
// has it, behind / diverged: not); 404 a commit the repository does not have. Through the connector, its 404 error is
// the same "not found".

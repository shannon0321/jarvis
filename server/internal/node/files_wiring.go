package node

import (
	"context"
	"os"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (n *Node) fileService() *files.Service {
	n.fileOnce.Do(func() {
		n.fileBrowser = files.New(n.fileConfig())
	})
	return n.fileBrowser
}

func (n *Node) fileConfig() files.Config {
	// An Antigravity session's brain is where its transcript is read from (runtimetranscript.go), not under n.home.
	agyData, agyManaged := agyDataRootFor(n.home), noderunner.AgyHistory(identity.DataDir(n.home))
	config := files.Config{
		Home: n.home, AgentSecret: n.agentSecret, Logf: n.logf,
		ExplainDenied: func(path string, err error) error { return explainDenied(path, n.home, err) },
		GitCommand:    gitCmd, IgnoreCommand: fileIgnoreCommand, GitSignature: n.gitSignature,
		Workspaces: n.fileWorkspaces, RecentDirs: n.recentDirs,
		ConversationPath: func(path string) (string, string, bool) {
			return agyruntime.BrainPath(path, n.home, agyData, agyManaged)
		},
	}
	if n.discovery != nil {
		config.Discovery = n.discovery
	}
	return config
}

func (n *Node) fileWorkspaces(ctx context.Context) (proto.WorkspacesResponse, error) {
	if n.hosts == nil {
		return proto.WorkspacesResponse{}, nil
	}
	return n.listWorkspaces(ctx)
}

func fileBirth(path string, info os.FileInfo) (time.Time, bool) { return files.BirthTime(path, info) }

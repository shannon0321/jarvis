package node

import "github.com/shannon0321/jarvis/server/internal/nodeclient"

// sockRequest is a line on the node socket: the clients' type (internal/nodeclient), the node serving it.
type sockRequest = nodeclient.Request

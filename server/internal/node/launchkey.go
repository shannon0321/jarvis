package node

import (
	"crypto/subtle"

	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

// launcherEnvFor answers launcher.env: the launcher's settings for a request that carries the machine's launch key.
// Any other request gets the same error whatever it names, with none of the settings in it.
func (n *Node) launcherEnvFor(req sockRequest) map[string]any {
	if refused := n.launchKeyRefusal(req); refused != nil {
		return refused
	}
	return n.launcherEnv(req.Name)
}

// launchKeyRefusal is the answer to a request for a provider's secrets (launcher.env, launcher.pi) that does not
// carry the machine's launch key; nil for one that does.
func (n *Node) launchKeyRefusal(req sockRequest) map[string]any {
	path := nodeclient.LaunchKeyPath()
	key, err := launchkey.Ensure(path)
	if err != nil {
		n.logf("%s %q: launch key: %v", req.Kind, req.Name, err)
		return map[string]any{"error": "the node cannot read its launch key " + path + ": " + err.Error()}
	}
	if subtle.ConstantTimeCompare([]byte(req.LaunchKey), []byte(key)) != 1 {
		n.logf("%s %q refused: the request did not carry this machine's launch key", req.Kind, req.Name)
		return map[string]any{"error": "refused: launcher settings go only to a personad launch that can read " + path +
			" (a sandboxed process cannot, and a personad older than the node does not send it)"}
	}
	return nil
}

// launcherEnvRequest is what `personad launch` asks the node for: name's settings, with the launch key when this
// process can read it. When it cannot, the request goes without one and the node's answer says why.
func launcherEnvRequest(name string) sockRequest {
	key, _ := launchkey.Read(nodeclient.LaunchKeyPath())
	return sockRequest{Kind: "launcher.env", Name: name, LaunchKey: key}
}

package node

import (
	"context"
	"encoding/json"
)

func (n *Node) readCUA(ctx context.Context, tool string, args map[string]any) (json.RawMessage, bool) {
	return n.residentPlugins().computer.ReadCUA(ctx, tool, args)
}

type cuaDriver struct{ node *Node }

func (d cuaDriver) EndSession(ctx context.Context, label string) error {
	return d.node.residentPlugins().computer.EndSession(ctx, label)
}

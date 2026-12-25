package files

import (
	"errors"
	"io/fs"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// ProtectedPathError is a refusal from the path guard before opening a file.
type ProtectedPathError string

func (e ProtectedPathError) Error() string { return string(e) }

// Preview sends read errors with codes the Hub can distinguish from a broken RPC connection.
func (n *Service) Preview(path, cwd string, offset int64, stream bool) (*FileContent, error) {
	content, err := n.Read(path, cwd, offset, stream)
	var protected ProtectedPathError
	switch {
	case errors.As(err, &protected), errors.Is(err, fs.ErrPermission):
		return nil, &rpc.Error{Code: "forbidden", Message: err.Error()}
	case errors.Is(err, fs.ErrInvalid):
		return nil, &rpc.Error{Code: "bad_request", Message: err.Error()}
	case errors.Is(err, filemeta.ErrChanged):
		return nil, &rpc.Error{Code: proto.CodeFileChanged, Message: err.Error()}
	case err == nil, errors.Is(err, fs.ErrNotExist):
		return ReadResult(content, err)
	default:
		return nil, &rpc.Error{Code: "internal", Message: err.Error()}
	}
}

package apierr

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func fileReadCode(err error) string {
	var re *rpc.Error
	if !errors.As(err, &re) {
		return ""
	}
	if re.Code != "" {
		return re.Code
	}
	// Older file.read replies serialize the OS error as plain text. Match known
	// read failures, never retry a refusal or a connection error as another path.
	switch re.Message {
	case "iCloud Drive files are not readable remotely", "this path holds secrets and is not readable remotely":
		return "forbidden"
	case "empty path":
		return "bad_request"
	}
	op, _, _ := strings.Cut(re.Message, " ")
	switch op {
	case "lstat", "stat", "open", "readdir", "readlink":
		switch {
		case strings.HasSuffix(re.Message, ": no such file or directory"),
			strings.HasSuffix(re.Message, ": The system cannot find the file specified."),
			strings.HasSuffix(re.Message, ": The system cannot find the path specified."):
			return proto.CodeNotFound
		case strings.HasSuffix(re.Message, ": permission denied"),
			strings.HasSuffix(re.Message, ": operation not permitted"),
			strings.HasSuffix(re.Message, ": Access is denied."):
			return "forbidden"
		}
	}
	if strings.HasPrefix(re.Message, "macOS ") {
		reason := strings.TrimSuffix(re.Message, "）") // i18n-ignore: delimiter emitted by older nodes
		if strings.HasSuffix(reason, ": operation not permitted") || strings.HasSuffix(reason, ": permission denied") {
			return "forbidden"
		}
	}
	if strings.HasPrefix(re.Message, "bad params: ") || strings.HasPrefix(re.Message, "offset ") && strings.Contains(re.Message, " is outside the file (") {
		return "bad_request"
	}
	switch re.Message {
	case context.Canceled.Error(), context.DeadlineExceeded.Error(), rpc.ErrClosed.Error():
		return ""
	}
	if strings.HasPrefix(re.Message, "unknown method") {
		return ""
	}
	return "internal"
}

// WriteFileReadError gives known preview failures their HTTP meaning. The Hub owns
// transport, manager availability and unsupported-method errors.
func WriteFileReadError(w http.ResponseWriter, err error) bool {
	switch fileReadCode(err) {
	case proto.CodeNotFound:
		Write(w, http.StatusNotFound, i18n.Err("http-status.not_found"))
	case "forbidden":
		Write(w, http.StatusForbidden, err)
	case "bad_request":
		Write(w, http.StatusBadRequest, err)
	case proto.CodeFileChanged:
		CallStatus(w, http.StatusConflict, err)
	case "internal":
		Write(w, http.StatusInternalServerError, err)
	default:
		return false
	}
	return true
}

// FileReadMissing recognizes a missing-file reply from either generation of the node.
func FileReadMissing(err error) bool {
	return fileReadCode(err) == proto.CodeNotFound
}

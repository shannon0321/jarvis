package apierr

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// WriteBodyError answers a body decodeBody could not use: 413 (proto.CodeTooLarge) when err is over the limit, else 400
// with bad (the caller's own message, or err itself).
func WriteBodyError(w http.ResponseWriter, err, bad error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		WriteCode(w, http.StatusRequestEntityTooLarge, proto.CodeTooLarge, fmt.Errorf("request body is larger than %d bytes", tooLarge.Limit))
		return
	}
	Write(w, http.StatusBadRequest, bad)
}

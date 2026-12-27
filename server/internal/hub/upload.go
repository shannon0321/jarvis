package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// An attachment spans bounded HTTP requests. The node owns the partial file and checks
// sequential offsets. Seal the next offset with the upload ID so a request cannot select
// another device's upload or a different destination. No file or session table lives here.
type attachmentCursor struct {
	Device, ID   string
	Size, Offset int64
}

// uploadFile streams a raw POST, or one attachment part, to the same node upload.
func (h *Hub) uploadFile(w http.ResponseWriter, r *http.Request, m *Machine) {
	q := r.URL.Query()
	name, dest := strings.TrimSpace(q.Get("name")), q.Get("dest")
	if r.ContentLength < 0 {
		writeErr(w, http.StatusLengthRequired, errors.New("Content-Length is required"))
		return
	}
	cur := attachmentCursor{Size: r.ContentLength}
	limit := int64(proto.MaxUploadBytes)
	switch dest {
	case "", proto.UploadDestAttachment:
	case proto.UploadDestAttachmentPart:
		dest = proto.UploadDestAttachment
		device := principalOf(r.Context()).ID
		if token := r.Header.Get("Upload-Token"); token != "" {
			raw, err := m.uploadTokens.Open(token)
			if err != nil || json.Unmarshal([]byte(raw), &cur) != nil || cur.Device != device {
				writeErrCode(w, http.StatusConflict, "upload_expired", i18n.Err("hub-upload.expired"))
				return
			}
			if r.ContentLength == 0 {
				m.abortUpload(cur.ID)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		} else {
			size, err := strconv.ParseInt(q.Get("size"), 10, 64)
			if err != nil || size <= 0 {
				writeErr(w, http.StatusBadRequest, errors.New("size is required"))
				return
			}
			cur.Device, cur.Size = device, size
		}
	case proto.UploadDestTerminal:
		limit = proto.MaxTerminalUploadBytes
	case proto.UploadDestDir:
		limit = proto.MaxDirUploadBytes
		if strings.TrimSpace(q.Get("dir")) == "" {
			writeErr(w, http.StatusBadRequest, errors.New("dir is required"))
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, errors.New("unknown dest"))
		return
	}
	switch {
	case cur.ID == "" && name == "":
		writeErr(w, http.StatusBadRequest, errors.New("name is required"))
		return
	case cur.Size > limit:
		writeCode(w, http.StatusRequestEntityTooLarge, proto.CodeTooLarge,
			i18n.T(h.requestLang(r), "hub-upload.too_large", i18n.Args{"mb": limit >> 20}), map[string]any{"limit": limit})
		return
	case q.Get("dest") == proto.UploadDestAttachmentPart && r.ContentLength != min(proto.UploadChunkBytes, cur.Size-cur.Offset):
		writeErr(w, http.StatusBadRequest, errors.New("wrong attachment part size"))
		return
	}
	if cur.ID == "" {
		cur.ID = h.beginUpload(w, r, m, name, dest, cur.Size)
		if cur.ID == "" {
			return
		}
	}
	done := false
	defer func() {
		if !done {
			m.abortUpload(cur.ID)
		}
	}()
	body := http.MaxBytesReader(w, r.Body, r.ContentLength)
	buf := make([]byte, min(proto.UploadChunkBytes, r.ContentLength))
	for left := r.ContentLength; left > 0; {
		n, err := io.ReadFull(body, buf[:min(int64(len(buf)), left)])
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		params := map[string]any{"upload_id": cur.ID, "offset": cur.Offset, "data": buf[:n]}
		if err := m.uploadStep(r.Context(), "file.upload.chunk", params, nil); err != nil {
			callErr(w, err)
			return
		}
		cur.Offset += int64(n)
		left -= int64(n)
	}
	if cur.Offset < cur.Size {
		raw, _ := json.Marshal(cur)
		next, err := m.uploadTokens.Seal(string(raw))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		done = true
		writeJSON(w, proto.UploadProgress{Received: cur.Offset, Next: next})
		return
	}
	var out proto.UploadedFile
	if err := m.uploadStep(r.Context(), "file.upload.end", map[string]any{"upload_id": cur.ID}, &out); err != nil {
		callErr(w, err)
		return
	}
	done = true
	h.logf("[%s] file from the phone: %d bytes", m.cfg.ID, out.Size)
	writeJSON(w, out)
}

func (m *Machine) uploadStep(ctx context.Context, method string, params, out any) error {
	c, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return m.call(c, method, params, out)
}

func (m *Machine) abortUpload(id string) {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = m.call(c, "file.upload.abort", map[string]any{"upload_id": id}, nil)
}

func (h *Hub) beginUpload(w http.ResponseWriter, r *http.Request, m *Machine, name, dest string, size int64) string {
	var begin struct {
		UploadID string `json:"upload_id"`
		Dest     string `json:"dest"` // echoed by a node that knows dest=dir
	}
	beginParams := map[string]any{"name": name, "size": size}
	if dest != "" {
		beginParams["dest"] = dest // an old node ignores it and uses the temp directory
	}
	if dest == proto.UploadDestDir {
		q := r.URL.Query()
		beginParams["dir"], beginParams["cwd"], beginParams["conflict"] = q.Get("dir"), q.Get("cwd"), q.Get("conflict")
	}
	err := m.uploadStep(r.Context(), "file.upload.begin", beginParams, &begin)
	if err != nil && dest == proto.UploadDestAttachment && unknownUploadDest(err) {
		// A node without attachment storage can still open a temporary file.
		delete(beginParams, "dest")
		err = m.uploadStep(r.Context(), "file.upload.begin", beginParams, &begin)
	}
	if err != nil {
		if h.nodeOutdated(w, r, err, "hub-upload.outdated", i18n.Args{"name": m.name()}) {
			return ""
		}
		if !unknownUploadDest(err) {
			callErr(w, err)
			return ""
		}
	} else if dest == proto.UploadDestDir && begin.Dest != dest {
		m.abortUpload(begin.UploadID)
	} else {
		return begin.UploadID
	}
	writeCode(w, http.StatusConflict, proto.CodeNodeOutdated, i18n.T(h.requestLang(r), "hub-upload.outdated", i18n.Args{"name": m.name()}), nil)
	return ""
}

// unknownUploadDest: file.upload.begin was refused by a node that does not know the destination asked for.
func unknownUploadDest(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == "" && strings.HasPrefix(re.Message, "unknown upload destination")
}

// writeCode answers with an error code the app acts on, plus extra fields.
func writeCode(w http.ResponseWriter, status int, code, msg string, extra map[string]any) {
	body := map[string]any{"error": msg, "code": code}
	for k, v := range extra {
		body[k] = v
	}
	apierr.WriteBody(w, status, body)
}

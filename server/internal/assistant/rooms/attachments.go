package rooms

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/png"
	"mime"
	"net/http"
	"strconv"
	"strings"

	_ "golang.org/x/image/webp"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var errFilesTooLarge = errors.New("too many attachments or bytes")

// describe derives every public field from the same inputs at upload and at receipt.
// Only decoded raster images can be viewed inline or sent as images to the assistant.
func describe(files []assistantwire.RoomFile) ([]assistantwire.RoomAttachment, error) {
	if len(files) > proto.ImagesPerMessage {
		return nil, errFilesTooLarge
	}
	left := assistantwire.RoomAttachmentBytes
	var out []assistantwire.RoomAttachment
	for _, f := range files {
		left -= len(f.Data)
		if left < 0 {
			return nil, errFilesTooLarge
		}
		if len(f.Data) == 0 || len(f.Name) > 255 || clean(f.Name, 255) != f.Name || strings.Trim(f.Name, ". ") == "" || strings.ContainsAny(f.Name, `/\:*?"<>|`) {
			return nil, badRequest(errors.New("invalid attachment name or empty file"))
		}
		typ := http.DetectContentType(f.Data)
		switch typ {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
			cfg, format, err := image.DecodeConfig(bytes.NewReader(f.Data))
			if err != nil || typ != "image/"+format || cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) > 4096 {
				return nil, badRequest(errors.New("invalid or oversized image"))
			}
			if _, _, err := image.Decode(bytes.NewReader(f.Data)); err != nil {
				return nil, badRequest(errors.New("invalid image"))
			}
		case "application/pdf", "application/zip", "text/plain; charset=utf-8":
		default:
			typ = "application/octet-stream"
		}
		out = append(out, assistantwire.RoomAttachment{Name: f.Name, Mime: typ, Size: len(f.Data)})
	}
	return out, nil
}

func (d *Domain) uploadRoute(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.RoomSay
	if !d.read(w, r, assistantwire.RoomSyncBytes, &in) {
		return
	}
	if len(in.Attachments) == 0 {
		d.fail(w, badRequest(errors.New("expected attachments")))
		return
	}
	d.postLine(w, r, in)
}

func (d *Domain) attachmentRoute(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	room, _, err := d.openRoom(ctx, r.PathValue("id"))
	if err != nil {
		d.fail(w, err)
		return
	}
	l, found, err := d.store().Line(ctx, r.PathValue("line"))
	if err != nil {
		d.fail(w, err)
		return
	}
	i, err := strconv.Atoi(r.PathValue("index"))
	meta := saidBody(l).Attachments
	if !found || l.Room != room.ID || l.Kind != assistantwire.RoomKindSaid || err != nil || i < 0 || i >= len(meta) {
		d.fail(w, Fail(assistantwire.CodeRoomUnknown, errors.New("unknown attachment")))
		return
	}
	data, err := d.file(ctx, room.ID, l.ID, i)
	if err != nil {
		d.fail(w, err)
		return
	}
	f := meta[i]
	disposition := "attachment"
	if r.URL.Query().Get("inline") == "1" && strings.HasPrefix(f.Mime, "image/") {
		disposition = "inline"
	}
	h := w.Header()
	h.Set("Content-Type", f.Mime)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Name}))
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(data)
}

func (d *Domain) file(ctx context.Context, room, line string, index int) ([]byte, error) {
	data, err := d.store().Attachment(ctx, room, line, index)
	if err == nil && data == nil {
		err = Fail(assistantwire.CodeRoomUnknown, errors.New("no such attachment"))
	}
	return data, err
}

// Files loads only the published call identified by the room manager.
func (d *Domain) Files(ctx context.Context, ref FileRef) ([]Attachment, error) {
	line, found, err := d.store().Line(ctx, ref.Line)
	if err != nil {
		return nil, err
	}
	if !found || line.Room != ref.Room || line.Seq == 0 || !personsLine(line) {
		return nil, errors.New("room attachment line unavailable")
	}
	var files []Attachment
	for i, meta := range saidBody(line).Attachments {
		data, err := d.file(ctx, ref.Room, ref.Line, i)
		if err != nil {
			return nil, err
		}
		files = append(files, Attachment{RoomAttachment: meta, Data: data})
	}
	return files, nil
}

// pack loads only the bytes of the public line admitted to this exchange.
func (d *Domain) pack(ctx context.Context, h half) (assistantwire.RoomSync, error) {
	out := compose(h, d.deps.Guard)
	for _, frame := range out.Rooms {
		for _, line := range frame.Lines {
			for i := range line.Attachments {
				data, err := d.store().Attachment(ctx, frame.ID, line.ID, i)
				if err != nil {
					return assistantwire.RoomSync{}, err
				}
				if data == nil {
					return assistantwire.RoomSync{}, errors.New("attachment no longer available for sync")
				}
				line.Attachments[i].Data = data
			}
		}
	}
	return out, nil
}

// Package media validates Todo image attachments and serves their private content.
package media

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The limits of an image a to-do is created with.
const (
	maxPerTodo    = 50      // images one to-do is created with
	maxPhotoBytes = 1 << 20 // one image, decoded
	maxPhotoSide  = 4096    // pixels on its long side
)

var uuidPattern = lazyre.New(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// normalizeUUID is id lowercased and trimmed, and whether it is a UUID.
func normalizeUUID(id string) (string, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	return id, uuidPattern.MatchString(id)
}

type Input struct {
	ID   string `json:"id"`
	Mime string `json:"mime"`
	Data string `json:"data"`
	Name string `json:"name"`
}

// Parse applies the meeting-photo input rules before a to-do is created. The status distinguishes malformed
// images (400) from decoded-size and count limits (413); DecodeConfig bounds pixels before the complete Decode.
func Parse(in []Input, newID func() string) ([]managerstore.TodoImage, int, error) {
	if len(in) > maxPerTodo {
		return nil, http.StatusRequestEntityTooLarge, i18n.Err("assistant-meeting.too_many_images", i18n.Args{"max": maxPerTodo})
	}
	out := make([]managerstore.TodoImage, 0, len(in))
	seen := map[string]bool{}
	for _, row := range in {
		id := row.ID
		if id == "" {
			id = newID()
		} else {
			var ok bool
			if id, ok = normalizeUUID(id); !ok {
				return nil, http.StatusBadRequest, i18n.Err("assistant-meeting.bad_ask_id")
			}
		}
		if seen[id] {
			return nil, http.StatusBadRequest, i18n.Err("assistant-meeting.photo_id_reused")
		}
		seen[id] = true
		if row.Mime != "image/jpeg" && row.Mime != "image/png" {
			return nil, http.StatusBadRequest, i18n.Err("assistant-meeting.bad_photo_mime")
		}
		data, err := base64.StdEncoding.DecodeString(row.Data)
		switch {
		case err != nil || len(data) == 0:
			return nil, http.StatusBadRequest, i18n.Err("assistant-meeting.bad_photo_data")
		case len(data) > maxPhotoBytes:
			return nil, http.StatusRequestEntityTooLarge, i18n.Err("assistant-meeting.image_too_large", i18n.Args{"size": "1 MiB"})
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || "image/"+format != row.Mime || cfg.Width <= 0 || cfg.Height <= 0 {
			return nil, http.StatusBadRequest, i18n.Err("assistant-meeting.bad_photo_data")
		}
		if max(cfg.Width, cfg.Height) > maxPhotoSide {
			return nil, http.StatusBadRequest, i18n.Err("assistant-meeting.photo_too_wide", i18n.Args{"max": maxPhotoSide})
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return nil, http.StatusBadRequest, i18n.Err("assistant-meeting.bad_photo_data")
		}
		out = append(out, managerstore.TodoImage{ID: id, Mime: row.Mime, Width: cfg.Width, Height: cfg.Height,
			Name: row.Name, Size: len(data), Data: data})
	}
	return out, 0, nil
}

// Path is the URL at which an authorized device can fetch one attachment.
func Path(todoID, imageID string) string {
	return "/api/v1/todos/" + url.PathEscape(todoID) + "/images/" + url.PathEscape(imageID)
}

func ProtocolImages(rows []managerstore.TodoImage) []proto.Image {
	if len(rows) == 0 {
		return nil
	}
	out := make([]proto.Image, 0, len(rows))
	for _, row := range rows {
		out = append(out, proto.Image{Mime: row.Mime, Data: base64.StdEncoding.EncodeToString(row.Data),
			Size: len(row.Data), Width: row.Width, Height: row.Height})
	}
	return out
}

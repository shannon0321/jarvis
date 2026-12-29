package todo

import (
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/media"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// ImageMetadata converts stored rows to their API metadata and retains bytes only for the storeless service.
func ImageMetadata(todoID string, rows []managerstore.TodoImage) ([]TodoImage, map[string][]byte) {
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]TodoImage, 0, len(rows))
	var contents map[string][]byte
	for _, row := range rows {
		size := row.Size
		if size == 0 {
			size = len(row.Data)
		}
		out = append(out, TodoImage{ID: row.ID, Mime: row.Mime, Width: row.Width, Height: row.Height,
			URL:  media.Path(todoID, row.ID),
			Name: row.Name, Size: size})
		if len(row.Data) > 0 {
			if contents == nil {
				contents = map[string][]byte{}
			}
			contents[row.ID] = row.Data
		}
	}
	return out, contents
}

package media

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"testing"
)

func TestAttachmentKeepsLegacyMetadataAndProtocolBytes(t *testing.T) {
	t.Parallel()
	const generated = "d0000000-0000-4000-8000-000000000002"
	const supplied = "d0000000-0000-4000-8000-000000000001"
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw.Bytes())
	input := []Input{
		{ID: " D0000000-0000-4000-8000-000000000001 ", Mime: "image/png", Data: encoded, Name: "example.png"},
		{Mime: "image/png", Data: encoded},
	}
	rows, status, err := Parse(input, func() string { return generated })
	if err != nil || status != 0 || len(rows) != 2 {
		t.Fatalf("parse = %d rows, status %d, error %v", len(rows), status, err)
	}
	if rows[0].ID != supplied || rows[0].Name != "example.png" || rows[0].Size != raw.Len() || rows[1].ID != generated {
		t.Fatalf("unexpected attachment metadata %+v, %+v", rows[0], rows[1])
	}
	p := ProtocolImages(rows[:1])[0]
	if p.Mime != "image/png" || p.Width != 2 || p.Height != 3 || p.Size != raw.Len() || p.Data != encoded {
		t.Errorf("node image did not retain its dimensions and bytes: %+v", p)
	}
	input[0].Mime = "image/jpeg"
	if _, status, err := Parse(input[:1], nil); status != http.StatusBadRequest || err == nil {
		t.Fatalf("declared JPEG with PNG data returned status %d, error %v", status, err)
	}
}

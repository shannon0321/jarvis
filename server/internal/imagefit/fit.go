// Package imagefit makes pictures Persona hands a model smaller: scaled down to the size model services read them at,
// and re-encoded as JPEG when that spends fewer bytes of a conversation's inline media budget.
package imagefit

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"

	xdraw "golang.org/x/image/draw"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// MaxSide is the longest side, in pixels, of a picture Persona hands a model: model services scale larger ones down
// on their side, so the extra pixels only spend the conversation's inline media budget.
const MaxSide = proto.ImageMaxSide

// Fit is a PNG or JPEG picture Persona hands a model, with its longest side at most MaxSide and as a JPEG
// when that is smaller. Any other picture, or one that does not decode, is returned as it is.
func Fit(img proto.Image) proto.Image {
	if img.Mime != "image/png" && img.Mime != "image/jpeg" {
		return img
	}
	data, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil || len(data) == 0 {
		return img
	}
	if fitted := Compress(data, MaxSide); fitted != nil {
		return *fitted
	}
	return img
}

// Compress decodes data and, with side > 0, scales it down so its longest side is at most side. A scaled picture is a JPEG
// on white or a PNG, whichever is smaller; one that is not scaled a JPEG where that is smaller than data, else data as it is.
// Data that does not decode is passed on with its sniffed type.
func Compress(data []byte, side int) *proto.Image {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return &proto.Image{Mime: http.DetectContentType(data), Data: base64.StdEncoding.EncodeToString(data)}
	}
	b := img.Bounds()
	// The bytes' own type: recognize JPEG and PNG screenshots.
	out := &proto.Image{Mime: http.DetectContentType(data), Data: base64.StdEncoding.EncodeToString(data), Width: b.Dx(), Height: b.Dy()}
	w, h := b.Dx(), b.Dy()
	scaled := side > 0 && max(w, h) > side
	if scaled {
		w, h = max(1, w*side/max(b.Dx(), b.Dy())), max(1, h*side/max(b.Dx(), b.Dy()))
	}
	flat := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(flat, flat.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	if scaled {
		xdraw.CatmullRom.Scale(flat, flat.Bounds(), img, b, draw.Over, nil)
	} else {
		draw.Draw(flat, flat.Bounds(), img, b.Min, draw.Over)
	}
	var j, p bytes.Buffer
	if jpeg.Encode(&j, flat, &jpeg.Options{Quality: 85}) != nil {
		return out
	}
	switch {
	case !scaled && j.Len() >= len(data):
		return out
	case scaled && j.Len() >= len(data) && png.Encode(&p, flat) == nil && p.Len() < j.Len(): // a flat drawing, a screenshot of text
		out.Mime, out.Data = "image/png", base64.StdEncoding.EncodeToString(p.Bytes())
	default:
		out.Mime, out.Data = "image/jpeg", base64.StdEncoding.EncodeToString(j.Bytes())
	}
	out.Width, out.Height = w, h
	return out
}

package imagefit

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// PNGOf is a w×h picture of noise, as a photo's pixels: PNG cannot shrink it.
func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	seed := uint32(1)
	for i := range img.Pix {
		seed = seed*1664525 + 1013904223
		img.Pix[i] = uint8(seed >> 24)
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPicturesForAModelAreFittedToTheLongestSideAndTheSmallerEncoding(t *testing.T) {
	t.Parallel()
	data := pngOf(t, 2352, 30)
	fitted := Fit(proto.Image{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(data)})
	if fitted.Mime != "image/jpeg" || fitted.Width != MaxSide || fitted.Height != 20 {
		t.Fatalf("fitted = %s %dx%d", fitted.Mime, fitted.Width, fitted.Height)
	}
	if raw, _ := base64.StdEncoding.DecodeString(fitted.Data); len(raw) >= len(data) {
		t.Fatalf("fitted picture is not smaller: %d >= %d", len(raw), len(data))
	}
	if kept := Compress(data, 0); kept.Width != 2352 || kept.Height != 30 {
		t.Fatalf("a picture compressed without a side was rescaled: %dx%d", kept.Width, kept.Height)
	}
	flat := pngOf(t, 1, 1)
	if got := Fit(proto.Image{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(flat)}); got.Mime != "image/png" {
		t.Fatalf("a small picture that JPEG cannot shrink was converted: %s", got.Mime)
	}
	gif := proto.Image{Mime: "image/gif", Data: "R0lGODlhAQABAAAAACw="}
	if got := Fit(gif); got != gif {
		t.Fatalf("a GIF was changed: %+v", got)
	}
}

// A photo that is a small JPEG already does not become a PNG many times its size where it has to be scaled a little.
func TestAScaledPictureTakesTheSmallerOfTheTwoEncodings(t *testing.T) {
	t.Parallel()
	photo := image.NewRGBA(image.Rect(0, 0, MaxSide+32, 600))
	for y := range 600 {
		for x := range MaxSide + 32 {
			grain := uint8((x*7919 + y*104729) % 13)
			photo.Set(x, y, color.RGBA{uint8(x>>3) + grain, uint8(y>>2) + grain, uint8((x+y)>>4) + grain, 255})
		}
	}
	var sent bytes.Buffer
	if err := jpeg.Encode(&sent, photo, &jpeg.Options{Quality: 50}); err != nil {
		t.Fatal(err)
	}
	fitted := Compress(sent.Bytes(), MaxSide)
	raw, _ := base64.StdEncoding.DecodeString(fitted.Data)
	if fitted.Mime != "image/jpeg" || fitted.Width != MaxSide || len(raw) > 3*sent.Len() {
		t.Fatalf("a photo of %d bytes went on as %s, %d px wide, with %d bytes", sent.Len(), fitted.Mime, fitted.Width, len(raw))
	}
	// lines and flat areas are smaller as a PNG, and stay sharp
	text := image.NewRGBA(image.Rect(0, 0, 2*MaxSide, 400))
	for i := range text.Pix {
		text.Pix[i] = 255
	}
	for x := 0; x < 2*MaxSide; x += 64 {
		for y := range 400 {
			text.Set(x, y, color.Black)
		}
	}
	var drawn bytes.Buffer
	if err := png.Encode(&drawn, text); err != nil {
		t.Fatal(err)
	}
	if fitted := Compress(drawn.Bytes(), MaxSide); fitted.Mime != "image/png" || fitted.Width != MaxSide {
		t.Fatalf("a drawing of lines went on as %s, %d px wide", fitted.Mime, fitted.Width)
	}
}

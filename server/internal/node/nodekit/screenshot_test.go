package nodekit

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/imagefit"
)

func TestDriverScreenshotsKeepTheirScaleAndOthersAreFitted(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2352, 30))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if shot := ScreenshotImage(path); shot.Width != 2352 || shot.Height != 30 {
		t.Fatalf("driver screenshot was rescaled: %dx%d", shot.Width, shot.Height)
	}
	if shot := FittedScreenshot(path); shot.Width != imagefit.MaxSide || shot.Height != 20 {
		t.Fatalf("fitted screenshot = %s %dx%d", shot.Mime, shot.Width, shot.Height)
	}
	if ScreenshotImage(filepath.Join(t.TempDir(), "none.png")) != nil {
		t.Fatal("a missing screenshot gave a picture")
	}
}

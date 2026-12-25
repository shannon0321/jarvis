package nodekit

import (
	"os"

	"github.com/shannon0321/jarvis/server/internal/imagefit"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ScreenshotImage is the screenshot cua-driver wrote, as a JPEG when that is smaller (a window's transparent corners
// on white): a desktop's PNG runs to megabytes. Its size stays the driver's: Cua Driver maps a point the model reads
// off the picture back by its own image's scale, so a smaller picture would move every click.
func ScreenshotImage(path string) *proto.Image {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	return imagefit.Compress(data, 0)
}

// FittedScreenshot is the screenshot at path fitted for a model (imagefit.Fit); nil when there is none.
func FittedScreenshot(path string) *proto.Image {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	return imagefit.Compress(data, imagefit.MaxSide)
}

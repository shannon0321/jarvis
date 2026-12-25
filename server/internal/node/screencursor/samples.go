package screencursor

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
)

type desktopSample struct {
	Pointer  *[2]float64  `json:"pointer"`
	Displays [][4]float64 `json:"displays"`
}

// AppKit's edges are inclusive. The last row and column of the framebuffer
// are one pixel inside its extent. Gaps between displays have no hotspot.
func hotspot(sample desktopSample) [4]uint32 {
	if sample.Pointer == nil {
		return [4]uint32{}
	}
	x, y := sample.Pointer[0], sample.Pointer[1]
	left, bottom, right, top := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	onDisplay := false
	for _, d := range sample.Displays {
		dx, dy, w, h := d[0], d[1], d[2], d[3]
		if !(w > 0 && h > 0) {
			continue
		}
		left, bottom = min(left, dx), min(bottom, dy)
		right, top = max(right, dx+w), max(top, dy+h)
		onDisplay = onDisplay || (dx <= x && x <= dx+w && dy <= y && y <= dy+h)
	}
	if !onDisplay {
		return [4]uint32{}
	}
	w, h := math.Floor(right-left), math.Floor(top-bottom)
	if w < 1 || h < 1 || w > math.MaxUint32 || h > math.MaxUint32 {
		return [4]uint32{}
	}
	return [4]uint32{uint32(max(0, min(x-left, w-1))), uint32(max(0, min(top-y, h-1))), uint32(w), uint32(h)}
}

// The fixed record is four big-endian U32s. Zero dimensions clear the hotspot.
func copySamples(out io.Writer, in io.Reader) {
	read := bufio.NewScanner(in)
	for read.Scan() {
		var sample desktopSample
		var record [16]byte
		if json.Unmarshal(read.Bytes(), &sample) == nil {
			for i, value := range hotspot(sample) {
				binary.BigEndian.PutUint32(record[i*4:], value)
			}
		}
		if _, err := out.Write(record[:]); err != nil {
			return
		}
	}
}

package screencursor

import (
	"context"
	"io"
	"os/exec"
)

// NSScreen and NSEvent use AppKit points, with Y increasing upwards. Send only
// changes. A fresh pool bounds temporary Objective-C objects on each poll.
const sampleScript = `
ObjC.import("AppKit");
ObjC.import("Foundation");
const output = $.NSFileHandle.fileHandleWithStandardOutput;
let previous = "";
while (true) {
  const pool = $.NSAutoreleasePool.alloc.init;
  try {
    const pointer = $.NSEvent.mouseLocation;
    const displays = ObjC.unwrap($.NSScreen.screens).map(screen => {
      const {origin, size} = screen.frame;
      return [origin.x, origin.y, size.width, size.height];
    });
    const sample = JSON.stringify({pointer: [pointer.x, pointer.y], displays});
    if (sample !== previous) {
      const data = $(sample + "\n").dataUsingEncoding($.NSUTF8StringEncoding);
      if (!output.writeDataError(data, Ref())) break;
      previous = sample;
    }
  } finally {
    pool.drain;
  }
  $.NSThread.sleepForTimeInterval(0.033);
}`

type nativeSource struct {
	io.ReadCloser
	cmd *exec.Cmd
}

func (p nativeSource) Wait() error { return p.cmd.Wait() }

func startNative(ctx context.Context) (Source, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", sampleScript)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return nativeSource{ReadCloser: stdout, cmd: cmd}, nil
}

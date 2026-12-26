package channels

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

var (
	ErrCannotSend = errors.New("cannot send yet")
	ErrNoChannel  = errors.New("no channel")
)

// Outbound supplies channel capabilities and the transport for one part of a delivery.
type Outbound interface {
	Channel(context.Context, string) (channel.View, bool, error)
	Images(context.Context, string, string) (string, []channel.Blob)
	SendPart(context.Context, string, channel.SendParams, []channel.Blob) error
}

// Send delivers plain text and any supported pictures using stable per-part
// references. A caller retrying after interruption uses the original reference.
func (d *Domain) Send(ctx context.Context, id string, message channel.SendParams) error {
	view, ok, err := d.outbound.Channel(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w %s", ErrNoChannel, id)
	}
	text := strings.TrimSpace(message.Text)
	out := outgoing{channel: id, ref: message.Ref, text: text}
	if text != "" {
		judged, err := d.judgeSend(ctx, view, message.Kind, out)
		if err != nil {
			return err
		}
		text = strings.TrimSpace(judged)
	}
	var pictures []channel.Blob
	if view.Capabilities.ImagesOut && (message.Kind == channel.OutAnswer || message.Kind == channel.OutPush) {
		text, pictures = d.outbound.Images(ctx, id, text)
	}
	if text == "" && len(pictures) == 0 {
		return nil
	}
	pieces := channel.Split(text, view.Capabilities.MaxText)
	for i, piece := range pieces {
		part := message
		part.Text = piece
		if len(pieces) > 1 {
			part.Ref = fmt.Sprintf("%s#%d", message.Ref, i)
		}
		var images []channel.Blob
		if i == len(pieces)-1 {
			images = pictures
		}
		err := d.outbound.SendPart(ctx, id, part, images)
		var re *rpc.Error
		if errors.As(err, &re) && re.Code == assistantwire.CodeCannotSend {
			return cannotSendError{msg: strings.TrimSpace(re.Message)}
		}
		if err != nil {
			return err
		}
	}
	d.wentOut(out)
	return nil
}

type cannotSendError struct{ msg string }

func (e cannotSendError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return ErrCannotSend.Error()
}

func (e cannotSendError) Unwrap() error { return ErrCannotSend }

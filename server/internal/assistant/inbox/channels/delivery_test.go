package channels

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/channel"
)

type deliveredPart struct {
	message channel.SendParams
	images  []channel.Blob
}

type multipartDelivery struct {
	parts        []deliveredPart
	failAfter    int
	interruption error
	image        channel.Blob
}

func (*multipartDelivery) Channel(context.Context, string) (channel.View, bool, error) {
	return channel.View{Capabilities: channel.Capabilities{MaxText: 35, ImagesOut: true}}, true, nil
}

func (d *multipartDelivery) Images(_ context.Context, _ string, text string) (string, []channel.Blob) {
	return strings.TrimSuffix(text, "\npicture"), []channel.Blob{d.image}
}

func (d *multipartDelivery) SendPart(_ context.Context, _ string, message channel.SendParams, images []channel.Blob) error {
	d.parts = append(d.parts, deliveredPart{message: message, images: images})
	if len(d.parts) == d.failAfter {
		return d.interruption
	}
	return nil
}

func TestChannelMultipartRetryKeepsDeliveryReferences(t *testing.T) {
	t.Parallel()
	out := &multipartDelivery{failAfter: 2, interruption: errors.New("send interrupted"), image: channel.Blob{
		Name: "picture", MIME: "image/png", Data: []byte("image data"),
	}}
	d := New(Dependencies{Outbound: out, Hooks: noHooks{}})
	message := channel.SendParams{Ref: "delivery", Text: "First part of the answer\nSecond part of the answer\nThird part of the answer\npicture", Kind: channel.OutAnswer, ReplyTo: "request"}
	if err := d.Send(context.Background(), "example", message); !errors.Is(err, out.interruption) {
		t.Fatalf("interrupted send returned %v", err)
	}
	first := out.parts
	out.parts = nil
	out.failAfter = 0
	if err := d.Send(context.Background(), "example", message); err != nil {
		t.Fatalf("retry: %v", err)
	}
	want := []deliveredPart{
		{message: channel.SendParams{Ref: "delivery#0", Text: "First part of the answer", Kind: channel.OutAnswer, ReplyTo: "request"}},
		{message: channel.SendParams{Ref: "delivery#1", Text: "Second part of the answer", Kind: channel.OutAnswer, ReplyTo: "request"}},
		{message: channel.SendParams{Ref: "delivery#2", Text: "Third part of the answer", Kind: channel.OutAnswer, ReplyTo: "request"}, images: []channel.Blob{out.image}},
	}
	if !reflect.DeepEqual(first, want[:2]) || !reflect.DeepEqual(out.parts, want) {
		t.Fatalf("interrupted delivery %+v, retry %+v, want retry %+v", first, out.parts, want)
	}
}

package channels

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Conversations places an admitted channel message into the Manager's conversation transport.
type Conversations interface {
	ConnectedChannel(context.Context, string) (channel.View, bool)
	RouteMessage(context.Context, string, channel.Message) (Conversation, string, error)
	MessageProfile(context.Context) MessageProfile
	FitImage(context.Context, []byte, int) (channel.Blob, error)
	UploadAttachment(context.Context, string, string, []byte) (string, error)
	StartConversation(context.Context, string, ConversationStart) (Conversation, error)
	BindThread(channelID, thread, machineID, sessionID string, generation uint64) bool
	BindConversation(ctx context.Context, channelID, machineID, sessionID string, generation uint64) bool
	LastSequence(context.Context, string, string) int
	SendOwnerMessage(context.Context, string, uint64, OwnerMessage) (bool, error)
}

type Conversation struct {
	MachineID, MachineName, SessionID, Label string
	New, Main                                bool
}

type MessageProfile struct {
	Owner, AnswerLanguage string
	Locale                i18n.Lang
}

type ConversationStart struct {
	Text         string
	Images       []proto.Image
	Main, Public bool
}

type OwnerMessage struct {
	MachineID, SessionID, Text, ClientID string
	Images                               []proto.Image
	Public                               bool
}

func (d *Domain) ForwardMessage(ctx context.Context, id string, m channel.Message, generation uint64) error {
	if !d.incoming.CurrentBinding(id, generation) {
		return nil
	}
	v, ok := d.conversations.ConnectedChannel(ctx, id)
	if !ok {
		return fmt.Errorf("no channel %s", id)
	}
	if v.Kind == channel.KindMention && m.Owner == nil {
		return errors.New(i18n.T(d.incoming.Language(ctx), "assistant-channels_plugin.mention_owner_required"))
	}
	caps := v.Capabilities.Normalized()
	rt, thread, err := d.conversations.RouteMessage(ctx, id, m)
	if err != nil {
		return err
	}
	// The owner's hooks judge the message before any of it reaches a computer.
	session := hookwire.SessionContext{MachineID: rt.MachineID}
	if !rt.New {
		session.SessionID = rt.SessionID
	}
	if m.Text, err = d.judge(ctx, hookwire.ChannelReceived, session, receivedCause(id, m), hookwire.ChannelPayload{ChannelID: id,
		ChannelKind: string(v.Kind), Chat: m.Chat, Text: m.Text, Attachments: len(m.Images) + len(m.Files)}); err != nil {
		return err
	}
	profile := d.conversations.MessageProfile(ctx)
	lang := profile.Locale
	in := prompts.ChannelMessage{Persona: true, Name: v.Name, Owner: strings.TrimSpace(profile.Owner), Plain: caps.Format == channel.FormatPlain,
		Asks: caps.Asks != channel.AsksNone, ImagesOut: caps.ImagesOut, Public: v.Kind == channel.KindMention, Language: profile.AnswerLanguage,
		Chat: m.Chat, Topic: m.Topic, Context: m.Context, Text: strings.TrimSpace(m.Text), Quote: m.Quote, Forward: m.Forward,
		Unsupported: slices.Clone(m.Unsupported)}
	var images []proto.Image
	for _, img := range m.Images {
		if len(images) >= channel.ImagesMost {
			in.Unsupported = append(in.Unsupported, i18n.T(lang, "assistant-channels_plugin.extra_images"))
			continue
		}
		data, mime := img.Data, img.MIME
		if len(data) > channel.ImageMost { // a photo sent as the original: scaled down to fit, not dropped (#11985)
			fit, err := d.conversations.FitImage(ctx, data, channel.ImageMost)
			if err != nil {
				in.Unsupported = append(in.Unsupported, i18n.T(lang, "assistant-channels_plugin.image_too_large"))
				continue
			}
			data, mime = fit.Data, fit.MIME
		}
		if !strings.HasPrefix(mime, "image/") {
			mime = http.DetectContentType(data)
		}
		images = append(images, proto.Image{Mime: mime, Data: base64.StdEncoding.EncodeToString(data)})
	}
	for _, f := range m.Files {
		if !caps.FilesIn || len(f.Data) > channel.FileMost || rt.MachineID == "" {
			name := textfmt.FirstNonEmpty(f.Name, i18n.T(lang, "assistant-channels_plugin.unnamed"))
			in.Unsupported = append(in.Unsupported, i18n.T(lang, "assistant-channels_plugin.unsupported_file", i18n.Args{"name": i18n.Verbatim(name)}))
			continue
		}
		path, err := d.conversations.UploadAttachment(ctx, rt.MachineID, textfmt.FirstNonEmpty(f.Name, "file"), f.Data)
		if err != nil {
			return fmt.Errorf("%s%w", i18n.T(d.incoming.Language(ctx), "assistant-channels_plugin.save_file", i18n.Args{"machine": rt.MachineName}), err)
		}
		in.Files = append(in.Files, path)
	}
	in.Unsupported = slices.Compact(in.Unsupported)
	if m.Empty() && len(images) == 0 {
		return nil
	}
	text := prompts.RenderChannelMessage(in)
	var ext map[string]string
	if v.Kind == channel.KindMention {
		ext = map[string]string{"chat": m.Chat, "thread": m.Topic, "public": "1"}
	}
	if !d.incoming.CurrentBinding(id, generation) {
		return nil
	}
	run := &channel.Run{ID: id + "_" + m.ID, Channel: id, ReplyTo: m.ID, TargetKind: channel.TargetConversation, Label: rt.Label, Ext: ext,
		Started: d.now().UTC(), Probe: channel.Probe(in.Text, append(slices.Clone(in.Files), in.Forward, in.Quote)...)}
	if rt.New {
		sess, err := d.conversations.StartConversation(ctx, id, ConversationStart{Text: text, Images: images, Main: rt.Main, Public: v.Kind == channel.KindMention})
		if err != nil {
			return fmt.Errorf("%s%w", i18n.T(d.incoming.Language(ctx), "assistant-channels_plugin.not_started"), err)
		}
		if !d.incoming.CurrentBinding(id, generation) {
			return nil
		}
		if thread != "" { // the thread's first message: the thread goes on in it, the channel's target stays
			if !d.conversations.BindThread(id, thread, sess.MachineID, sess.SessionID, generation) {
				return nil
			}
		} else if !rt.Main && !d.conversations.BindConversation(ctx, id, sess.MachineID, sess.SessionID, generation) {
			return nil
		}
		run.MachineID, run.SessionID, run.Probe = sess.MachineID, sess.SessionID, ""
	} else {
		sid := rt.SessionID
		run.MachineID, run.SessionID = rt.MachineID, sid
		run.Base = d.conversations.LastSequence(ctx, rt.MachineID, sid)
		cid := channel.ClientMsgID(id, m.ID)
		run.MsgIDs = []string{cid}
		if !d.incoming.CurrentBinding(id, generation) {
			return nil
		}
		moved, err := d.conversations.SendOwnerMessage(ctx, id, generation, OwnerMessage{MachineID: rt.MachineID, SessionID: sid,
			Text: text, ClientID: cid, Public: v.Kind == channel.KindMention, Images: images})
		if err != nil || !moved {
			return err
		}
		if thread != "" {
			if !d.conversations.BindThread(id, thread, rt.MachineID, sid, generation) {
				return nil
			} // the thread is still alive
		}
	}
	d.StartRun(run, &generation)
	return nil
}

package hub

import (
	"context"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"

	"github.com/shannon0321/jarvis/server/internal/hub/itemframes"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type itemUpsertWatch struct {
	after   uint64
	cut     uint64 // journal before the authoritative backlog read
	history string
	valid   bool
	ready   bool // guarded by client.mu
}

func (h *Hub) beginItemWatch(c *client, address [2]string, token string) *itemUpsertWatch {
	if c.role == roleScoped || !c.wants(proto.FeatureSessionItemUpserts) {
		return nil
	}
	log := &h.itemUpdates
	unlock := log.Lock(address)
	defer unlock()

	epoch := ""
	if !log.Started() {
		epoch = randomHex(8)
	}
	after, valid := log.Begin(epoch, token)
	c.mu.Lock()
	defer c.mu.Unlock()
	if active := c.itemWatches[address]; token == "" && active != nil && !active.ready && active.valid {
		after = active.after
	}
	watch := &itemUpsertWatch{after: after, valid: valid}
	if c.itemWatches == nil {
		c.itemWatches = make(map[[2]string]*itemUpsertWatch)
	}
	c.itemWatches[address] = watch
	return watch
}

func queueItemFrames(c *client, frames [][]byte) bool {
	if len(frames) == 0 {
		c.dropSlow()
		return false
	}
	for _, frame := range frames {
		if !c.queue(frame) {
			return false
		}
	}
	return true
}

func (h *Hub) queueUpsertBacklog(c *client, m *Machine, address [2]string, watch *itemUpsertWatch, event map[string]any) bool {
	frames := itemframes.Frames(address[0], address[1], event)
	return m.queueConversationBacklog(address[1], func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.subs[address] && c.itemWatches[address] == watch {
			queueItemFrames(c, frames)
		}
	})
}

type itemReaderForm struct {
	lang      i18n.Lang
	ring      bool
	closeout  bool
	canonical bool
}

func readerForm(c *client) itemReaderForm {
	return itemReaderForm{c.lang(), c.has(featureCardRing), c.has(featureMarkdownCloseout), c.canonical()}
}

// items applies compatibility before framing or hashing. Keep the source
// slice for identical views so the journal and live frames share encodings.
func (f itemReaderForm) items(items []proto.Item) []proto.Item {
	items = cardCompatItems(f.lang, f.ring, f.closeout, localizedItems(f.lang, items))
	if f.canonical {
		return items
	}
	var out []proto.Item
	for i := range items {
		it := &items[i]
		name, text := compat.LegacyTool(it.ToolName), it.Text
		if it.Kind == proto.KindText && strings.Contains(text, "persona-") {
			text = compat.LegacyContextTags(text)
		}
		if name == it.ToolName && text == it.Text {
			continue
		}
		if out == nil {
			out = slices.Clone(items)
		}
		out[i].ToolName, out[i].Text = name, text
	}
	if out != nil {
		return out
	}
	return items
}

func (f itemReaderForm) frames(address [2]string, page itemframes.Page, token string) [][]byte {
	page.Items = f.items(page.Items)
	return itemframes.Frames(address[0], address[1], itemframes.UpdateEvent(address, page, token))
}

func (h *Hub) publishItemUpserts(clients []*client, address [2]string, items []proto.Item, span itemSpan, moreAfter bool) {
	log := &h.itemUpdates
	if !log.Started() {
		return
	}
	m := h.localMachine(address[0])
	if m == nil {
		return
	}
	unlock := log.Lock(address)
	defer unlock()
	page := itemframes.Page{Items: proto.WithoutImageData(items), MoreAfter: moreAfter, Span: span}
	encoded, err := itemframes.EncodeItems(page.Items)
	var raw []byte
	if err == nil {
		raw, _ = encoded.Page(page)
	}
	var token string
	if !m.queueConversationBacklog(address[1], func() {
		token = log.Append(address, raw)
	}) {
		return
	}

	type delivery struct {
		client *client
		watch  *itemUpsertWatch
		frames [][]byte
	}
	var ready []delivery
	variants := map[itemReaderForm][][]byte{}
	var native [][]byte
	nativeEncoded := false
	for _, c := range clients {
		c.mu.Lock()
		watch := c.itemWatches[address]
		subscribed := c.subs[address] && watch != nil && watch.ready
		c.mu.Unlock()
		if subscribed {
			form := readerForm(c)
			frames, encodedForm := variants[form]
			if !encodedForm {
				projected := page
				projected.Items = form.items(page.Items)
				event := itemframes.UpdateEvent(address, projected, token)
				// The copy-on-write projections keep the source slice when the wire items are the same.
				if len(page.Items) == 0 || &projected.Items[0] == &page.Items[0] {
					if !nativeEncoded && err == nil {
						native = encoded.Frames(address[0], address[1], event)
						nativeEncoded = true
					}
					frames = native
				} else {
					frames = itemframes.Frames(address[0], address[1], event)
				}
				variants[form] = frames
			}
			ready = append(ready, delivery{c, watch, frames})
		}
	}
	m.queueConversationBacklog(address[1], func() {
		for _, d := range ready {
			c := d.client
			c.mu.Lock()
			if c.subs[address] && c.itemWatches[address] == d.watch {
				queueItemFrames(c, d.frames)
			}
			c.mu.Unlock()
		}
	})
}

// finishItemWatch queues retained mutations before releasing this subscription to live pushes.
func (h *Hub) finishItemWatch(c *client, m *Machine, sid string, watch *itemUpsertWatch) bool {
	address := [2]string{m.cfg.ID, sid}
	log := &h.itemUpdates
	unlock := log.Lock(address)
	defer unlock()
	entries, token, available := log.Replay(address, watch.after)

	form := readerForm(c)
	frames, resume := replayItemFrames(address, watch, entries, form, token, available && watch.valid)
	var ready bool
	if !m.queueConversationBacklog(sid, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.subs[address] && c.itemWatches[address] == watch {
			ready = queueItemFrames(c, frames) && resume
			watch.ready = ready
		}
	}) {
		c.sendJSON(deletedConversationEvent(m.cfg.ID, sid))
	}
	return ready
}

func replayItemFrames(address [2]string, watch *itemUpsertWatch, entries []itemframes.Entry, form itemReaderForm, token string, resume bool) ([][]byte, bool) {
	var frames [][]byte
	if resume {
		for _, update := range entries {
			page, err := update.Page()
			if err != nil {
				resume = false
				break
			}
			if update.Sequence <= watch.cut && watch.history != "" && page.History != "" && page.History != watch.history {
				continue
			}
			// Attach the cursor to the complete replay. A broken connection repeats any earlier upserts safely.
			next := form.frames(address, page, "")
			if len(next) == 0 || len(frames)+len(next) >= 256 {
				resume = false
				break
			}
			frames = append(frames, next...)
		}
	}
	if !resume {
		return itemframes.Frames(address[0], address[1], itemframes.ResetEvent(address)), false
	}
	return append(frames, form.frames(address, itemframes.Page{Items: []proto.Item{}}, token)...), true
}

func (h *Hub) sendItemBacklog(ctx context.Context, c *client, m *Machine, sid string, since int, watch *itemUpsertWatch) {
	if watch.valid {
		watch.cut = h.itemUpdates.Latest()
		h.readItemBacklog(ctx, c, m, sid, since, watch)
	}
	if ctx.Err() == nil && h.finishItemWatch(c, m, sid, watch) {
		h.sendLiveText(c, m.cfg.ID, sid)
	}
}

package transcript

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ReceiptKeys separates the successor's seed from the predecessor's request
// for a brief. Both carry the checkpoint id, only the seed enters its segment.
func ReceiptKeys(session, id, text string) (target, checkpoint, decision string) {
	target, _, segmented := proto.ParseSegmentItemID(id)
	if !segmented {
		target = session
	}
	return target, prompts.RolloverCheckpoint(text), prompts.DecisionReceiptID(text)
}

type inputBlock struct {
	position          proto.UserInputPosition
	content, excluded bool
}

func projectInputBlock(it proto.Item) (inputBlock, bool) {
	if it.Role != "user" || (it.Kind != proto.KindText && it.Kind != proto.KindImage) || it.ToolUseID != "" {
		return inputBlock{}, false
	}
	text := strings.TrimSpace(it.Text)
	return inputBlock{
		position: proto.UserInputPosition{ID: it.ID, Seq: it.Seq},
		content:  it.Kind == proto.KindImage || text != "",
		excluded: it.From != "" || it.Wake || prompts.TranscriptInjection(it) != nil || prompts.ItemSource(it) != nil || strings.HasPrefix(text, "/loop"),
	}, true
}

type inputGroups struct {
	byID  map[string]int
	order []inputBlock
}

func (g *inputGroups) add(b inputBlock) {
	id, _, _ := strings.Cut(b.position.ID, "#")
	if g.byID == nil {
		g.byID = make(map[string]int)
	}
	i, ok := g.byID[id]
	if !ok {
		g.byID[id] = len(g.order)
		g.order = append(g.order, b)
		return
	}
	first := &g.order[i]
	first.content = first.content || b.content
	first.excluded = first.excluded || b.excluded
}

func (g *inputGroups) positions() []proto.UserInputPosition {
	out := make([]proto.UserInputPosition, 0, len(g.order))
	for _, b := range g.order {
		if b.content && !b.excluded {
			out = append(out, b.position)
		}
	}
	return out
}

// UserInputPositions groups blocks by entry identity, not text or model turn. Genuine queued inputs count;
// system deliveries, peers, loop wakes and tool-result images do not. No message bodies leave this projection.
func UserInputPositions(items []proto.Item) []proto.UserInputPosition {
	var groups inputGroups
	for _, it := range items {
		if b, ok := projectInputBlock(it); ok {
			groups.add(b)
		}
	}
	return groups.positions()
}

type userInputState struct {
	source fileRevision
	rewind int
	groups inputGroups
	result proto.UserInputIndex
}

type userInputFlight struct {
	done        chan struct{}
	gen, rewind int
	err         error
}

// UserInputs projects all complete lines of the refreshed source. The first cold scan builds its own branch
// tree outside the paging lock. After that, ingestion already has every appended item the projection needs.
func (f *File) UserInputs(ctx context.Context) (proto.UserInputIndex, error) {
	for {
		if err := ctx.Err(); err != nil {
			return proto.UserInputIndex{}, err
		}
		f.mu.Lock()
		source := f.revision()
		rewind := f.rewindRevision
		cached := f.inputIndex
		if cached != nil && cached.source == source && cached.rewind == rewind {
			result := cached.result
			checkIndexed := f.indexedRevisionCheck()
			f.mu.Unlock()
			if err := source.check(checkIndexed); err != nil {
				return proto.UserInputIndex{}, err
			}
			result.Inputs = slices.Clone(result.Inputs)
			if err := ctx.Err(); err != nil {
				return proto.UserInputIndex{}, err
			}
			return result, nil
		}
		flight := f.inputFlight
		if flight == nil || flight.gen != source.gen || flight.rewind != rewind {
			flight = &userInputFlight{done: make(chan struct{}), gen: source.gen, rewind: rewind}
			f.inputFlight = flight
			history := f.history()
			start := 0
			if cached != nil && source.extends(cached.source) &&
				cached.rewind == rewind && cached.result.History == history {
				start = sort.Search(len(f.items), func(i int) bool { return f.items[i].Seq > cached.source.lines })
			} else {
				cached = nil
			}
			f.inputIndex = nil // the flight has exclusive ownership of the mutable groups
			cold := cached == nil && f.base > 0
			var tree *branchTree
			if cold {
				tree = f.freshTree()
			}
			go f.buildUserInputs(flight, source, rewind, cached, f.items[start:], history, tree, f.sources, f.indexedRevisionCheck())
		}
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return proto.UserInputIndex{}, ctx.Err()
		case <-flight.done:
			if flight.err != nil {
				return proto.UserInputIndex{}, flight.err
			}
		}
	}
}

// buildUserInputs owns the mutable projection until it publishes an immutable response.
func (f *File) buildUserInputs(flight *userInputFlight, source fileRevision, rewind int, state *userInputState,
	items []proto.Item, history string, tree *branchTree, sources Sources, checkIndexed func() string,
) {
	if state == nil {
		state = &userInputState{}
	}
	var err error
	if tree != nil {
		source, state.groups, err = f.scanUserInputs(source, rewind, tree, sources)
	} else {
		err = source.check(checkIndexed)
		if err == nil {
			for _, item := range items {
				if b, ok := projectInputBlock(item); ok {
					state.groups.add(b)
				}
			}
		}
	}
	positions := state.groups.positions()
	f.mu.Lock()
	if tree != nil && err == nil && len(tree.hidden) > 0 && len(tree.revoked) == 0 {
		for f.revision() == source && f.rewindRevision == rewind {
			items, base := f.items, f.base
			f.mu.Unlock()
			visible := withoutLines(items, tree.hidden)
			f.mu.Lock()
			if f.revision() == source && f.rewindRevision == rewind && f.base == base {
				if len(visible) != len(f.items) {
					f.invalidateTurnSnapshot()
				}
				f.items = visible
				break
			}
		}
	}
	defer f.mu.Unlock()
	defer close(flight.done)
	if f.inputFlight == flight {
		f.inputFlight = nil
	}
	current := f.revision()
	if current != source || f.rewindRevision != rewind {
		// A validated append remains a usable prefix when another append lands before publication.
		if tree == nil && err == nil && f.rewindRevision == rewind && current.extends(source) && f.history() == history {
			state.source, state.rewind = source, rewind
			state.result = proto.UserInputIndex{Total: len(positions), Inputs: positions, History: history}
			f.inputIndex = state
		}
		return
	}
	if err != nil {
		flight.err = err
		return
	}
	if tree != nil {
		if len(tree.revoked) > 0 {
			f.tree.revoked = tree.revoked
			flight.err = ErrSourceChanged // Refresh replays the history with the revoked rewind removed.
			return
		}
		tree.complete, f.tree = true, tree
	}
	state.source, state.rewind = source, rewind
	state.result = proto.UserInputIndex{Total: len(positions), Inputs: positions, History: f.history()}
	f.inputIndex = state
}

func (f *File) scanUserInputs(source fileRevision, rewind int, tree *branchTree, sources Sources) (fileRevision, inputGroups, error) {
	meta := scanMeta(sources)
	var blocks []inputBlock
	record := func(seq int, line []byte) {
		items := ParseLine(seq, line, &meta)
		meta.tree.raw = nil // branch discovery needs topology, never the line's payload
		trackLine(tree, &meta, items, nil, nil)
		for _, item := range items {
			if item.Role != "user" || (item.Kind != proto.KindText && item.Kind != proto.KindImage) {
				continue
			}
			if b, ok := projectInputBlock(LightItem(item)); ok {
				blocks = append(blocks, b)
			}
		}
	}
	var from int64
	seq := 1
	for {
		err := source.scan(from, seq, true, record)
		f.mu.Lock()
		current, currentRewind := f.revision(), f.rewindRevision
		f.mu.Unlock()
		if currentRewind != rewind || !current.extends(source) {
			return source, inputGroups{}, ErrSourceChanged
		}
		if err != nil {
			return source, inputGroups{}, err
		}
		if current == source {
			if err := source.check(nil); err != nil {
				return source, inputGroups{}, err
			}
			break
		}
		from, seq, source = source.end, source.lines+1, current
	}
	var groups inputGroups
	for _, b := range blocks {
		if !tree.hidden[uuidOf(b.position.ID)] {
			groups.add(b)
		}
	}
	return source, groups, nil
}

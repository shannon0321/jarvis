package inbox

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

// Collect applies rounds in order within an epoch. Empty read failures leave
// the source's prior items alone, while a failed source can still carry held
// results that the hub collected earlier.
func (d *Domain) Collect(ctx context.Context, round assistantwire.InboxRound) error {
	if err := d.Ready(ctx); err != nil {
		return err
	}
	d.collectionMu.Lock()
	defer d.collectionMu.Unlock()
	if round.Seq > 0 {
		if round.Epoch == d.epoch && round.Seq <= d.seq {
			d.deps.Logf("inbox: round %d is older than %d, which was applied: dropped", round.Seq, d.seq)
			return nil
		}
		d.epoch, d.seq = round.Epoch, round.Seq
	}
	batch := d.openCollection(ctx, round)
	for _, source := range round.Sources {
		if source.ReadError != "" && len(source.Things) == 0 {
			continue
		}
		batch.readSource(ctx, source)
	}
	batch.commit(ctx)
	return nil
}

// SeparateThings preserves typed blocks for migrated sources and ignores
// generic connector counts unless that source declares their meaning.
func SeparateThings(source assistantwire.InboxSource, things []connector.InboxThing) (generic, migrated []connector.InboxThing) {
	generic = things
	if source.Migrated {
		generic = things[:0:0]
		for _, thing := range things {
			if thing.Extra.HasBlock() {
				migrated = append(migrated, thing)
			} else {
				generic = append(generic, thing)
			}
		}
	}
	if !source.Counts {
		generic = withoutCounts(generic)
	}
	return generic, migrated
}

func withoutCounts(things []connector.InboxThing) []connector.InboxThing {
	var out []connector.InboxThing
	for i, t := range things {
		if t.Extra == nil || t.Extra.Count == 0 {
			continue
		}
		if out == nil {
			out = slices.Clone(things)
		}
		x := *t.Extra
		x.Count = 0
		out[i].Extra = &x
	}
	if out == nil {
		return things
	}
	return out
}

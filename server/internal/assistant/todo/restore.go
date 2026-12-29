package todo

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// InventoryStore reads the durable rows owned by the Todo inventory.
type InventoryStore interface {
	ListTodos(context.Context) ([]managerstore.TodoRow, error)
	ListAllTodoSpaces(context.Context) ([]managerstore.TodoSpaceRow, error)
	ListAllTodoAgents(context.Context) ([]managerstore.TodoAgentRow, error)
	ListTodoThreads(context.Context) (map[string]managerstore.TodoThread, error)
	ListTodoSources(context.Context) (map[string]managerstore.TodoSource, error)
}

// Restoration holds a generation until all assistant-owned projections have
// been read successfully. Its session and workspace indexes are built once.
type Restoration struct {
	items  map[string]*Todo
	active map[[2]string]string
	spaces map[string]string
}

func (r *Restoration) Item(id string) *Todo { return r.items[id] }

func (w Edit) ReadDurableInventory(ctx context.Context, st InventoryStore) (*Restoration, error) {
	w.book.initInventory()
	if st == nil {
		return &Restoration{items: w.book.todos, active: w.book.activeBySession, spaces: w.book.spacesByKey}, nil
	}
	tlist, err := st.ListTodos(ctx)
	if err != nil {
		return nil, err
	}
	if gates, ok := st.(interface {
		DeletedRequestGates(context.Context) (map[string]bool, error)
	}); ok {
		w.book.deletedRequestGates, err = gates.DeletedRequestGates(ctx)
		if err != nil {
			return nil, err
		}
	}
	slist, err := st.ListAllTodoSpaces(ctx)
	if err != nil {
		return nil, err
	}
	alist, err := st.ListAllTodoAgents(ctx)
	if err != nil {
		return nil, err
	}

	tmap := make(map[string]*Todo, len(tlist))
	active := make(map[[2]string]string)
	spaces := make(map[string]string)

	for _, tr := range tlist {
		images, imageData := ImageMetadata(tr.ID, tr.Images)
		tmap[tr.ID] = &Todo{
			ID:         tr.ID,
			Title:      tr.Title,
			Notes:      tr.Notes,
			DoneAt:     tr.DoneAt,
			CreatedAt:  tr.CreatedAt,
			UpdatedAt:  tr.UpdatedAt,
			Origin:     tr.Origin,
			PlanID:     tr.PlanID,
			StartError: tr.StartError, StartFailedAt: tr.StartFailedAt,
			DoneBy:     tr.DoneBy,
			DoneReason: tr.DoneReason,
			ReopenedAt: tr.ReopenedAt,
			Quiet:      tr.Quiet,
			Spaces:     make([]TodoSpace, 0),
			Agents:     make([]TodoAgent, 0),
			Images:     images,
			ImageData:  imageData,
		}
		tmap[tr.ID].SetPlan(tr)
		tmap[tr.ID].RelatedIDs = tr.RelatedIDs
	}

	for _, sr := range slist {
		if t, ok := tmap[sr.TodoID]; ok {
			t.Spaces = append(t.Spaces, TodoSpace{
				MachineID: sr.MachineID,
				Space:     sr.Space,
				LinkedAt:  sr.LinkedAt,
			})
			spaces[SpaceKey(sr.MachineID, sr.Space)] = sr.TodoID
		}
	}

	for _, ar := range alist {
		t, ok := tmap[ar.TodoID]
		if !ok {
			continue
		}
		t.Agents = append(t.Agents, TodoAgent{
			MachineID:   ar.MachineID,
			SessionID:   ar.SessionID,
			LinkedAt:    ar.LinkedAt,
			ReleasedAt:  ar.ReleasedAt,
			Title:       ar.Title,
			Cwd:         ar.Cwd,
			Agent:       ar.Agent,
			StartError:  ar.StartError,
			Source:      ar.Source,
			Via:         ar.Via,
			DismissedAt: ar.DismissedAt,
			Assignment:  todorecord.DecodeAssignment(ar.Assignment),
		})
		if ar.ReleasedAt == nil && ar.DismissedAt == nil && t.DoneAt == nil && t.StartError == "" {
			active[[2]string{ar.MachineID, ar.SessionID}] = t.ID
		}
	}

	return &Restoration{items: tmap, active: active, spaces: spaces}, nil
}

func (r *Restoration) ReadThreadSources(ctx context.Context, st InventoryStore) error {
	threads, err := st.ListTodoThreads(ctx)
	if err != nil {
		return err
	}
	for id, th := range threads {
		if t, ok := r.items[id]; ok {
			t.Thread = &th
		}
	}
	sources, err := st.ListTodoSources(ctx)
	if err != nil {
		return err
	}
	for id, src := range sources {
		if t, ok := r.items[id]; ok {
			t.Source = &src
		}
	}
	return nil
}

func (w Edit) PublishRestoration(r *Restoration) {
	w.book.todos = r.items
	w.book.activeBySession = r.active
	w.book.spacesByKey = r.spaces
	w.book.loaded = true
}

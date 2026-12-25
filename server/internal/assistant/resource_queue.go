package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/db"
	rq "github.com/shannon0321/jarvis/server/internal/resourcequeue"
)

const resourceDefinitionsKey = "shared_resources"

type resourceDB interface {
	Transaction(context.Context, func(*db.Tx) error) error
}

func (s *Service) resourceDefinitions(ctx context.Context) ([]rq.Definition, error) {
	out := []rq.Definition{}
	if st := s.store(); st != nil {
		_, err := st.Setting(ctx, resourceDefinitionsKey, &out)
		return out, err
	}
	return out, nil
}
func resourceMirrorKey(id string) string { return "shared_resources.mirror." + id }
func (s *Service) resourceMirror(ctx context.Context, id string) rq.Snapshot {
	var snap rq.Snapshot
	snap.Unknown = true
	if st := s.store(); st != nil {
		_, _ = st.Setting(ctx, resourceMirrorKey(id), &snap)
	}
	return snap
}

// resourceRows serializes all admission and settlement on the resource, including across manager restarts.
func (s *Service) resourceRows(ctx context.Context, d rq.Definition, fn func(*[]rq.Lease)) ([]rq.Lease, error) {
	st, ok := s.store().(resourceDB)
	if !ok {
		return nil, errors.New("resource database unavailable")
	}
	var leases []rq.Lease
	originalBodies := map[string]string{}
	snap := s.resourceMirror(ctx, d.ID)
	err := st.Transaction(ctx, func(tx *db.Tx) error {
		now := time.Now().UTC()
		rows, err := tx.Query(ctx, `SELECT body FROM resource_leases WHERE resource=$1 AND (state IN ('queued','granted') OR updated_at > $2) ORDER BY seq`, d.ID, now.Add(-12*time.Hour))
		if err != nil {
			return err
		}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				rows.Close()
				return err
			}
			var l rq.Lease
			if err := json.Unmarshal(raw, &l); err != nil {
				rows.Close()
				return err
			}
			leases = append(leases, l)
			canonical, e := json.Marshal(l)
			if e != nil {
				rows.Close()
				return e
			}
			originalBodies[l.ID] = string(canonical)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		heldBefore := map[string]bool{}
		for _, l := range leases {
			heldBefore[l.ID] = l.State == "granted"
		}
		rq.Expire(leases, now)
		freshMirror := !snap.Unknown && snap.Queue != nil && now.Sub(snap.ObservedAt) < 30*time.Second
		// External tickets also participate in dedupe, including submissions made by older clients.
		if freshMirror {
			for _, list := range [][]rq.Job{snap.Queue.Running, snap.Queue.Waiting} {
				for _, job := range list {
					key, e := rq.Key(job.Project, job.Commit, job.Groups)
					if e != nil {
						continue
					}
					found := false
					for i := range leases {
						l := &leases[i]
						if l.Key == key && (l.State == "queued" || l.State == "granted") {
							found = true
							if l.External {
								if job.Slot > 0 {
									l.State = "granted"
								} else {
									l.State = "queued"
								}
								l.HeartbeatUntil = snap.ObservedAt.Add(90 * time.Second)
								l.HoldUntil = snap.ObservedAt.Add(time.Hour)
							}
							break
						}
					}
					if found {
						continue
					}
					var externalSeq int64
					if err := tx.QueryRow(ctx, `UPDATE resource_lease_sequence SET value = value + 1 WHERE id=1 RETURNING value`).Scan(&externalSeq); err != nil {
						return err
					}
					state := "queued"
					if job.Slot > 0 {
						state = "granted"
					}
					leases = append(leases, rq.Lease{ID: randomHex(16), Seq: externalSeq, Resource: d.ID, Key: key, State: state, External: true, ExternalRef: job.Identity(), Holder: rq.Holder{Machine: d.Mirror.Machine, Session: "runner:" + job.Identity(), Label: job.Project}, CreatedAt: now, WaitUntil: now.Add(90 * time.Minute), HeartbeatUntil: now.Add(90 * time.Second), HoldUntil: now.Add(time.Hour)})
				}
			}
		}
		rq.Expire(leases, now)
		if fn != nil {
			fn(&leases)
			rq.Expire(leases, now)
		}
		// A durable sequence fences grants in grant order, including after the recent-result window was pruned from
		// this transaction's read.
		for i := range leases {
			l := &leases[i]
			if l.State == "granted" && !heldBefore[l.ID] {
				if err := tx.QueryRow(ctx, `UPDATE resource_fence_tokens SET value = value + 1 WHERE id=1 RETURNING value`).Scan(&l.Token); err != nil {
					return err
				}
			}
		}
		// Status polling does not rewrite unchanged leases or their retained result logs.
		updates := map[string][]byte{}
		for _, l := range leases {
			body, e := json.Marshal(l)
			if e != nil {
				return e
			}
			if originalBodies[l.ID] != string(body) {
				updates[l.ID] = body
			}
		}
		// Expire old active rows before inserting replacements, preserving the partial unique index.
		for _, l := range leases {
			if updates[l.ID] != nil && originalBodies[l.ID] != "" && l.State != "queued" && l.State != "granted" {
				if _, err := tx.Exec(ctx, `UPDATE resource_leases SET state=$2 WHERE id=$1`, l.ID, l.State); err != nil {
					return err
				}
			}
		}
		for _, l := range leases {
			body, changed := updates[l.ID]
			if !changed {
				continue
			}
			if tag, e := tx.Exec(ctx, `INSERT INTO resource_leases(id,resource,seq,state,dedupe_key,body,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(id) DO UPDATE SET state=EXCLUDED.state,body=EXCLUDED.body,updated_at=EXCLUDED.updated_at WHERE resource_leases.resource=EXCLUDED.resource AND resource_leases.dedupe_key=EXCLUDED.dedupe_key`, l.ID, d.ID, l.Seq, l.State, l.Key, string(body), now); e != nil {
				return e
			} else if tag.RowsAffected() != 1 {
				return errors.New("request ID already belongs to another key")
			}
		}
		return nil
	})
	if leases == nil {
		leases = []rq.Lease{}
	}
	return leases, err
}
func (s *Service) resourceStatus(ctx context.Context, id string) ([]rq.Status, error) {
	defs, err := s.resourceDefinitions(ctx)
	if err != nil {
		return nil, err
	}
	out := []rq.Status{}
	for _, d := range defs {
		if id != "" && id != d.ID {
			continue
		}
		rows, err := s.resourceRows(ctx, d, nil)
		if err != nil {
			return nil, err
		}
		active := make([]rq.Lease, 0)
		for _, l := range rows {
			if l.State == "queued" || l.State == "granted" {
				active = append(active, l)
			}
		}
		out = append(out, rq.Status{Definition: d, MirrorState: s.resourceMirror(ctx, d.ID), Leases: active})
	}
	return out, nil
}
func (s *Service) resourceRoutes() {
	s.handle("GET /api/v1/resources", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.resourceStatus(r.Context(), r.URL.Query().Get("resource"))
		if err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"resources": out})
	})
	s.handle("PUT /api/v1/resources", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("full role required"))
			return
		}
		var in struct {
			Resources []rq.Definition `json:"resources"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			apierr.Write(w, 400, err)
			return
		}
		switch err := s.putResourceDefinitions(r.Context(), in.Resources); {
		case errors.Is(err, rq.ErrInvalidDefinition):
			apierr.Write(w, 400, err)
		case errors.Is(err, errNoResourceStore):
			apierr.Write(w, 503, err)
		case err != nil:
			apierr.Call(w, err)
		default:
			apierr.WriteJSON(w, in)
		}
	})
}

var errNoResourceStore = errors.New("resource database unavailable")

// putResourceDefinitions saves the registry (PUT /api/v1/resources, persona_settings machines.resources), checked first.
func (s *Service) putResourceDefinitions(ctx context.Context, defs []rq.Definition) error {
	if err := rq.CheckDefinitions(defs); err != nil {
		return err
	}
	if s.store() == nil {
		return errNoResourceStore
	}
	return s.store().PutSetting(ctx, resourceDefinitionsKey, defs)
}
func (s *Service) resourceLoop(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		s.resourceRefresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (s *Service) resourceRefresh(ctx context.Context) {
	defs, err := s.resourceDefinitions(ctx)
	if err != nil {
		return
	}
	for _, d := range defs {
		if ctx.Err() != nil {
			return
		}
		snap := s.resourceMirror(ctx, d.ID)
		snap.AttemptedAt = time.Now().UTC()
		snap.Unknown = true
		check, cancel := context.WithTimeout(ctx, 25*time.Second)
		if s.devs != nil {
			raw, err := s.devs.CallNode(check, d.Mirror.Machine, "resource.queue", resourceParams(map[string]any{"mirror": d.Mirror}))
			if err == nil {
				var next rq.Snapshot
				if json.Unmarshal(raw, &next) == nil {
					if next.Queue != nil {
						snap = next
					} else {
						snap.Raw = next.Raw
					}
				}
			}
		}
		cancel()
		if s.store() != nil {
			_ = s.store().PutSetting(ctx, resourceMirrorKey(d.ID), snap)
		}
		if s.store() != nil && s.devs != nil && !snap.Unknown && snap.Queue != nil {
			rows, e := s.resourceRows(ctx, d, nil)
			if e == nil {
				for _, l := range rows {
					if !l.External || (l.State != "queued" && l.State != "granted") {
						continue
					}
					present := false
					for _, list := range [][]rq.Job{snap.Queue.Running, snap.Queue.Waiting} {
						for _, j := range list {
							if j.Identity() == l.ExternalRef {
								present = true
							}
						}
					}
					if present {
						continue
					}
					parts := strings.Split(l.Key, "|")
					if len(parts) != 3 {
						continue
					}
					check, done := context.WithTimeout(ctx, 15*time.Second)
					raw, e := s.devs.CallNode(check, d.Mirror.Machine, "resource.result", resourceParams(map[string]any{"mirror": d.Mirror, "project": parts[0], "commit": parts[1], "groups": strings.Split(parts[2], ",")}))
					done()
					var outcome *rq.Outcome
					if e == nil {
						_ = json.Unmarshal(raw, &outcome)
					}
					// The latest completed result may still belong to a previous same-key run.
					// Wait for this run's result; a missing result is not completion or cancellation.
					if outcome == nil || outcome.Run != l.ExternalRef {
						continue
					}
					_, _ = s.resourceRows(ctx, d, func(current *[]rq.Lease) {
						for i := range *current {
							r := &(*current)[i]
							if r.ID == l.ID {
								r.State = "released"
								r.Outcome = outcome
							}
						}
					})
				}
			}
		}
		if s.store() != nil {
			_ = s.store().PutSetting(ctx, resourceMirrorKey(d.ID), snap)
		}
	}
	if list, err := s.resourceStatus(ctx, ""); err == nil && len(list) > 0 {
		s.event(ctx, map[string]any{"type": "resources", "resources": list})
	}
}

func resourceParams(v any) json.RawMessage { raw, _ := json.Marshal(v); return raw }

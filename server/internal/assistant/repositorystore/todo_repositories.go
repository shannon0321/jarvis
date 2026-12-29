// Package repositorystore keeps to-do repository associations in the assistant manager's database.
package repositorystore

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	repository "github.com/shannon0321/jarvis/server/internal/repositorywire"
)

// Store adds repository persistence to the manager's ordinary database store.
// Embedding preserves every unrelated assistant store capability on the same connection pool.
type Store struct{ *managerstore.Store }

// New wraps the assistant manager's database without opening another pool.
func New(database *managerstore.Store) *Store { return &Store{Store: database} }

func decodeTodoRepositories(id string, revision int64, raw []byte) (repository.TaskSet, error) {
	out := repository.TaskSet{SchemaVersion: 1, TodoID: id, Revision: revision, Repositories: []repository.TaskRepository{}}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out.Repositories); err != nil {
			return out, err
		}
		if out.Repositories == nil {
			return out, repository.Problem("store_unavailable")
		}
	}
	return out, nil
}

type rowReader interface {
	QueryRow(context.Context, string, ...any) db.Row
}

func (d *Store) TodoRepositories(ctx context.Context, id string) (repository.TaskSet, error) {
	return readTodoRepositories(ctx, d, id)
}

func readTodoRepositories(ctx context.Context, q rowReader, id string) (repository.TaskSet, error) {
	var revision int64
	var raw []byte
	err := q.QueryRow(ctx, `SELECT COALESCE(r.revision,0), r.repositories FROM todos t LEFT JOIN todo_repository_sets r ON r.todo_id=t.id WHERE t.id=$1`, id).Scan(&revision, &raw)
	if errors.Is(err, db.ErrNoRows) {
		return repository.TaskSet{}, managerstore.ErrTodoNotFound
	}
	if err != nil {
		return repository.TaskSet{}, err
	}
	return decodeTodoRepositories(id, revision, raw)
}

// ListTodoRepositories loads saved repository associations for the named to-dos in one query.
func (d *Store) ListTodoRepositories(ctx context.Context, ids []string) (map[string][]repository.TaskRepository, error) {
	out := make(map[string][]repository.TaskRepository, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := d.Query(ctx, `SELECT todo_id, repositories FROM todo_repository_sets WHERE todo_id IN (SELECT value FROM json_each($1))`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var todoID string
		var raw []byte
		if err := rows.Scan(&todoID, &raw); err != nil {
			return out, err
		}
		set, err := decodeTodoRepositories(todoID, 0, raw)
		if err != nil {
			return out, err
		}
		if len(set.Repositories) > 0 {
			out[todoID] = set.Repositories
		}
	}
	return out, rows.Err()
}

// ReadTodoRepositoriesTx reads the association set in the caller's serialized
// write transaction so preparation can persist the selected snapshot atomically.
func ReadTodoRepositoriesTx(ctx context.Context, tx *db.Tx, id string, expected *int64) (repository.TaskSet, error) {
	set, err := readTodoRepositories(ctx, tx, id)
	if err != nil {
		return repository.TaskSet{}, err
	}
	if expected != nil && set.Revision != *expected {
		return repository.TaskSet{}, repository.Problem("revision_conflict")
	}
	return set, nil
}

// ReadRepositoryCatalogTx reads the catalog in the same write transaction as
// association validation and save.
func ReadRepositoryCatalogTx(ctx context.Context, tx *db.Tx) (repository.Catalog, error) {
	var raw []byte
	var catalog repository.Catalog
	err := tx.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, repository.CatalogKey).Scan(&raw)
	if errors.Is(err, db.ErrNoRows) {
		return catalog, nil
	}
	if err != nil {
		return catalog, err
	}
	err = json.Unmarshal(raw, &catalog)
	return catalog, err
}

func writeTodoRepositoriesTx(ctx context.Context, tx *db.Tx, set repository.TaskSet) error {
	raw, err := json.Marshal(set.Repositories)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO todo_repository_sets(todo_id,revision,repositories) VALUES($1,$2,$3) ON CONFLICT(todo_id) DO UPDATE SET revision=$2,repositories=$3`, set.TodoID, set.Revision, string(raw))
	return err
}

func (d *Store) CreateTodoWithRepositories(ctx context.Context, t managerstore.TodoRow, in repository.CreateBindings) error {
	if !repository.ValidRevision(in.CatalogRevision) || in.Repositories == nil {
		return repository.Problem("invalid")
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if err := managerstore.CreateTodoTx(ctx, tx, t); err != nil {
			return err
		}
		catalog, err := ReadRepositoryCatalogTx(ctx, tx)
		if err != nil {
			return err
		}
		if catalog.Revision != *in.CatalogRevision {
			return repository.Problem("catalog_conflict")
		}
		rows, err := repository.Bind(nil, in.Repositories, catalog)
		if err != nil {
			return err
		}
		return writeTodoRepositoriesTx(ctx, tx, repository.TaskSet{TodoID: t.ID, Revision: 1, Repositories: rows})
	})
}

func (d *Store) SetTodoRepositories(ctx context.Context, id string, in repository.SetInput) (repository.TaskSet, error) {
	var out repository.TaskSet
	if !repository.ValidRevision(in.ExpectedRevision) || !repository.ValidRevision(in.ExpectedCatalogRevision) || in.Repositories == nil {
		return out, repository.Problem("invalid")
	}
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		cur, err := ReadTodoRepositoriesTx(ctx, tx, id, in.ExpectedRevision)
		if err != nil {
			return err
		}
		catalog, err := ReadRepositoryCatalogTx(ctx, tx)
		if err != nil {
			return err
		}
		if catalog.Revision != *in.ExpectedCatalogRevision {
			return repository.Problem("catalog_conflict")
		}
		if err := rememberTodoRepositoryLinksTx(ctx, tx, id, repositoryURLs(cur.Repositories), false); err != nil {
			return err
		}
		rows, err := repository.Bind(cur.Repositories, in.Repositories, catalog)
		if err != nil {
			return err
		}
		cur.Repositories = rows
		cur.Revision++
		out = cur
		return writeTodoRepositoriesTx(ctx, tx, cur)
	})
	return out, err
}

func (d *Store) SetTodoRepositoryLinks(ctx context.Context, id, repoID string, in repository.LinksInput) (repository.TaskSet, error) {
	var out repository.TaskSet
	if !repository.ValidRevision(in.ExpectedRevision) || in.Links == nil {
		return out, repository.Problem("invalid")
	}
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		cur, err := ReadTodoRepositoriesTx(ctx, tx, id, in.ExpectedRevision)
		if err != nil {
			return err
		}
		if err := rememberTodoRepositoryLinksTx(ctx, tx, id, repositoryURLs(cur.Repositories), false); err != nil {
			return err
		}
		for index, row := range cur.Repositories {
			if row.RepoID == repoID {
				links, err := repository.NormalizeLinks(row.SourceSnapshot.Identity, in.Links)
				if err != nil {
					return err
				}
				repository.PreserveLinkTitles(row.Links, links, in.Links)
				cur.Repositories[index].Links = links
				cur.Revision++
				out = cur
				return writeTodoRepositoriesTx(ctx, tx, cur)
			}
		}
		return repository.Problem("not_found")
	})
	return out, err
}

func repositoryURLs(rows []repository.TaskRepository) []string {
	urls := []string{}
	for _, row := range rows {
		for _, link := range row.Links {
			urls = append(urls, link.CanonicalURL)
		}
	}
	return urls
}
func rememberTodoRepositoryLinksTx(ctx context.Context, tx *db.Tx, id string, urls []string, legacy bool) error {
	if urls == nil {
		urls = []string{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO todo_repository_link_receipts(todo_id,seen_urls,legacy_imported) VALUES($1,$2,$3)
 ON CONFLICT(todo_id) DO UPDATE SET seen_urls=(
   SELECT json_group_array(value) FROM (
     SELECT value FROM json_each(todo_repository_link_receipts.seen_urls)
     UNION SELECT value FROM json_each(EXCLUDED.seen_urls)
   )
 ), legacy_imported=todo_repository_link_receipts.legacy_imported OR EXCLUDED.legacy_imported`, id, urls, legacy)
	return err
}

// ImportTodoRepositoryLinks is additive and serializes with interactive edits on the Todo.
// Historical imports run once; repeated reports cannot resurrect removed references.
// An explicit agent/user request can deliberately add a previously removed reference.
func (d *Store) ImportTodoRepositoryLinks(ctx context.Context, id string, urls []string, source string) (repository.TaskSet, bool, error) {
	input := make([]repository.LinkInput, 0, len(urls))
	for _, raw := range urls {
		input = append(input, repository.LinkInput{URL: raw})
	}
	return d.ImportTodoRepositoryLinkDetails(ctx, id, input, source)
}

// ImportTodoRepositoryLinkDetails uses the same transaction for references and titles.
func (d *Store) ImportTodoRepositoryLinkDetails(ctx context.Context, id string, input []repository.LinkInput, source string) (repository.TaskSet, bool, error) {
	var out repository.TaskSet
	var changed bool
	if source != "legacy" && source != "report" && source != "explicit" {
		return out, false, repository.Problem("invalid")
	}
	if len(input) > repository.MaxTaskRepositories*repository.MaxRepositoryLinks {
		return out, false, repository.Problem("limit")
	}
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		cur, err := ReadTodoRepositoriesTx(ctx, tx, id, nil)
		if err != nil {
			return err
		}
		out = cur
		var seen []string
		var legacy bool
		err = tx.QueryRow(ctx, `SELECT seen_urls,legacy_imported FROM todo_repository_link_receipts WHERE todo_id=$1`, id).Scan(&seen, &legacy)
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return err
		}
		if source == "legacy" && legacy {
			return nil
		}
		pending := []repository.LinkInput{}
		canonical := []string{}
		for _, in := range input {
			_, link, err := repository.ParseTaskLinkInput(in)
			if err != nil {
				return err
			}
			canonical = append(canonical, link.CanonicalURL)
			if source == "explicit" || !slices.Contains(seen, link.CanonicalURL) {
				pending = append(pending, repository.LinkInput{URL: link.CanonicalURL, Title: link.Title, Role: in.Role, Resolved: in.Resolved})
			}
		}
		if len(pending) == 0 {
			if source == "legacy" {
				return rememberTodoRepositoryLinksTx(ctx, tx, id, canonical, true)
			}
			return nil
		}
		catalog, err := ReadRepositoryCatalogTx(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := repository.MergeTaskLinkDetails(cur.Repositories, pending, catalog)
		if err != nil {
			return err
		}
		if source != "explicit" { // the hub did not observe a repository only a worker's words named
			for i := len(cur.Repositories); i < len(rows); i++ {
				rows[i].AddedBy = repository.AddedByReport
			}
		}
		if !reflect.DeepEqual(rows, cur.Repositories) {
			if cur.Revision >= repository.MaxRevision {
				return repository.Problem("limit")
			}
			cur.Repositories = rows
			cur.Revision++
			changed = true
			if err := writeTodoRepositoriesTx(ctx, tx, cur); err != nil {
				return err
			}
		}
		out = cur
		return rememberTodoRepositoryLinksTx(ctx, tx, id, canonical, source == "legacy")
	})
	return out, changed && err == nil, err
}

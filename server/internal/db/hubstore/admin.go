package hubstore

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// AdminSession is a browser signed in to the hub admin UI. IDHash is the SHA-256 of the cookie value.
type AdminSession struct {
	IDHash    string
	CSRF      string
	CreatedAt time.Time
	ExpiresAt time.Time
	Source    string
	UserAgent string
}

// AdminPasswordHash is the administrator's password hash, "" while none was set.
func (d *Store) AdminPasswordHash(ctx context.Context) (string, error) {
	var hash string
	err := d.QueryRow(ctx, `SELECT password_hash FROM admin_credentials WHERE id = 1`).Scan(&hash)
	if errors.Is(err, db.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

// BrowserPasswords reads only the two public sign-in flags.
func (d *Store) BrowserPasswords(ctx context.Context) (admin, connection bool, err error) {
	err = d.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM admin_credentials WHERE id = 1 AND password_hash <> ''),
		EXISTS (SELECT 1 FROM client_password WHERE id = 1 AND enabled)`).Scan(&admin, &connection)
	return
}

// IssueAdminDevice checks the verified password is still current in the same
// write that creates the device. A reset invalidates any outstanding checks.
func (d *Store) IssueAdminDevice(ctx context.Context, verifiedHash string, device DeviceToken, tokenHash string) (bool, error) {
	tag, err := d.Exec(ctx, `INSERT INTO device_tokens (id, name, kind, role, token_hash)
		SELECT $1, $2, $3, $4, $5 FROM admin_credentials
		WHERE id = 1 AND password_hash <> '' AND password_hash = $6`,
		device.ID, device.Name, device.Kind, device.Role, tokenHash, verifiedHash)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SetAdminPassword stores the hash. With ifUnset it only sets the first password: false when one was already there
// (two browsers racing through first-run setup; only the first wins).
func (d *Store) SetAdminPassword(ctx context.Context, hash string, ifUnset bool) (bool, error) {
	q := `INSERT INTO admin_credentials (id, password_hash) VALUES (1, $1)
		ON CONFLICT (id) DO UPDATE SET password_hash = EXCLUDED.password_hash, updated_at = persona_now()`
	if ifUnset {
		q = `INSERT INTO admin_credentials (id, password_hash) VALUES (1, $1) ON CONFLICT (id) DO NOTHING`
	}
	tag, err := d.Exec(ctx, q, hash)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ClearAdminPassword removes the password and every session: the next visit is first-run setup again.
func (d *Store) ClearAdminPassword(ctx context.Context) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM admin_credentials`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM admin_sessions`)
		return err
	})
}

func (d *Store) CreateAdminSession(ctx context.Context, s AdminSession) error {
	_, err := d.Exec(ctx, `INSERT INTO admin_sessions (id_hash, csrf, expires_at, source, user_agent) VALUES ($1, $2, $3, $4, $5)`,
		s.IDHash, s.CSRF, s.ExpiresAt, s.Source, s.UserAgent)
	if err == nil {
		// Expired sessions are only ever looked up to be refused: drop them while adding one.
		_, _ = d.Exec(ctx, `DELETE FROM admin_sessions WHERE expires_at <= persona_now()`)
	}
	return err
}

// AdminSessionByHash is the unexpired session with that hash, nil when there is none.
func (d *Store) AdminSessionByHash(ctx context.Context, hash string) (*AdminSession, error) {
	var s AdminSession
	err := d.QueryRow(ctx, `SELECT id_hash, csrf, created_at, expires_at, source, user_agent FROM admin_sessions
		WHERE id_hash = $1 AND expires_at > persona_now()`, hash).Scan(&s.IDHash, &s.CSRF, &s.CreatedAt, &s.ExpiresAt, &s.Source, &s.UserAgent)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (d *Store) DeleteAdminSession(ctx context.Context, hash string) error {
	_, err := d.Exec(ctx, `DELETE FROM admin_sessions WHERE id_hash = $1`, hash)
	return err
}

// SetAdminPasswordSignOut replaces the password and signs every browser out but keep, in one transaction: a
// password change must not leave a session made with the old one.
func (d *Store) SetAdminPasswordSignOut(ctx context.Context, hash, keep string) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO admin_credentials (id, password_hash) VALUES (1, $1)
			ON CONFLICT (id) DO UPDATE SET password_hash = EXCLUDED.password_hash, updated_at = persona_now()`, hash); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM admin_sessions WHERE id_hash <> $1`, keep)
		return err
	})
}

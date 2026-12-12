package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Profile is what the user can change about how they appear to others. The
// display name is the one shown on comments, sharing lists and published
// pages.
type Profile struct {
	DisplayName string    `json:"display_name"`
	CreatedAt   time.Time `json:"created_at"`
}

// GetProfile returns the user's profile, or an empty one for an account made
// before profiles existed.
func GetProfile(ctx context.Context, db *sql.DB, userID string) (Profile, error) {
	var (
		profile Profile
		name    sql.NullString
	)
	err := db.QueryRowContext(ctx,
		`SELECT display_name, created_at FROM profiles WHERE id = $1::uuid`, userID,
	).Scan(&name, &profile.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, nil
	}
	if err != nil {
		return Profile{}, err
	}
	profile.DisplayName = name.String
	return profile, nil
}

// SetDisplayName stores the name others see. The profile row is created if
// the account predates the trigger that normally makes it.
func SetDisplayName(ctx context.Context, db *sql.DB, userID, name string) error {
	_, err := db.ExecContext(ctx, `
		INSERT INTO profiles (id, display_name) VALUES ($1::uuid, $2)
		ON CONFLICT (id) DO UPDATE SET display_name = excluded.display_name, updated_at = now()`,
		userID, name)
	return err
}

// ErrAccountDeletionUnavailable means the database role the API connects
// with may not delete from auth.users, so the account cannot be removed here.
var ErrAccountDeletionUnavailable = errors.New("account deletion is not available on this server")

// DeleteAccount removes the user's sign-in and, through ON DELETE CASCADE on
// every table that references auth.users, all of their data: notes and
// everything attached to them, memberships, API keys and profile. Comments and
// other people's records keep their rows with the author cleared.
//
// It returns the hashes of the user's API keys, so the caller can evict them
// from the authentication cache at once.
func DeleteAccount(ctx context.Context, db *sql.DB, userID string) ([]string, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, sql.ErrNoRows
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT token_hash FROM api_keys WHERE user_id = $1::uuid`, userID)
	if err != nil {
		return nil, err
	}
	var hashes []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			rows.Close()
			return nil, err
		}
		hashes = append(hashes, hash)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result, err := tx.ExecContext(ctx, `DELETE FROM auth.users WHERE id = $1::uuid`, userID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42501" { // insufficient_privilege
			return nil, ErrAccountDeletionUnavailable
		}
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, sql.ErrNoRows
	}
	return hashes, tx.Commit()
}

// CreateStarterNote creates note only if its owner has no notes at all, and
// reports whether it did. A per-user lock makes the check and the insert one
// step, so two requests at once (two tabs, a retry, a double-mounted
// component) cannot both create one.
func CreateStarterNote(ctx context.Context, db *sql.DB, note *Note) (int64, bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('scholia:starter-note:' || $1))`, note.OwnerUserID,
	); err != nil {
		return 0, false, err
	}

	var hasNotes bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM notes WHERE owner_user_id = $1::uuid)`, note.OwnerUserID,
	).Scan(&hasNotes); err != nil {
		return 0, false, err
	}
	if hasNotes {
		return 0, false, nil
	}

	noteID, err := insertNote(ctx, tx, note)
	if err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return noteID, true, nil
}

package storage

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
)

// DocUpdate is one stored Yjs update of a note's collaborative document. Data
// is opaque to the server; encoding/json sends it as base64.
type DocUpdate struct {
	ID   int64  `json:"id"`
	Data []byte `json:"data"`
}

// ListDocUpdates returns the whole update log of a note, oldest first. An
// empty log means the document has not been created from the note's HTML yet.
func ListDocUpdates(ctx context.Context, db *sql.DB, noteID int64) ([]DocUpdate, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, data FROM note_doc_updates WHERE note_id = $1 ORDER BY id ASC`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	updates := make([]DocUpdate, 0)
	for rows.Next() {
		var u DocUpdate
		if err := rows.Scan(&u.ID, &u.Data); err != nil {
			return nil, err
		}
		updates = append(updates, u)
	}
	return updates, rows.Err()
}

// AppendDocUpdate stores one update and returns its id.
func AppendDocUpdate(ctx context.Context, db *sql.DB, noteID int64, data []byte) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `
		INSERT INTO note_doc_updates (note_id, data) VALUES ($1, $2) RETURNING id`,
		noteID, data).Scan(&id)
	return id, err
}

// SeedDoc stores data as the document's first update, but only if the log is
// still empty, and reports whether it did.
//
// Two people opening an old note at once would each build a document from its
// HTML. Yjs would merge both, and the note would show its content twice. The
// note row lock makes exactly one seed win; the loser discards its own and
// loads the winner's.
func SeedDoc(ctx context.Context, db *sql.DB, noteID int64, data []byte) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM notes WHERE id = $1 FOR UPDATE`, noteID); err != nil {
		return false, err
	}

	var exists bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM note_doc_updates WHERE note_id = $1)`, noteID).Scan(&exists); err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO note_doc_updates (note_id, data) VALUES ($1, $2)`, noteID, data); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// CompactDoc replaces the listed updates with one merged snapshot.
//
// The client names exactly the rows it merged instead of "everything up to id
// N": identity values are handed out before commit, so a row with a lower id
// can become visible after a higher one. A range delete could drop an update
// the snapshot never saw.
func CompactDoc(ctx context.Context, db *sql.DB, noteID int64, snapshot []byte, mergedIDs []int64) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// Serialise compactions of the same note; appends are unaffected.
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM notes WHERE id = $1 FOR UPDATE`, noteID); err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM note_doc_updates WHERE note_id = $1 AND id = ANY($2::bigint[])`,
		noteID, int64ArrayLiteral(mergedIDs)); err != nil {
		return 0, err
	}

	var id int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO note_doc_updates (note_id, data) VALUES ($1, $2) RETURNING id`,
		noteID, snapshot).Scan(&id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// int64ArrayLiteral renders ids as a Postgres array literal, for the same
// driver-independence reason as pqTextArray.
func int64ArrayLiteral(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

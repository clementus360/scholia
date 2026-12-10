package storage

import (
	"context"
	"database/sql"
	"time"
)

// NoteComment is one comment on a block of a note. A thread is a root comment
// (ParentID nil) and its replies; only roots are resolved.
type NoteComment struct {
	ID           int64      `json:"id"`
	NoteID       int64      `json:"note_id"`
	BlockID      string     `json:"block_id"`
	ParentID     *int64     `json:"parent_id"`
	AuthorUserID string     `json:"author_user_id"`
	AuthorName   string     `json:"author_name"`
	Body         string     `json:"body"`
	Quote        string     `json:"quote"`
	ResolvedAt   *time.Time `json:"resolved_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

const commentColumns = `c.id, c.note_id, c.block_id, c.parent_id, coalesce(c.author_user_id::text, ''),
	coalesce(p.display_name, ''), c.body, c.quote, c.resolved_at, c.created_at, c.updated_at`

func scanComment(scanner interface{ Scan(...any) error }) (NoteComment, error) {
	var c NoteComment
	var parentID sql.NullInt64
	var resolvedAt sql.NullTime
	if err := scanner.Scan(
		&c.ID, &c.NoteID, &c.BlockID, &parentID, &c.AuthorUserID,
		&c.AuthorName, &c.Body, &c.Quote, &resolvedAt, &c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return NoteComment{}, err
	}
	if parentID.Valid {
		c.ParentID = &parentID.Int64
	}
	if resolvedAt.Valid {
		c.ResolvedAt = &resolvedAt.Time
	}
	return c, nil
}

// ListComments returns every comment on a note, oldest first, so a client can
// group replies under their roots in one pass.
func ListComments(ctx context.Context, db *sql.DB, noteID int64) ([]NoteComment, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT `+commentColumns+`
		FROM note_comments c LEFT JOIN profiles p ON p.id = c.author_user_id
		WHERE c.note_id = $1
		ORDER BY c.created_at ASC, c.id ASC`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	comments := make([]NoteComment, 0)
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

// GetComment returns nil when the comment is not on this note.
func GetComment(ctx context.Context, db *sql.DB, noteID, commentID int64) (*NoteComment, error) {
	row := db.QueryRowContext(ctx, `
		SELECT `+commentColumns+`
		FROM note_comments c LEFT JOIN profiles p ON p.id = c.author_user_id
		WHERE c.note_id = $1 AND c.id = $2`, noteID, commentID)
	c, err := scanComment(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// CreateComment adds a comment. A reply takes its block from its root, so a
// thread cannot be split across blocks, and replying to a reply attaches to the
// same root. It returns sql.ErrNoRows when parentID is not on this note.
func CreateComment(ctx context.Context, db *sql.DB, c *NoteComment) (int64, error) {
	blockID := c.BlockID
	quote := c.Quote
	var parentID *int64

	if c.ParentID != nil {
		var rootID int64
		err := db.QueryRowContext(ctx, `
			SELECT coalesce(parent_id, id), block_id, quote FROM note_comments
			WHERE note_id = $1 AND id = $2`, c.NoteID, *c.ParentID,
		).Scan(&rootID, &blockID, &quote)
		if err != nil {
			return 0, err
		}
		parentID = &rootID
	}

	var id int64
	err := db.QueryRowContext(ctx, `
		INSERT INTO note_comments (note_id, block_id, parent_id, author_user_id, body, quote)
		VALUES ($1, $2, $3, $4::uuid, $5, $6)
		RETURNING id`,
		c.NoteID, blockID, parentID, c.AuthorUserID, c.Body, quote,
	).Scan(&id)
	return id, err
}

func UpdateCommentBody(ctx context.Context, db *sql.DB, noteID, commentID int64, body string) error {
	result, err := db.ExecContext(ctx, `
		UPDATE note_comments SET body = $3 WHERE note_id = $1 AND id = $2`, noteID, commentID, body)
	return requireAffected(result, err)
}

// SetCommentResolved resolves or reopens a thread. Only roots carry the flag.
func SetCommentResolved(ctx context.Context, db *sql.DB, noteID, commentID int64, userID string, resolved bool) error {
	var result sql.Result
	var err error
	if resolved {
		result, err = db.ExecContext(ctx, `
			UPDATE note_comments SET resolved_at = now(), resolved_by = $3::uuid
			WHERE note_id = $1 AND id = $2 AND parent_id IS NULL`, noteID, commentID, userID)
	} else {
		result, err = db.ExecContext(ctx, `
			UPDATE note_comments SET resolved_at = NULL, resolved_by = NULL
			WHERE note_id = $1 AND id = $2 AND parent_id IS NULL`, noteID, commentID)
	}
	return requireAffected(result, err)
}

// DeleteComment removes a comment; deleting a root removes its replies through
// the parent_id cascade.
func DeleteComment(ctx context.Context, db *sql.DB, noteID, commentID int64) error {
	result, err := db.ExecContext(ctx, `
		DELETE FROM note_comments WHERE note_id = $1 AND id = $2`, noteID, commentID)
	return requireAffected(result, err)
}

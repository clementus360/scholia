package storage

import (
	"context"
	"database/sql"
	"time"
)

// NotePublication is a note's public, read-only link. Anyone holding Token can
// read the note without signing in; see GetPublishedNote.
type NotePublication struct {
	Token       string    `json:"token"`
	PublishedAt time.Time `json:"published_at"`
}

// PublicNote is everything a published note exposes. It is deliberately
// narrower than Note: no ids, no owner id or email, no role, no organization.
type PublicNote struct {
	Title       string    `json:"title"`
	Content     string    `json:"content"`
	OwnerName   string    `json:"owner_name"`
	VerseIDs    []string  `json:"verse_ids"`
	PublishedAt time.Time `json:"published_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// GetPublication returns nil when the note is not published.
func GetPublication(ctx context.Context, db *sql.DB, noteID int64) (*NotePublication, error) {
	var pub NotePublication
	err := db.QueryRowContext(ctx, `
		SELECT token, published_at FROM note_publications WHERE note_id = $1`, noteID,
	).Scan(&pub.Token, &pub.PublishedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pub, nil
}

// PublishNote publishes the note, or returns its existing publication
// unchanged, so publishing twice keeps the same URL.
func PublishNote(ctx context.Context, db *sql.DB, noteID int64, publishedBy string) (*NotePublication, error) {
	// Same generator as share links: 24 random bytes, URL-safe base64.
	token, err := newShareToken()
	if err != nil {
		return nil, err
	}

	// The no-op update makes RETURNING yield the existing row on conflict.
	var pub NotePublication
	err = db.QueryRowContext(ctx, `
		INSERT INTO note_publications (note_id, token, published_by)
		VALUES ($1, $2, $3::uuid)
		ON CONFLICT (note_id) DO UPDATE SET token = note_publications.token
		RETURNING token, published_at`,
		noteID, token, publishedBy,
	).Scan(&pub.Token, &pub.PublishedAt)
	if err != nil {
		return nil, err
	}
	return &pub, nil
}

// UnpublishNote removes the note's public link. The token stops working at
// once; publishing again issues a new one. Unpublishing a note that is not
// published is not an error.
func UnpublishNote(ctx context.Context, db *sql.DB, noteID int64) error {
	_, err := db.ExecContext(ctx, `DELETE FROM note_publications WHERE note_id = $1`, noteID)
	return err
}

// GetPublishedNote returns the note behind a publication token, or nil for an
// unknown token. It needs no caller: the token is the authorization.
func GetPublishedNote(ctx context.Context, db *sql.DB, token string) (*PublicNote, error) {
	var (
		note   PublicNote
		noteID int64
	)
	err := db.QueryRowContext(ctx, `
		SELECT n.id, n.title, n.content, coalesce(p.display_name, ''), pub.published_at, n.updated_at
		FROM note_publications pub
		JOIN notes n ON n.id = pub.note_id
		LEFT JOIN profiles p ON p.id = n.owner_user_id
		WHERE pub.token = $1`, token,
	).Scan(&noteID, &note.Title, &note.Content, &note.OwnerName, &note.PublishedAt, &note.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	verseIDs, err := getNoteVerseIDs(ctx, db, noteID)
	if err != nil {
		return nil, err
	}
	note.VerseIDs = verseIDs
	return &note, nil
}

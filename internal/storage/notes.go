package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Note is a user-authored study note. It lives in Postgres, not in the Bible
// SQLite file.
//
// OwnerUserID is a Supabase Auth user UUID. It is never serialized: a shared
// note shows its owner's display name instead, which is all a client needs.
//
// Role is the caller's role on the note (see roles.go) and OwnerName is filled
// only for notes shared with the caller. Both are empty on the verse-context
// paths, which only ever return the caller's own notes.
//
// Folder and Tags are the note's organization, shared by everyone with access
// (not per-user). Tags is never nil, so it always serializes as an array.
// Published reports whether the note has a public read-only link.
//
// VerseIDs is omitzero, not omitempty: the list and single-note paths always
// load it and send [] for a note without verses, while the verse-context paths
// do not load it at all and leave it out.
type Note struct {
	ID            int64     `json:"id"`
	OwnerUserID   string    `json:"-"`
	Title         string    `json:"title"`
	MainReference string    `json:"main_reference"`
	Content       string    `json:"content"`
	Folder        string    `json:"folder"`
	Tags          []string  `json:"tags"`
	Published     bool      `json:"published"`
	VerseIDs      []string  `json:"verse_ids,omitzero"`
	Role          string    `json:"role,omitempty"`
	OwnerName     string    `json:"owner_name,omitempty"`
	CreatedAt     time.Time `json:"created_at,omitzero"`
	UpdatedAt     time.Time `json:"updated_at,omitzero"`
}

// noteExecutor is satisfied by both *sql.DB and *sql.Tx, letting the verse-link
// helpers run inside or outside a transaction.
type noteExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// owner_user_id is a Postgres uuid and is selected as ::text so it scans into a
// plain Go string. Likewise every uuid parameter below is written as $n::uuid —
// without the cast Postgres rejects the comparison with
// "operator does not exist: uuid = text".
//
// tags is a text[] and is selected as JSON text for the same reason: database/sql
// has no array type. JSON rather than array_to_string, because a tag may
// contain any separator we might pick.

// noteOrganizationColumns selects folder, tags and the published flag for the
// note aliased n. Every note select includes it, so the JSON shape is the same
// on every path.
const noteOrganizationColumns = `n.folder, array_to_json(n.tags)::text,
	EXISTS (SELECT 1 FROM note_publications np WHERE np.note_id = n.id)`

func scanNote(scanner interface{ Scan(...any) error }) (Note, error) {
	var note Note
	var tags string
	if err := scanner.Scan(
		&note.ID, &note.OwnerUserID, &note.Title, &note.MainReference,
		&note.Content, &note.CreatedAt, &note.UpdatedAt,
		&note.Folder, &tags, &note.Published,
	); err != nil {
		return Note{}, err
	}
	note.Tags = decodeTags(tags)
	return note, nil
}

// decodeTags parses the JSON array noteOrganizationColumns selects. It never
// returns nil.
func decodeTags(raw string) []string {
	tags := make([]string, 0)
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &tags)
	}
	if tags == nil {
		tags = make([]string, 0)
	}
	return tags
}

func collectNotes(rows *sql.Rows) ([]Note, error) {
	defer rows.Close()

	notes := make([]Note, 0)
	for rows.Next() {
		note, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, note)
	}
	return notes, rows.Err()
}

// GetNotesByVerseID returns the caller's notes attached to a given verse.
//
// Note that this touches only the notes and note_verses tables — it never joins
// against the verses table, which is why notes could be moved to Postgres
// without splitting a query in half.
func GetNotesByVerseID(ctx context.Context, db *sql.DB, ownerID, verseID string, limit, offset int) ([]Note, error) {
	if strings.TrimSpace(ownerID) == "" {
		return []Note{}, nil
	}

	rows, err := db.QueryContext(ctx, `
		SELECT n.id, n.owner_user_id::text, n.title, n.main_reference, n.content, n.created_at, n.updated_at,
		       `+noteOrganizationColumns+`
		FROM notes n
		INNER JOIN note_verses nv ON nv.note_id = n.id
		WHERE nv.verse_id = $1 AND n.owner_user_id = $2::uuid
		ORDER BY n.updated_at DESC, n.id DESC
		LIMIT $3 OFFSET $4`, verseID, ownerID, limit, offset)
	if err != nil {
		return nil, err
	}
	return collectNotes(rows)
}

// GetNotesForVerseIDs returns the caller's notes for many verses in one query,
// keyed by verse id.
//
// The range context endpoint previously called GetNotesByVerseID once per
// verse. Against SQLite that was merely wasteful; against Postgres it is a
// network round trip each time, so a twenty-verse range cost twenty of them —
// around half a second before any work is done.
//
// Callers must preserve their own ordering by walking their verse list and
// looking each id up here. Within a verse, notes keep the same
// updated_at DESC, id DESC order the per-verse query used.
func GetNotesForVerseIDs(ctx context.Context, db *sql.DB, ownerID string, verseIDs []string) (map[string][]Note, error) {
	result := map[string][]Note{}
	if strings.TrimSpace(ownerID) == "" || len(verseIDs) == 0 {
		return result, nil
	}

	rows, err := db.QueryContext(ctx, `
		SELECT nv.verse_id, n.id, n.owner_user_id::text, n.title, n.main_reference,
		       n.content, n.created_at, n.updated_at, `+noteOrganizationColumns+`
		FROM notes n
		INNER JOIN note_verses nv ON nv.note_id = n.id
		WHERE n.owner_user_id = $1::uuid AND nv.verse_id = ANY($2)
		ORDER BY n.updated_at DESC, n.id DESC`, ownerID, pqTextArray(verseIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			verseID string
			note    Note
			tags    string
		)
		if err := rows.Scan(
			&verseID, &note.ID, &note.OwnerUserID, &note.Title, &note.MainReference,
			&note.Content, &note.CreatedAt, &note.UpdatedAt,
			&note.Folder, &tags, &note.Published,
		); err != nil {
			return nil, err
		}
		note.Tags = decodeTags(tags)
		result[verseID] = append(result[verseID], note)
	}
	return result, rows.Err()
}

// pqTextArray renders a Go slice as a Postgres text[] literal.
//
// database/sql has no array type, and how a driver encodes []string is
// driver-specific. Building the literal here keeps the behaviour identical
// regardless of driver, matching the array_to_string approach used elsewhere.
func pqTextArray(values []string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, v := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		// Quote every element and escape backslashes and quotes. Verse ids are
		// generated internally, but quoting unconditionally keeps this correct
		// if that ever stops being true.
		b.WriteByte('"')
		for _, r := range v {
			if r == '"' || r == '\\' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// pqInt64Array renders ids as a Postgres bigint[] literal, for the same reason
// as pqTextArray.
func pqInt64Array(ids []int64) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	b.WriteByte('}')
	return b.String()
}

// accessibleNoteColumns selects a note together with the caller's role on it
// and, for shared notes, the owner's display name. It expects the caller's
// user id as $1 and the aliases n (notes), m (the caller's note_members row,
// left joined) and p (the owner's profile, left joined).
const accessibleNoteColumns = `n.id, n.owner_user_id::text, n.title, n.main_reference, n.content,
	n.created_at, n.updated_at, ` + noteOrganizationColumns + `,
	CASE WHEN n.owner_user_id = $1::uuid THEN 'owner' ELSE m.role END,
	CASE WHEN n.owner_user_id = $1::uuid THEN '' ELSE coalesce(p.display_name, '') END`

const accessibleNoteJoins = `FROM notes n
	LEFT JOIN note_members m ON m.note_id = n.id AND m.user_id = $1::uuid
	LEFT JOIN profiles p ON p.id = n.owner_user_id`

func scanAccessibleNote(scanner interface{ Scan(...any) error }) (Note, error) {
	var note Note
	var tags string
	if err := scanner.Scan(
		&note.ID, &note.OwnerUserID, &note.Title, &note.MainReference,
		&note.Content, &note.CreatedAt, &note.UpdatedAt,
		&note.Folder, &tags, &note.Published, &note.Role, &note.OwnerName,
	); err != nil {
		return Note{}, err
	}
	note.Tags = decodeTags(tags)
	return note, nil
}

// ListNotes returns the notes the caller owns and the notes shared with them,
// most recently updated first. Role tells the two apart. Each note carries its
// verse ids, fetched for the whole page in one more query.
func ListNotes(ctx context.Context, db *sql.DB, userID string, limit, offset int) ([]Note, error) {
	if strings.TrimSpace(userID) == "" {
		return []Note{}, nil
	}

	rows, err := db.QueryContext(ctx, `
		SELECT `+accessibleNoteColumns+`
		`+accessibleNoteJoins+`
		WHERE n.owner_user_id = $1::uuid OR m.user_id IS NOT NULL
		ORDER BY n.updated_at DESC, n.id DESC
		LIMIT $2 OFFSET $3`, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	notes := make([]Note, 0)
	for rows.Next() {
		note, err := scanAccessibleNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, note)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	noteIDs := make([]int64, len(notes))
	for i, note := range notes {
		noteIDs[i] = note.ID
	}
	verseIDs, err := getVerseIDsForNotes(ctx, db, noteIDs)
	if err != nil {
		return nil, err
	}
	for i := range notes {
		notes[i].VerseIDs = verseIDs[notes[i].ID]
		if notes[i].VerseIDs == nil {
			notes[i].VerseIDs = make([]string, 0)
		}
	}
	return notes, nil
}

// GetNoteByID returns a single note the caller can access, with their role on
// it, or (nil, nil) when it does not exist or they have no access. Both cases
// are deliberately indistinguishable to the caller so the API cannot be used to
// probe for other users' note IDs.
func GetNoteByID(ctx context.Context, db *sql.DB, userID string, noteID int64) (*Note, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, nil
	}

	row := db.QueryRowContext(ctx, `
		SELECT `+accessibleNoteColumns+`
		`+accessibleNoteJoins+`
		WHERE n.id = $2 AND (n.owner_user_id = $1::uuid OR m.user_id IS NOT NULL)`, userID, noteID)

	note, err := scanAccessibleNote(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	verseIDs, err := getNoteVerseIDs(ctx, db, note.ID)
	if err != nil {
		return nil, err
	}
	note.VerseIDs = verseIDs
	return &note, nil
}

func CreateNote(ctx context.Context, db *sql.DB, note *Note) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	noteID, err := insertNote(ctx, tx, note)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return noteID, nil
}

// insertNote writes a note and its verse links inside tx.
func insertNote(ctx context.Context, tx *sql.Tx, note *Note) (int64, error) {
	// Postgres has no LastInsertId; the generated key comes back via RETURNING.
	var noteID int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO notes (owner_user_id, title, main_reference, content, folder, tags)
		VALUES ($1::uuid, $2, $3, $4, $5, $6::text[])
		RETURNING id`,
		note.OwnerUserID, note.Title, note.MainReference, note.Content,
		note.Folder, pqTextArray(note.Tags),
	).Scan(&noteID); err != nil {
		return 0, err
	}
	if err := replaceNoteVerses(ctx, tx, noteID, note.VerseIDs); err != nil {
		return 0, err
	}
	return noteID, nil
}

// UpdateNote returns sql.ErrNoRows when the note does not exist, or when
// userID is neither its owner nor one of its editors. Handlers translate that
// into a 404.
//
// note.Folder and note.Tags are ignored. folder and tags carry them instead,
// and nil leaves the stored value unchanged (an empty, non-nil tags clears it).
func UpdateNote(ctx context.Context, db *sql.DB, userID string, note *Note, folder *string, tags []string) error {
	if strings.TrimSpace(userID) == "" {
		return sql.ErrNoRows
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var folderArg, tagsArg any
	if folder != nil {
		folderArg = *folder
	}
	if tags != nil {
		tagsArg = pqTextArray(tags)
	}

	// updated_at is maintained by the notes_touch_updated_at trigger.
	result, err := tx.ExecContext(ctx, `
		UPDATE notes
		SET title = $1, main_reference = $2, content = $3,
			folder = coalesce($6::text, folder),
			tags = coalesce($7::text[], tags)
		WHERE id = $4 AND (
			owner_user_id = $5::uuid
			OR EXISTS (
				SELECT 1 FROM note_members m
				WHERE m.note_id = notes.id AND m.user_id = $5::uuid AND m.role = 'editor'
			)
		)`,
		note.Title, note.MainReference, note.Content, note.ID, userID, folderArg, tagsArg)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}

	if err := replaceNoteVerses(ctx, tx, note.ID, note.VerseIDs); err != nil {
		return err
	}
	return tx.Commit()
}

// MoveNotesToFolder sets the folder of the given notes, leaving everything
// else about them alone: unlike UpdateNote it never rewrites a note's
// content, so moving a note that someone is editing live cannot overwrite
// their work. Folders organize the owner's own list, so only the owner's
// notes move; ids of other notes are skipped. It returns how many moved.
func MoveNotesToFolder(ctx context.Context, db *sql.DB, ownerID string, noteIDs []int64, folder string) (int64, error) {
	if strings.TrimSpace(ownerID) == "" || len(noteIDs) == 0 {
		return 0, nil
	}
	result, err := db.ExecContext(ctx, `
		UPDATE notes SET folder = $1
		WHERE id = ANY($2::bigint[]) AND owner_user_id = $3::uuid AND folder IS DISTINCT FROM $1`,
		folder, pqInt64Array(noteIDs), ownerID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func DeleteNote(ctx context.Context, db *sql.DB, ownerID string, noteID int64) error {
	if strings.TrimSpace(ownerID) == "" {
		return sql.ErrNoRows
	}

	// note_verses rows are removed by the ON DELETE CASCADE on note_verses.note_id,
	// so a single scoped delete is enough.
	result, err := db.ExecContext(ctx, `
		DELETE FROM notes WHERE id = $1 AND owner_user_id = $2::uuid`, noteID, ownerID)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func getNoteVerseIDs(ctx context.Context, db noteExecutor, noteID int64) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT verse_id FROM note_verses WHERE note_id = $1 ORDER BY verse_id ASC`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	verseIDs := make([]string, 0)
	for rows.Next() {
		var verseID string
		if err := rows.Scan(&verseID); err != nil {
			return nil, err
		}
		verseIDs = append(verseIDs, verseID)
	}
	return verseIDs, rows.Err()
}

// getVerseIDsForNotes returns the verse ids of many notes in one query, keyed by
// note id. Notes with no verses are absent from the map.
func getVerseIDsForNotes(ctx context.Context, db noteExecutor, noteIDs []int64) (map[int64][]string, error) {
	result := map[int64][]string{}
	if len(noteIDs) == 0 {
		return result, nil
	}

	rows, err := db.QueryContext(ctx, `
		SELECT note_id, verse_id FROM note_verses
		WHERE note_id = ANY($1::bigint[])
		ORDER BY note_id, verse_id ASC`, pqInt64Array(noteIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var noteID int64
		var verseID string
		if err := rows.Scan(&noteID, &verseID); err != nil {
			return nil, err
		}
		result[noteID] = append(result[noteID], verseID)
	}
	return result, rows.Err()
}

// replaceNoteVerses resets a note's verse links to exactly verseIDs.
//
// Callers must have validated the references against the Bible database first
// (see ExpandVerseReferences) — note_verses.verse_id has no foreign key,
// because the verses table lives in a different database.
func replaceNoteVerses(ctx context.Context, db noteExecutor, noteID int64, verseIDs []string) error {
	if _, err := db.ExecContext(ctx, `DELETE FROM note_verses WHERE note_id = $1`, noteID); err != nil {
		return err
	}

	for _, verseID := range verseIDs {
		if strings.TrimSpace(verseID) == "" {
			continue
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO note_verses (note_id, verse_id)
			VALUES ($1, $2)
			ON CONFLICT (note_id, verse_id) DO NOTHING`, noteID, verseID); err != nil {
			return err
		}
	}
	return nil
}

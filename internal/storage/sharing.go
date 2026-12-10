package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

// ErrShareWithOwner is returned when an owner tries to share a note with
// themselves.
var ErrShareWithOwner = errors.New("the owner already has access")

// NoteMember is someone a note is shared with.
type NoteMember struct {
	UserID      string    `json:"user_id"`
	DisplayName string    `json:"display_name"`
	Email       string    `json:"email"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

// NoteInvite is an invitation to an email address that has no confirmed
// account yet.
type NoteInvite struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// ShareLink is a note's share link. Anyone signed in who opens it becomes a
// member with Role.
type ShareLink struct {
	Token     string    `json:"token"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// NormalizeEmail is how emails are compared and stored in note_invites.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ClaimInvites turns pending email invitations for userID's confirmed email
// into memberships. It is cheap when there is nothing to claim and runs before
// the notes list, so an invitee sees a shared note the first time they look.
//
// Only a confirmed email counts. Otherwise anyone could sign up with someone
// else's address, skip confirmation, and pick up that person's invitations.
func ClaimInvites(ctx context.Context, db *sql.DB, userID string) error {
	if strings.TrimSpace(userID) == "" {
		return nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		WITH me AS (
			SELECT id, lower(email) AS email FROM auth.users
			WHERE id = $1::uuid AND email IS NOT NULL AND email_confirmed_at IS NOT NULL
		), claimed AS (
			DELETE FROM note_invites i
			USING me
			WHERE i.email = me.email
			RETURNING i.note_id, i.role, i.invited_by
		)
		INSERT INTO note_members (note_id, user_id, role, added_by)
		SELECT c.note_id, $1::uuid, c.role, c.invited_by
		FROM claimed c
		JOIN notes n ON n.id = c.note_id
		WHERE n.owner_user_id <> $1::uuid
		ON CONFLICT (note_id, user_id) DO UPDATE
		SET role = `+strongerRoleSQL("note_members.role", "excluded.role"), userID); err != nil {
		return err
	}
	return tx.Commit()
}

// strongerRoleSQL is a SQL expression picking whichever of two member roles
// grants more. Shared access only ever widens on its own: narrowing someone is
// an explicit owner action.
func strongerRoleSQL(current, incoming string) string {
	return `CASE WHEN array_position(array['viewer','commenter','editor'], ` + incoming + `)
		> array_position(array['viewer','commenter','editor'], ` + current + `)
		THEN ` + incoming + ` ELSE ` + current + ` END`
}

// ShareByEmail gives the account with this confirmed email the role, or, when
// there is no such account yet, records an invitation it will claim on sign-in.
// Sharing again with someone already invited or a member sets their role.
// It reports whether an account was found.
func ShareByEmail(ctx context.Context, db *sql.DB, noteID int64, ownerID, email, role string) (bool, error) {
	email = NormalizeEmail(email)

	var userID string
	err := db.QueryRowContext(ctx, `
		SELECT id::text FROM auth.users
		WHERE lower(email) = $1 AND email_confirmed_at IS NOT NULL
		LIMIT 1`, email).Scan(&userID)
	if err != nil && err != sql.ErrNoRows {
		return false, err
	}

	if userID == "" {
		_, err := db.ExecContext(ctx, `
			INSERT INTO note_invites (note_id, email, role, invited_by)
			VALUES ($1, $2, $3, $4::uuid)
			ON CONFLICT (note_id, email) DO UPDATE SET role = excluded.role`,
			noteID, email, role, ownerID)
		return false, err
	}

	if userID == ownerID {
		return true, ErrShareWithOwner
	}

	_, err = db.ExecContext(ctx, `
		INSERT INTO note_members (note_id, user_id, role, added_by)
		VALUES ($1, $2::uuid, $3, $4::uuid)
		ON CONFLICT (note_id, user_id) DO UPDATE SET role = excluded.role`,
		noteID, userID, role, ownerID)
	return true, err
}

func ListNoteMembers(ctx context.Context, db *sql.DB, noteID int64) ([]NoteMember, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT m.user_id::text, coalesce(p.display_name, ''), coalesce(u.email, ''), m.role, m.created_at
		FROM note_members m
		LEFT JOIN profiles p ON p.id = m.user_id
		LEFT JOIN auth.users u ON u.id = m.user_id
		WHERE m.note_id = $1
		ORDER BY m.created_at ASC`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	members := make([]NoteMember, 0)
	for rows.Next() {
		var m NoteMember
		if err := rows.Scan(&m.UserID, &m.DisplayName, &m.Email, &m.Role, &m.CreatedAt); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

func ListNoteInvites(ctx context.Context, db *sql.DB, noteID int64) ([]NoteInvite, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, email, role, created_at FROM note_invites
		WHERE note_id = $1
		ORDER BY created_at ASC`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	invites := make([]NoteInvite, 0)
	for rows.Next() {
		var i NoteInvite
		if err := rows.Scan(&i.ID, &i.Email, &i.Role, &i.CreatedAt); err != nil {
			return nil, err
		}
		invites = append(invites, i)
	}
	return invites, rows.Err()
}

// UpdateMemberRole returns sql.ErrNoRows when userID is not a member.
func UpdateMemberRole(ctx context.Context, db *sql.DB, noteID int64, userID, role string) error {
	result, err := db.ExecContext(ctx, `
		UPDATE note_members SET role = $3 WHERE note_id = $1 AND user_id = $2::uuid`,
		noteID, userID, role)
	return requireAffected(result, err)
}

// RemoveMember returns sql.ErrNoRows when userID is not a member.
func RemoveMember(ctx context.Context, db *sql.DB, noteID int64, userID string) error {
	result, err := db.ExecContext(ctx, `
		DELETE FROM note_members WHERE note_id = $1 AND user_id = $2::uuid`, noteID, userID)
	return requireAffected(result, err)
}

// DeleteInvite returns sql.ErrNoRows when the invite is not on this note.
func DeleteInvite(ctx context.Context, db *sql.DB, noteID, inviteID int64) error {
	result, err := db.ExecContext(ctx, `
		DELETE FROM note_invites WHERE note_id = $1 AND id = $2`, noteID, inviteID)
	return requireAffected(result, err)
}

// GetShareLink returns nil when the note has no active link.
func GetShareLink(ctx context.Context, db *sql.DB, noteID int64) (*ShareLink, error) {
	var link ShareLink
	err := db.QueryRowContext(ctx, `
		SELECT token, role, created_at FROM note_share_links WHERE note_id = $1`, noteID,
	).Scan(&link.Token, &link.Role, &link.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &link, nil
}

// SetShareLink creates the note's link, or changes the role of the existing
// one. With regenerate, the existing link stops working and a new token is
// issued; people who already joined through the old one stay members.
func SetShareLink(ctx context.Context, db *sql.DB, noteID int64, createdBy, role string, regenerate bool) (*ShareLink, error) {
	token, err := newShareToken()
	if err != nil {
		return nil, err
	}

	tokenUpdate := "note_share_links.token"
	if regenerate {
		tokenUpdate = "excluded.token"
	}

	var link ShareLink
	err = db.QueryRowContext(ctx, `
		INSERT INTO note_share_links (note_id, token, role, created_by)
		VALUES ($1, $2, $3, $4::uuid)
		ON CONFLICT (note_id) DO UPDATE
		SET role = excluded.role, token = `+tokenUpdate+`
		RETURNING token, role, created_at`,
		noteID, token, role, createdBy,
	).Scan(&link.Token, &link.Role, &link.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &link, nil
}

// DeleteShareLink turns link sharing off. Members who joined through it stay.
func DeleteShareLink(ctx context.Context, db *sql.DB, noteID int64) error {
	_, err := db.ExecContext(ctx, `DELETE FROM note_share_links WHERE note_id = $1`, noteID)
	return err
}

// JoinByShareToken makes userID a member of the token's note with the link's
// role, keeping any stronger role they already hold. It returns the note id and
// the caller's resulting role, or sql.ErrNoRows for an unknown token.
func JoinByShareToken(ctx context.Context, db *sql.DB, token, userID string) (int64, string, error) {
	var noteID int64
	var linkRole, ownerID string
	err := db.QueryRowContext(ctx, `
		SELECT l.note_id, l.role, n.owner_user_id::text
		FROM note_share_links l JOIN notes n ON n.id = l.note_id
		WHERE l.token = $1`, token).Scan(&noteID, &linkRole, &ownerID)
	if err != nil {
		return 0, "", err
	}

	if ownerID == userID {
		return noteID, RoleOwner, nil
	}

	var role string
	err = db.QueryRowContext(ctx, `
		INSERT INTO note_members (note_id, user_id, role)
		VALUES ($1, $2::uuid, $3)
		ON CONFLICT (note_id, user_id) DO UPDATE
		SET role = `+strongerRoleSQL("note_members.role", "excluded.role")+`
		RETURNING role`, noteID, userID, linkRole).Scan(&role)
	if err != nil {
		return 0, "", err
	}
	return noteID, role, nil
}

func newShareToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func requireAffected(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

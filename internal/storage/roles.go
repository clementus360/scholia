package storage

import (
	"context"
	"database/sql"
	"strings"
)

// Roles a caller can hold on a note, weakest first. The owner is
// notes.owner_user_id; the others are rows in note_members.
const (
	RoleViewer    = "viewer"
	RoleCommenter = "commenter"
	RoleEditor    = "editor"
	RoleOwner     = "owner"
)

var roleRank = map[string]int{
	RoleViewer:    1,
	RoleCommenter: 2,
	RoleEditor:    3,
	RoleOwner:     4,
}

// RoleAtLeast reports whether role grants everything min does. An empty or
// unknown role grants nothing.
func RoleAtLeast(role, min string) bool {
	have, ok := roleRank[role]
	return ok && have >= roleRank[min]
}

// IsShareableRole reports whether role can be given to someone else. Ownership
// cannot be shared.
func IsShareableRole(role string) bool {
	return role == RoleViewer || role == RoleCommenter || role == RoleEditor
}

// NoteRole returns the caller's role on a note, or "" when the note does not
// exist or they have no access. migrations/0004 has the same logic as the SQL
// function public.note_role, for the Realtime policies; keep them in step.
func NoteRole(ctx context.Context, db *sql.DB, userID string, noteID int64) (string, error) {
	if strings.TrimSpace(userID) == "" {
		return "", nil
	}

	var role sql.NullString
	err := db.QueryRowContext(ctx, `
		SELECT CASE
			WHEN n.owner_user_id = $2::uuid THEN 'owner'
			ELSE (SELECT m.role FROM note_members m WHERE m.note_id = n.id AND m.user_id = $2::uuid)
		END
		FROM notes n
		WHERE n.id = $1`, noteID, userID).Scan(&role)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return role.String, nil
}

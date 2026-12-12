package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"net/mail"
	"strconv"
	"strings"

	"github.com/clementus360/scholia/internal/auth"
	httputil "github.com/clementus360/scholia/internal/http"
	"github.com/clementus360/scholia/internal/storage"
	"github.com/go-chi/chi/v5"
)

// Sharing, comments and the collaborative document all hang off a note and are
// gated by the caller's role on it. They live on NotesHandler because they
// share its stores and its "404 for no access" convention.

const (
	maxCommentLength = 10_000
	maxQuoteLength   = 500
	maxBlockIDLength = 64

	// A Yjs snapshot of a long study note is tens of kilobytes. This bounds a
	// single request, not the document.
	maxDocBodyBytes = 8 << 20
	// The most rows one compaction may name.
	maxCompactIDs = 5000
)

// noteAccess resolves the note in the URL and the caller's role on it, and
// writes the error response itself when the caller lacks min. A note the
// caller cannot see at all is a 404, the same as one that does not exist; a
// note they can see but not change in this way is a 403.
func (h *NotesHandler) noteAccess(w http.ResponseWriter, r *http.Request, min string) (auth.Principal, int64, string, bool) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return principal, 0, "", false
	}

	noteID, err := strconv.ParseInt(chi.URLParam(r, "note_id"), 10, 64)
	if err != nil {
		httputil.Error(w, "Invalid note ID", http.StatusBadRequest)
		return principal, 0, "", false
	}

	role, err := storage.NoteRole(r.Context(), h.stores.Users, principal.UserID, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return principal, 0, "", false
	}
	if role == "" {
		httputil.Error(w, "Note not found", http.StatusNotFound)
		return principal, 0, "", false
	}
	if !storage.RoleAtLeast(role, min) {
		httputil.Error(w, "You do not have permission to do that on this note", http.StatusForbidden)
		return principal, 0, "", false
	}
	return principal, noteID, role, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			httputil.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return false
		}
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return false
	}
	return true
}

/* -------------------------------------------------------------------------- */
/* Sharing                                                                    */
/* -------------------------------------------------------------------------- */

type sharingState struct {
	Members     []storage.NoteMember     `json:"members"`
	Invites     []storage.NoteInvite     `json:"invites"`
	Link        *storage.ShareLink       `json:"link"`
	Publication *storage.NotePublication `json:"publication"`
}

func (h *NotesHandler) sharingState(r *http.Request, noteID int64) (*sharingState, error) {
	members, err := storage.ListNoteMembers(r.Context(), h.stores.Users, noteID)
	if err != nil {
		return nil, err
	}
	invites, err := storage.ListNoteInvites(r.Context(), h.stores.Users, noteID)
	if err != nil {
		return nil, err
	}
	link, err := storage.GetShareLink(r.Context(), h.stores.Users, noteID)
	if err != nil {
		return nil, err
	}
	publication, err := storage.GetPublication(r.Context(), h.stores.Users, noteID)
	if err != nil {
		return nil, err
	}
	return &sharingState{Members: members, Invites: invites, Link: link, Publication: publication}, nil
}

func (h *NotesHandler) writeSharingState(w http.ResponseWriter, r *http.Request, noteID int64, status int) {
	state, err := h.sharingState(r, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, state, status)
}

// GetSharing lists who a note is shared with. Owner only: it exposes members'
// email addresses.
func (h *NotesHandler) GetSharing(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}
	h.writeSharingState(w, r, noteID, http.StatusOK)
}

// ShareByEmail adds a member, or invites an email with no account yet.
func (h *NotesHandler) ShareByEmail(w http.ResponseWriter, r *http.Request) {
	principal, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}

	var input struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if !decodeJSON(w, r, 1<<16, &input) {
		return
	}

	email := storage.NormalizeEmail(input.Email)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
		httputil.Error(w, "Enter a valid email address", http.StatusBadRequest)
		return
	}
	if !storage.IsShareableRole(input.Role) {
		httputil.Error(w, "Role must be viewer, commenter or editor", http.StatusBadRequest)
		return
	}

	if _, err := storage.ShareByEmail(r.Context(), h.stores.Users, noteID, principal.UserID, email, input.Role); err != nil {
		if errors.Is(err, storage.ErrShareWithOwner) {
			httputil.Error(w, "You already own this note", http.StatusBadRequest)
			return
		}
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	h.writeSharingState(w, r, noteID, http.StatusOK)
}

func (h *NotesHandler) UpdateMember(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}

	var input struct {
		Role string `json:"role"`
	}
	if !decodeJSON(w, r, 1<<12, &input) {
		return
	}
	if !storage.IsShareableRole(input.Role) {
		httputil.Error(w, "Role must be viewer, commenter or editor", http.StatusBadRequest)
		return
	}

	target := chi.URLParam(r, "user_id")
	if !isUUID(target) {
		httputil.Error(w, "Member not found", http.StatusNotFound)
		return
	}

	err := storage.UpdateMemberRole(r.Context(), h.stores.Users, noteID, target, input.Role)
	if !h.handleMutationError(w, err, "Member not found") {
		return
	}
	h.writeSharingState(w, r, noteID, http.StatusOK)
}

// RemoveMember lets the owner remove anyone, and lets a member remove
// themselves ("me"), which is how someone leaves a shared note.
func (h *NotesHandler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	principal, noteID, role, ok := h.noteAccess(w, r, storage.RoleViewer)
	if !ok {
		return
	}

	target := chi.URLParam(r, "user_id")
	if target == "me" {
		target = principal.UserID
	}
	if !isUUID(target) {
		httputil.Error(w, "Member not found", http.StatusNotFound)
		return
	}
	if role == storage.RoleOwner && target == principal.UserID {
		httputil.Error(w, "The owner cannot leave their own note; delete it instead", http.StatusBadRequest)
		return
	}
	if role != storage.RoleOwner && target != principal.UserID {
		httputil.Error(w, "Only the owner can remove other people", http.StatusForbidden)
		return
	}

	err := storage.RemoveMember(r.Context(), h.stores.Users, noteID, target)
	if !h.handleMutationError(w, err, "Member not found") {
		return
	}
	if role != storage.RoleOwner {
		httputil.Success(w, map[string]any{"left": true, "note_id": noteID}, http.StatusOK)
		return
	}
	h.writeSharingState(w, r, noteID, http.StatusOK)
}

func (h *NotesHandler) DeleteInvite(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}

	inviteID, err := strconv.ParseInt(chi.URLParam(r, "invite_id"), 10, 64)
	if err != nil {
		httputil.Error(w, "Invalid invite ID", http.StatusBadRequest)
		return
	}

	err = storage.DeleteInvite(r.Context(), h.stores.Users, noteID, inviteID)
	if !h.handleMutationError(w, err, "Invite not found") {
		return
	}
	h.writeSharingState(w, r, noteID, http.StatusOK)
}

// SetShareLink turns the link on, changes its role, or (regenerate) replaces it
// with a new one so the old URL stops working.
func (h *NotesHandler) SetShareLink(w http.ResponseWriter, r *http.Request) {
	principal, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}

	var input struct {
		Role       string `json:"role"`
		Regenerate bool   `json:"regenerate"`
	}
	if !decodeJSON(w, r, 1<<12, &input) {
		return
	}
	if !storage.IsShareableRole(input.Role) {
		httputil.Error(w, "Role must be viewer, commenter or editor", http.StatusBadRequest)
		return
	}

	if _, err := storage.SetShareLink(r.Context(), h.stores.Users, noteID, principal.UserID, input.Role, input.Regenerate); err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	h.writeSharingState(w, r, noteID, http.StatusOK)
}

func (h *NotesHandler) DeleteShareLink(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}
	if err := storage.DeleteShareLink(r.Context(), h.stores.Users, noteID); err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	h.writeSharingState(w, r, noteID, http.StatusOK)
}

// JoinShareLink is what opening a share link does: it makes the signed-in
// caller a member and returns the note.
func (h *NotesHandler) JoinShareLink(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if token == "" || len(token) > 128 {
		httputil.Error(w, "This share link is not valid", http.StatusNotFound)
		return
	}

	noteID, _, err := storage.JoinByShareToken(r.Context(), h.stores.Users, token, principal.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httputil.Error(w, "This share link is no longer active", http.StatusNotFound)
			return
		}
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	note, err := storage.GetNoteByID(r.Context(), h.stores.Users, principal.UserID, noteID)
	if err != nil || note == nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, note, http.StatusOK)
}

/* -------------------------------------------------------------------------- */
/* Publishing                                                                 */
/* -------------------------------------------------------------------------- */

// PublishNote gives the note a public, read-only link, or returns the one it
// already has. Owner only: it exposes the note to anyone, signed in or not.
func (h *NotesHandler) PublishNote(w http.ResponseWriter, r *http.Request) {
	principal, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}

	publication, err := storage.PublishNote(r.Context(), h.stores.Users, noteID, principal.UserID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, publication, http.StatusOK)
}

func (h *NotesHandler) UnpublishNote(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleOwner)
	if !ok {
		return
	}
	if err := storage.UnpublishNote(r.Context(), h.stores.Users, noteID); err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, map[string]any{"published": false}, http.StatusOK)
}

// GetPublicNote serves a published note to anyone holding its token. It needs
// no sign-in and returns only what the note's page shows: never the owner's id
// or email, and nothing about who else can see it.
func (h *NotesHandler) GetPublicNote(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	if token == "" || len(token) > 128 {
		httputil.Error(w, "Note not found", http.StatusNotFound)
		return
	}

	note, err := storage.GetPublishedNote(r.Context(), h.stores.Users, token)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if note == nil {
		httputil.Error(w, "Note not found", http.StatusNotFound)
		return
	}

	// Short and public: a reader sees an edit within a minute, and a burst of
	// traffic on a shared link is mostly absorbed by caches in front of us.
	w.Header().Set("Cache-Control", "public, max-age=60")
	httputil.Success(w, note, http.StatusOK)
}

/* -------------------------------------------------------------------------- */
/* Comments                                                                   */
/* -------------------------------------------------------------------------- */

// ListComments is open to anyone who can see the note.
func (h *NotesHandler) ListComments(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleViewer)
	if !ok {
		return
	}

	comments, err := storage.ListComments(r.Context(), h.stores.Users, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, comments, http.StatusOK)
}

func (h *NotesHandler) CreateComment(w http.ResponseWriter, r *http.Request) {
	principal, noteID, _, ok := h.noteAccess(w, r, storage.RoleCommenter)
	if !ok {
		return
	}

	var input struct {
		BlockID  string `json:"block_id"`
		ParentID *int64 `json:"parent_id"`
		Body     string `json:"body"`
		Quote    string `json:"quote"`
	}
	if !decodeJSON(w, r, 1<<16, &input) {
		return
	}

	body := strings.TrimSpace(input.Body)
	if body == "" || len(body) > maxCommentLength {
		httputil.Error(w, "A comment must be between 1 and 10000 characters", http.StatusBadRequest)
		return
	}
	blockID := strings.TrimSpace(input.BlockID)
	if input.ParentID == nil && (blockID == "" || len(blockID) > maxBlockIDLength) {
		httputil.Error(w, "A comment needs the block it is on", http.StatusBadRequest)
		return
	}

	commentID, err := storage.CreateComment(r.Context(), h.stores.Users, &storage.NoteComment{
		NoteID:       noteID,
		BlockID:      blockID,
		ParentID:     input.ParentID,
		AuthorUserID: principal.UserID,
		Body:         body,
		Quote:        truncateRunes(strings.TrimSpace(input.Quote), maxQuoteLength),
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httputil.Error(w, "The comment being replied to no longer exists", http.StatusNotFound)
			return
		}
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	h.writeComment(w, r, noteID, commentID, http.StatusCreated)
}

// UpdateComment edits a comment's text (its author only) or resolves and
// reopens a thread (anyone who can comment).
func (h *NotesHandler) UpdateComment(w http.ResponseWriter, r *http.Request) {
	principal, noteID, _, ok := h.noteAccess(w, r, storage.RoleCommenter)
	if !ok {
		return
	}

	comment, ok := h.commentInURL(w, r, noteID)
	if !ok {
		return
	}

	var input struct {
		Body     *string `json:"body"`
		Resolved *bool   `json:"resolved"`
	}
	if !decodeJSON(w, r, 1<<16, &input) {
		return
	}

	if input.Body != nil {
		if comment.AuthorUserID != principal.UserID {
			httputil.Error(w, "Only the author can edit a comment", http.StatusForbidden)
			return
		}
		body := strings.TrimSpace(*input.Body)
		if body == "" || len(body) > maxCommentLength {
			httputil.Error(w, "A comment must be between 1 and 10000 characters", http.StatusBadRequest)
			return
		}
		if err := storage.UpdateCommentBody(r.Context(), h.stores.Users, noteID, comment.ID, body); !h.handleMutationError(w, err, "Comment not found") {
			return
		}
	}

	if input.Resolved != nil {
		if comment.ParentID != nil {
			httputil.Error(w, "Only a thread's first comment can be resolved", http.StatusBadRequest)
			return
		}
		if err := storage.SetCommentResolved(r.Context(), h.stores.Users, noteID, comment.ID, principal.UserID, *input.Resolved); !h.handleMutationError(w, err, "Comment not found") {
			return
		}
	}

	h.writeComment(w, r, noteID, comment.ID, http.StatusOK)
}

// DeleteComment is allowed to the comment's author and the note's owner.
func (h *NotesHandler) DeleteComment(w http.ResponseWriter, r *http.Request) {
	principal, noteID, role, ok := h.noteAccess(w, r, storage.RoleViewer)
	if !ok {
		return
	}

	comment, ok := h.commentInURL(w, r, noteID)
	if !ok {
		return
	}
	if comment.AuthorUserID != principal.UserID && role != storage.RoleOwner {
		httputil.Error(w, "Only the author or the note's owner can delete a comment", http.StatusForbidden)
		return
	}

	err := storage.DeleteComment(r.Context(), h.stores.Users, noteID, comment.ID)
	if !h.handleMutationError(w, err, "Comment not found") {
		return
	}
	httputil.Success(w, map[string]any{"deleted": true, "comment_id": comment.ID}, http.StatusOK)
}

func (h *NotesHandler) commentInURL(w http.ResponseWriter, r *http.Request, noteID int64) (*storage.NoteComment, bool) {
	commentID, err := strconv.ParseInt(chi.URLParam(r, "comment_id"), 10, 64)
	if err != nil {
		httputil.Error(w, "Invalid comment ID", http.StatusBadRequest)
		return nil, false
	}
	comment, err := storage.GetComment(r.Context(), h.stores.Users, noteID, commentID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return nil, false
	}
	if comment == nil {
		httputil.Error(w, "Comment not found", http.StatusNotFound)
		return nil, false
	}
	return comment, true
}

func (h *NotesHandler) writeComment(w http.ResponseWriter, r *http.Request, noteID, commentID int64, status int) {
	comment, err := storage.GetComment(r.Context(), h.stores.Users, noteID, commentID)
	if err != nil || comment == nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, comment, status)
}

/* -------------------------------------------------------------------------- */
/* Collaborative document                                                     */
/* -------------------------------------------------------------------------- */

// GetDoc returns the note's Yjs update log. Anyone who can see the note may
// read it; the live channel carries edits made after this.
func (h *NotesHandler) GetDoc(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleViewer)
	if !ok {
		return
	}
	h.writeDoc(w, r, noteID, nil)
}

func (h *NotesHandler) writeDoc(w http.ResponseWriter, r *http.Request, noteID int64, extra map[string]any) {
	updates, err := storage.ListDocUpdates(r.Context(), h.stores.Users, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	data := map[string]any{"updates": updates}
	maps.Copy(data, extra)
	httputil.Success(w, data, http.StatusOK)
}

// AppendDocUpdate stores one batch of edits.
func (h *NotesHandler) AppendDocUpdate(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleEditor)
	if !ok {
		return
	}

	var input struct {
		Data []byte `json:"data"`
	}
	if !decodeJSON(w, r, maxDocBodyBytes, &input) {
		return
	}
	if len(input.Data) == 0 {
		httputil.Error(w, "Empty update", http.StatusBadRequest)
		return
	}

	id, err := storage.AppendDocUpdate(r.Context(), h.stores.Users, noteID, input.Data)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, map[string]any{"id": id}, http.StatusCreated)
}

// SeedDoc creates the document from the client's conversion of the note's
// HTML, unless another client got there first. Either way it answers with the
// log as stored, which the caller should load instead of its own seed.
func (h *NotesHandler) SeedDoc(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleEditor)
	if !ok {
		return
	}

	var input struct {
		Data []byte `json:"data"`
	}
	if !decodeJSON(w, r, maxDocBodyBytes, &input) {
		return
	}
	if len(input.Data) == 0 {
		httputil.Error(w, "Empty document", http.StatusBadRequest)
		return
	}

	seeded, err := storage.SeedDoc(r.Context(), h.stores.Users, noteID, input.Data)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	h.writeDoc(w, r, noteID, map[string]any{"seeded": seeded})
}

// CompactDoc replaces the named updates with a snapshot that merges them.
func (h *NotesHandler) CompactDoc(w http.ResponseWriter, r *http.Request) {
	_, noteID, _, ok := h.noteAccess(w, r, storage.RoleEditor)
	if !ok {
		return
	}

	var input struct {
		Data      []byte  `json:"data"`
		MergedIDs []int64 `json:"merged_ids"`
	}
	if !decodeJSON(w, r, maxDocBodyBytes, &input) {
		return
	}
	if len(input.Data) == 0 || len(input.MergedIDs) == 0 || len(input.MergedIDs) > maxCompactIDs {
		httputil.Error(w, "A compaction needs a snapshot and the updates it merges", http.StatusBadRequest)
		return
	}

	id, err := storage.CompactDoc(r.Context(), h.stores.Users, noteID, input.Data, input.MergedIDs)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, map[string]any{"id": id}, http.StatusOK)
}

/* -------------------------------------------------------------------------- */

// handleMutationError writes the response for a failed single-row change and
// reports whether the caller should continue.
func (h *NotesHandler) handleMutationError(w http.ResponseWriter, err error, notFound string) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, sql.ErrNoRows) {
		httputil.Error(w, notFound, http.StatusNotFound)
		return false
	}
	log.Printf("notes: %v", err)
	httputil.Error(w, "Database error", http.StatusInternalServerError)
	return false
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

// isUUID checks the canonical 8-4-4-4-12 form, so a malformed id in the URL is
// a 404 rather than a Postgres cast error.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}

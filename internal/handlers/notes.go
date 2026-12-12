package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/clementus360/scholia/internal/auth"
	httputil "github.com/clementus360/scholia/internal/http"
	"github.com/clementus360/scholia/internal/storage"
	"github.com/go-chi/chi/v5"
)

// NotesHandler is the one handler that spans both databases: notes are stored
// in Postgres, but the verse references attached to them are validated against
// the read-only Bible corpus.
type NotesHandler struct {
	stores *storage.Stores
}

func NewNotesHandler(stores *storage.Stores) *NotesHandler {
	return &NotesHandler{stores: stores}
}

// noteInput is the body of POST /notes and PUT /notes/{id}. Folder and Tags
// are pointers so PUT can tell "leave unchanged" (absent or null) from "clear"
// ("" or []).
type noteInput struct {
	Title         string    `json:"title"`
	MainReference string    `json:"main_reference"`
	Content       string    `json:"content"`
	VerseIDs      []string  `json:"verse_ids"`
	Folder        *string   `json:"folder"`
	Tags          *[]string `json:"tags"`
}

const (
	maxFolderLength = 80
	maxTags         = 20
	maxTagLength    = 40
)

// normalizeFolder trims a folder name. "" means no folder. Lengths are in
// characters, not bytes, so a non-Latin name gets the same allowance.
func normalizeFolder(folder string) (string, error) {
	folder = strings.TrimSpace(folder)
	if utf8.RuneCountInString(folder) > maxFolderLength {
		return "", fmt.Errorf("Folder must be at most %d characters", maxFolderLength)
	}
	return folder, nil
}

// normalizeTags trims and lower-cases tags, drops empty ones and duplicates,
// and keeps the first-seen order. It never returns nil, so the result always
// means "set the tags to exactly this".
func normalizeTags(tags []string) ([]string, error) {
	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || slices.Contains(result, tag) {
			continue
		}
		if utf8.RuneCountInString(tag) > maxTagLength {
			return nil, fmt.Errorf("Tags must be at most %d characters", maxTagLength)
		}
		result = append(result, tag)
	}
	if len(result) > maxTags {
		return nil, fmt.Errorf("A note can have at most %d tags", maxTags)
	}
	return result, nil
}

// organization validates the folder and tags in input. A nil result means the
// field was not sent. It writes the error response itself and reports whether
// the caller should continue.
func (input noteInput) organization(w http.ResponseWriter) (*string, []string, bool) {
	var folder *string
	if input.Folder != nil {
		normalized, err := normalizeFolder(*input.Folder)
		if err != nil {
			httputil.Error(w, err.Error(), http.StatusBadRequest)
			return nil, nil, false
		}
		folder = &normalized
	}

	var tags []string
	if input.Tags != nil {
		normalized, err := normalizeTags(*input.Tags)
		if err != nil {
			httputil.Error(w, err.Error(), http.StatusBadRequest)
			return nil, nil, false
		}
		tags = normalized
	}
	return folder, tags, true
}

func (h *NotesHandler) ListNotes(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	pagination, err := httputil.ParsePagination(r, 50, 500)
	if err != nil {
		httputil.Error(w, "Invalid pagination parameters", http.StatusBadRequest)
		return
	}

	// Pending email invitations become memberships here, so a note shared with
	// someone before they had an account shows up the first time they look.
	// A failure only delays that, so it does not fail the list.
	if err := storage.ClaimInvites(r.Context(), h.stores.Users, principal.UserID); err != nil {
		log.Printf("notes: claiming invites: %v", err)
	}

	notes, err := storage.ListNotes(r.Context(), h.stores.Users, principal.UserID, pagination.Limit, pagination.Offset)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, notes, http.StatusOK, httputil.PaginationMeta(pagination, len(notes)))
}

func (h *NotesHandler) GetNote(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	noteID, err := strconv.ParseInt(chi.URLParam(r, "note_id"), 10, 64)
	if err != nil {
		httputil.Error(w, "Invalid note ID", http.StatusBadRequest)
		return
	}

	note, err := storage.GetNoteByID(r.Context(), h.stores.Users, principal.UserID, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if note == nil {
		httputil.Error(w, "Note not found", http.StatusNotFound)
		return
	}
	httputil.Success(w, note, http.StatusOK)
}

func (h *NotesHandler) CreateNote(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	var input noteInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}

	folder, tags, ok := input.organization(w)
	if !ok {
		return
	}

	verseIDs, ok := h.resolveVerseIDs(w, input.VerseIDs)
	if !ok {
		return
	}

	note := &storage.Note{
		OwnerUserID:   principal.UserID,
		Title:         input.Title,
		MainReference: input.MainReference,
		Content:       input.Content,
		Tags:          tags,
		VerseIDs:      verseIDs,
	}
	if folder != nil {
		note.Folder = *folder
	}

	noteID, err := storage.CreateNote(r.Context(), h.stores.Users, note)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	created, err := storage.GetNoteByID(r.Context(), h.stores.Users, principal.UserID, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, created, http.StatusCreated)
}

// CreateStarterNote creates the note a new account opens on (the welcome
// note), but only while the caller has no notes at all. It answers
// {"created": false, "note": null} otherwise, so calling it twice, from two
// tabs or after a retry, never makes a second note.
func (h *NotesHandler) CreateStarterNote(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	var input noteInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	folder, tags, ok := input.organization(w)
	if !ok {
		return
	}
	verseIDs, ok := h.resolveVerseIDs(w, input.VerseIDs)
	if !ok {
		return
	}
	note := &storage.Note{
		OwnerUserID:   principal.UserID,
		Title:         input.Title,
		MainReference: input.MainReference,
		Content:       input.Content,
		Tags:          tags,
		VerseIDs:      verseIDs,
	}
	if folder != nil {
		note.Folder = *folder
	}

	noteID, created, err := storage.CreateStarterNote(r.Context(), h.stores.Users, note)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if !created {
		httputil.Success(w, map[string]any{"created": false, "note": nil}, http.StatusOK)
		return
	}
	saved, err := storage.GetNoteByID(r.Context(), h.stores.Users, principal.UserID, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, map[string]any{"created": true, "note": saved}, http.StatusCreated)
}

func (h *NotesHandler) UpdateNote(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	noteID, err := strconv.ParseInt(chi.URLParam(r, "note_id"), 10, 64)
	if err != nil {
		httputil.Error(w, "Invalid note ID", http.StatusBadRequest)
		return
	}

	var input noteInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}

	folder, tags, ok := input.organization(w)
	if !ok {
		return
	}

	verseIDs, ok := h.resolveVerseIDs(w, input.VerseIDs)
	if !ok {
		return
	}

	// Folder and tags follow the same rule as the rest of the note: the owner
	// and editors may change them.
	err = storage.UpdateNote(r.Context(), h.stores.Users, principal.UserID, &storage.Note{
		ID:            noteID,
		OwnerUserID:   principal.UserID,
		Title:         input.Title,
		MainReference: input.MainReference,
		Content:       input.Content,
		VerseIDs:      verseIDs,
	}, folder, tags)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httputil.Error(w, "Note not found", http.StatusNotFound)
			return
		}
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	note, err := storage.GetNoteByID(r.Context(), h.stores.Users, principal.UserID, noteID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, note, http.StatusOK)
}

// maxMovedNotes bounds one move request; a folder rename sends every note in
// the folder at once.
const maxMovedNotes = 1000

// moveInput is the body of POST /notes/move.
type moveInput struct {
	NoteIDs []int64 `json:"note_ids"`
	Folder  *string `json:"folder"`
}

// validate returns the de-duplicated ids and the normalized folder ("" for
// none), or a message for a 400.
func (input moveInput) validate() ([]int64, string, string) {
	if input.Folder == nil {
		return nil, "", "folder is required (\"\" for no folder)"
	}
	folder, err := normalizeFolder(*input.Folder)
	if err != nil {
		return nil, "", err.Error()
	}
	if len(input.NoteIDs) == 0 {
		return nil, "", "note_ids must not be empty"
	}
	if len(input.NoteIDs) > maxMovedNotes {
		return nil, "", fmt.Sprintf("At most %d notes can be moved at once", maxMovedNotes)
	}
	seen := make(map[int64]bool, len(input.NoteIDs))
	ids := make([]int64, 0, len(input.NoteIDs))
	for _, id := range input.NoteIDs {
		if id <= 0 {
			return nil, "", "note_ids must be positive"
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, folder, ""
}

// MoveNotes puts notes into a folder ("" takes them out of any folder). It
// changes nothing else, so it is safe on notes open elsewhere. Renaming or
// removing a folder is a move of every note in it.
func (h *NotesHandler) MoveNotes(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	var input moveInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	ids, folder, problem := input.validate()
	if problem != "" {
		httputil.Error(w, problem, http.StatusBadRequest)
		return
	}

	moved, err := storage.MoveNotesToFolder(r.Context(), h.stores.Users, principal.UserID, ids, folder)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, map[string]any{"folder": folder, "moved": moved}, http.StatusOK)
}

func (h *NotesHandler) DeleteNote(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}

	noteID, err := strconv.ParseInt(chi.URLParam(r, "note_id"), 10, 64)
	if err != nil {
		httputil.Error(w, "Invalid note ID", http.StatusBadRequest)
		return
	}

	if err := storage.DeleteNote(r.Context(), h.stores.Users, principal.UserID, noteID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httputil.Error(w, "Note not found", http.StatusNotFound)
			return
		}
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	httputil.Success(w, map[string]any{"deleted": true, "note_id": noteID}, http.StatusOK)
}

// resolveVerseIDs expands user-supplied references (which may be ranges like
// "John 3:16-18") into concrete OSIS verse IDs, against the Bible database.
//
// This is the substitute for the foreign key that note_verses used to have on
// verses.id. That constraint disappeared when the two datasets moved into
// separate databases, so validation has to happen here instead — otherwise a
// note could reference a verse that does not exist.
//
// It writes the error response itself and reports whether the caller should
// continue.
func (h *NotesHandler) resolveVerseIDs(w http.ResponseWriter, references []string) ([]string, bool) {
	verseIDs, unresolved, err := storage.ExpandVerseReferences(h.stores.Bible, references)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return nil, false
	}
	if len(unresolved) > 0 {
		httputil.Error(w, fmt.Sprintf("Unresolved verse reference(s): %s", unresolved[0]), http.StatusBadRequest)
		return nil, false
	}
	return verseIDs, true
}

package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/clementus360/scholia/internal/auth"
	httputil "github.com/clementus360/scholia/internal/http"
	"github.com/clementus360/scholia/internal/storage"
	"github.com/go-chi/chi/v5"
)

type AuthHandler struct {
	users *sql.DB

	// manager is needed so a revoked key can be evicted from the
	// authentication cache immediately rather than lingering until its entry
	// expires.
	manager *auth.Manager
}

func NewAuthHandler(users *sql.DB, manager *auth.Manager) *AuthHandler {
	return &AuthHandler{users: users, manager: manager}
}

// Me reports who the caller is. Unauthenticated requests get a 200 with
// authenticated:false rather than a 401, so the frontend can use it to decide
// what to render without treating a signed-out visitor as an error.
//
// Sign-up, sign-in, OAuth and sign-out are handled entirely by Supabase on the
// client. This API never sees a password; it only validates the resulting
// session.
func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		httputil.Success(w, map[string]any{"authenticated": false}, http.StatusOK)
		return
	}
	httputil.Success(w, principal, http.StatusOK)
}

type createAPIKeyInput struct {
	Label  string   `json:"label"`
	Scopes []string `json:"scopes"`
}

// CreateAPIKey mints a long-lived key for scripts and integrations that cannot
// perform Supabase's refresh-token cycle.
//
// The plaintext token is in the response and nowhere else — only its hash is
// stored, so it cannot be shown again.
func (h *AuthHandler) CreateAPIKey(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.sessionPrincipal(w, r)
	if !ok {
		return
	}

	var input createAPIKeyInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil && !errors.Is(err, io.EOF) {
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}

	key, err := auth.CreateAPIKey(r.Context(), h.users, principal.UserID, input.Label, input.Scopes)
	if err != nil {
		httputil.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	httputil.Success(w, key, http.StatusCreated)
}

func (h *AuthHandler) ListAPIKeys(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.sessionPrincipal(w, r)
	if !ok {
		return
	}

	keys, err := auth.ListAPIKeys(r.Context(), h.users, principal.UserID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, keys, http.StatusOK)
}

func (h *AuthHandler) RevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.sessionPrincipal(w, r)
	if !ok {
		return
	}

	tokenHash, err := auth.RevokeAPIKey(r.Context(), h.users, principal.UserID, chi.URLParam(r, "key_id"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httputil.Error(w, "API key not found", http.StatusNotFound)
			return
		}
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	// Evict now so the key stops working on this instance immediately.
	h.manager.InvalidateAPIKey(tokenHash)

	httputil.Success(w, map[string]any{"revoked": true}, http.StatusOK)
}

// sessionPrincipal requires a Supabase session specifically, not an API key.
//
// Key management is deliberately closed to API keys: a leaked key that could
// mint further keys would survive its own revocation, since the attacker would
// already hold a second credential the owner never saw.
func (h *AuthHandler) sessionPrincipal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return auth.Principal{}, false
	}
	if principal.Authentication != "supabase-jwt" {
		httputil.Error(w, "API keys cannot manage API keys; sign in with a session", http.StatusForbidden)
		return auth.Principal{}, false
	}
	return principal, true
}

const maxDisplayNameLength = 80

// normalizeDisplayName trims a name and collapses its whitespace. It must
// leave something: an empty name would show as nothing on comments and
// sharing lists.
func normalizeDisplayName(raw string) (string, error) {
	name := strings.Join(strings.Fields(raw), " ")
	if name == "" {
		return "", errors.New("Name must not be empty")
	}
	if utf8.RuneCountInString(name) > maxDisplayNameLength {
		return "", fmt.Errorf("Name must be at most %d characters", maxDisplayNameLength)
	}
	return name, nil
}

// GetProfile returns the caller's profile: the name others see.
func (h *AuthHandler) GetProfile(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok || principal.UserID == "" {
		httputil.Error(w, "Missing or invalid credentials", http.StatusUnauthorized)
		return
	}
	profile, err := storage.GetProfile(r.Context(), h.users, principal.UserID)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if profile.DisplayName == "" {
		profile.DisplayName = principal.DisplayName
	}
	httputil.Success(w, map[string]any{
		"display_name": profile.DisplayName,
		"email":        principal.Email,
		"created_at":   profile.CreatedAt,
	}, http.StatusOK)
}

// UpdateProfile changes the caller's name. Session only, like key management:
// an integration has no business renaming its owner.
func (h *AuthHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.sessionPrincipal(w, r)
	if !ok {
		return
	}
	var input struct {
		DisplayName string `json:"display_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&input); err != nil {
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	name, err := normalizeDisplayName(input.DisplayName)
	if err != nil {
		httputil.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := storage.SetDisplayName(r.Context(), h.users, principal.UserID, name); err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	h.manager.InvalidateProfile(principal.UserID)
	httputil.Success(w, map[string]any{"display_name": name}, http.StatusOK)
}

// confirmsDeletion reports whether the typed confirmation matches: the
// account's email, or DELETE for an account without one.
func confirmsDeletion(email, typed string) bool {
	typed = strings.TrimSpace(typed)
	if strings.TrimSpace(email) == "" {
		return typed == "DELETE"
	}
	return strings.EqualFold(typed, strings.TrimSpace(email))
}

// DeleteAccount removes the caller's account and everything they own. The
// body must repeat the account's email ({"confirm": "..."}), so a stray
// request cannot do it. Session only.
func (h *AuthHandler) DeleteAccount(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.sessionPrincipal(w, r)
	if !ok {
		return
	}
	var input struct {
		Confirm string `json:"confirm"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&input); err != nil {
		httputil.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}
	if !confirmsDeletion(principal.Email, input.Confirm) {
		httputil.Error(w, "Type your email address to confirm", http.StatusBadRequest)
		return
	}

	hashes, err := storage.DeleteAccount(r.Context(), h.users, principal.UserID)
	switch {
	case errors.Is(err, storage.ErrAccountDeletionUnavailable):
		httputil.Error(w, "Account deletion is not available right now. Nothing was deleted.", http.StatusServiceUnavailable)
		return
	case errors.Is(err, sql.ErrNoRows):
		httputil.Error(w, "Account not found", http.StatusNotFound)
		return
	case err != nil:
		httputil.Error(w, "Database error. Nothing was deleted.", http.StatusInternalServerError)
		return
	}
	for _, hash := range hashes {
		h.manager.InvalidateAPIKey(hash)
	}
	h.manager.InvalidateProfile(principal.UserID)
	httputil.Success(w, map[string]any{"deleted": true}, http.StatusOK)
}

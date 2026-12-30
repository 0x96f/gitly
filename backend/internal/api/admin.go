package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"gitly/internal/api/types"
	"gitly/internal/auth"
	"gitly/internal/store"
)

// adminConfirmDuration is how long a session may change users after the admin
// confirmed their identity.
const adminConfirmDuration = 10 * time.Minute

// handleAdminConfirm checks the admin's password and second factor again and
// marks this session confirmed. The session gets a new token, so a copied
// cookie stops working instead of becoming confirmed too.
func (s *Server) handleAdminConfirm(w http.ResponseWriter, r *http.Request) {
	user, ok := requireAdmin(w, r)
	if !ok {
		return
	}
	var req factorProof
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.requireFactorProof(w, r, user, req) {
		return
	}
	token, tokenHash, err := auth.GenerateToken("gls_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to confirm session")
		return
	}
	until := time.Now().UTC().Add(adminConfirmDuration)
	if err := s.store.ConfirmSession(r.Context(), currentSessionHash(r), tokenHash, until); err != nil {
		// The session ended while the proof was checked.
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to confirm session")
		return
	}
	s.setSessionCookie(w, token, sessionDuration)
	writeJSON(w, http.StatusOK, types.AdminConfirmResponse{ConfirmedUntil: until.Format(time.RFC3339)})
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireAdmin(w, r); !ok {
		return
	}

	users, err := s.store.ListUsers(r.Context(), true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types.UsersResponse{Users: users})
}

// handleAdminCreateUser creates an account without a password and emails the
// user a one-time link to choose one. Admins set only the username, email,
// role, and optional display name.
func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireConfirmedAdmin(w, r); !ok {
		return
	}

	var req struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Mode        string `json:"mode"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	// Older clients may still send mode "password". Admins no longer set
	// passwords, so refuse it instead of silently sending an invite.
	if mode := strings.TrimSpace(strings.ToLower(req.Mode)); mode != "" && mode != "invite" {
		writeError(w, http.StatusBadRequest, "admins cannot set passwords; the user chooses one from the invite email")
		return
	}
	if req.Role == "" {
		req.Role = "user"
	}

	user, err := s.store.CreateUser(r.Context(), req.Username, req.Email, req.DisplayName, nil, req.Role, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	sent, setupURL, err := s.issueAuthLink(r.Context(), user, store.AuthTokenInvite, inviteDuration, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create invite link")
		return
	}
	resp := types.AdminCreateUserResponse{User: user, EmailSent: sent}
	if !sent {
		resp.SetupURL = setupURL
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireConfirmedAdmin(w, r); !ok {
		return
	}

	targetID, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}

	var req struct {
		Role        *string `json:"role"`
		IsActive    *bool   `json:"is_active"`
		DisplayName *string `json:"display_name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	target, err := s.store.GetUserByID(r.Context(), targetID, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	// Prevent demoting or deactivating the last active admin.
	demoting := req.Role != nil && strings.TrimSpace(strings.ToLower(*req.Role)) != "admin"
	deactivating := req.IsActive != nil && !*req.IsActive
	if target.Role == "admin" && target.IsActive && (demoting || deactivating) {
		users, err := s.store.ListUsers(r.Context(), false)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		activeAdmins := 0
		for _, u := range users {
			if u.Role == "admin" && u.IsActive {
				activeAdmins++
			}
		}
		if activeAdmins <= 1 {
			writeError(w, http.StatusBadRequest, "cannot demote or deactivate the last active admin")
			return
		}
	}

	updated, err := s.store.UpdateUserAdmin(r.Context(), targetID, req.Role, req.IsActive, req.DisplayName)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, types.UserResponse{User: updated})
}

// handleAdminResetUser signs the user out everywhere and emails a new
// one-time link. A user who never chose a password gets a fresh invite;
// anyone else gets a password reset link. The old password keeps working
// until the user completes the link.
func (s *Server) handleAdminResetUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireConfirmedAdmin(w, r); !ok {
		return
	}

	targetID, ok := parsePathInt64(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}

	target, err := s.store.GetUserByID(r.Context(), targetID, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	kind := store.AuthTokenReset
	if target.PasswordHash == "" {
		kind = store.AuthTokenInvite
	}
	sent, setupURL, err := s.issueAuthLink(r.Context(), target, kind, inviteDuration, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create reset link")
		return
	}
	_ = s.store.DeleteUserSessions(r.Context(), targetID)

	resp := types.AdminResetUserResponse{OK: true, EmailSent: sent}
	if !sent {
		resp.SetupURL = setupURL
	}
	writeJSON(w, http.StatusOK, resp)
}

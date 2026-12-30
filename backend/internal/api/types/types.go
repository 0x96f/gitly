// Package types holds the JSON response shapes of the REST API under /api/v1.
//
// Handlers in internal/api build these structs instead of map[string]any, so
// every response has a named, checked shape. Keep it free of logic: only
// exported structs, named types, and constants. web/src/lib/types/api.ts
// mirrors these structs by hand, so update it in the same change.
package types

import "gitly/internal/store"

// OKResponse is the body of endpoints that only report success.
type OKResponse struct {
	OK bool `json:"ok"`
}

// ErrorResponse is the body of every error reply. Code is set only for errors
// the client must react to, and is one of the ErrorCode constants.
type ErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// Values of ErrorResponse.Code.
const (
	// ErrorCodeConfirmationRequired means the admin must confirm their
	// identity at POST /admin/confirm and then retry.
	ErrorCodeConfirmationRequired = "confirmation_required"
	// ErrorCodeTwoFactorSetupRequired means the signed-in admin must set up
	// an authenticator app before doing anything else.
	ErrorCodeTwoFactorSetupRequired = "two_factor_setup_required"
)

// AuthMeResponse is the reply of GET /auth/me. User is null when nobody is
// signed in. TwoFactorSetupRequired means the user must set up an
// authenticator app before the session can do anything else.
type AuthMeResponse struct {
	User                   *store.User `json:"user"`
	TwoFactorSetupRequired bool        `json:"two_factor_setup_required,omitempty"`
}

// UserResponse wraps a single user.
type UserResponse struct {
	User *store.User `json:"user"`
}

// UsersResponse wraps a list of users.
type UsersResponse struct {
	Users []store.User `json:"users"`
}

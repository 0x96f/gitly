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

// ErrorResponse is the body of every error reply.
type ErrorResponse struct {
	Error string `json:"error"`
}

// UserResponse wraps a single user. User is null on GET /auth/me when nobody is signed in.
type UserResponse struct {
	User *store.User `json:"user"`
}

// UsersResponse wraps a list of users.
type UsersResponse struct {
	Users []store.User `json:"users"`
}

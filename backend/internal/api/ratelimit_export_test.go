package api

import "sync/atomic"

// WithPasswordCheckCounter counts every password hash check (Argon2id) the
// server runs for login, change password, and Git HTTP Basic auth, so tests
// can prove a refused attempt never reached it.
func WithPasswordCheckCounter(n *atomic.Int64) Option {
	return func(s *Server) {
		verify := s.passwords.verify
		s.passwords.verify = func(password, hash string) bool {
			n.Add(1)
			return verify(password, hash)
		}
	}
}

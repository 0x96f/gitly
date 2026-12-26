package api

import "time"

// WithRESTDeadlines sets the read and write deadlines of ordinary REST
// requests, so tests can use short ones.
func WithRESTDeadlines(read, write time.Duration) Option {
	return func(s *Server) {
		s.restDeadlines = deadlinePolicy{read: read, write: write}
	}
}

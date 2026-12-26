package api

// WithBackgroundHook makes every background job call hook before it starts
// its work, so tests can hold jobs back or watch them start.
func WithBackgroundHook(hook func()) Option {
	return func(s *Server) {
		s.bgHook = hook
	}
}

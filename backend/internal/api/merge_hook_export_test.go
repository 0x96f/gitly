package api

// SetMergeHook installs a callback that handleMergePull runs after
// PrepareMerge and before MarkPullRequestMergedThen, so tests can land
// concurrent changes during the merge window without sleeps.
func (s *Server) SetMergeHook(hook func()) {
	s.mergeHook = hook
}

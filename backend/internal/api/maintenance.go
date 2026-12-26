package api

import (
	"context"
	"errors"
	"log"
	"time"

	"gitly/internal/git"
	"gitly/internal/store"
)

// RunMaintenance runs the periodic cleanup once:
//
//   - deletes sign-in records that can never be used again (expired
//     sessions, dead invite and reset links, old two-factor challenges);
//   - sweeps repository trash left by a failed or interrupted delete. Trash
//     of a repository whose row is gone is removed. Trash of a repository
//     whose row still exists and whose directory is missing is restored.
//
// Errors are logged, and one failing step does not stop the next.
func (s *Server) RunMaintenance(ctx context.Context) {
	res, err := s.store.DeleteExpiredAuthRecords(ctx, time.Now())
	if err != nil {
		log.Printf("maintenance: delete expired sign-in records: %v", err)
	} else if res.Total() > 0 {
		log.Printf("maintenance: deleted %d expired sessions, %d invite and reset links, %d two-factor challenges",
			res.Sessions, res.AuthTokens, res.Challenges)
	}

	sweep, err := s.git.SweepTrash(ctx, s.store.RepoExists)
	for _, p := range sweep.Restored {
		log.Printf("maintenance: restored repository files from %s: the repository was not deleted", p)
	}
	for _, p := range sweep.Left {
		log.Printf("maintenance: left %s in place: its repository still exists", p)
	}
	if len(sweep.Removed) > 0 {
		log.Printf("maintenance: removed %d deleted repository directories", len(sweep.Removed))
	}
	if err != nil {
		log.Printf("maintenance: sweep trash: %v", err)
	}
}

// BackfillRepoSizes measures every repository on disk and records its size,
// which the repository size limits read. Repositories created before sizes
// were recorded start at 0. Errors are logged and the next repository is
// measured. A repository without a directory, or deleted while this runs, is
// skipped.
func (s *Server) BackfillRepoSizes(ctx context.Context) {
	ids, err := s.store.ListRepoIDs(ctx)
	if err != nil {
		log.Printf("maintenance: list repositories for size backfill: %v", err)
		return
	}
	measured := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		size, err := s.git.RepoSize(ctx, id)
		if errors.Is(err, git.ErrNotFound) {
			continue
		}
		if err != nil {
			log.Printf("maintenance: repo %d: measure size: %v", id, err)
			continue
		}
		if err := s.store.SetRepoDiskSize(ctx, id, size); err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				log.Printf("maintenance: repo %d: save size: %v", id, err)
			}
			continue
		}
		measured++
	}
	log.Printf("maintenance: recorded the size of %d repositories", measured)
}

// Maintenance is a maintenance loop started by StartMaintenance.
type Maintenance struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// StartMaintenance starts a goroutine that runs RunMaintenance and then
// BackfillRepoSizes once right away, and RunMaintenance again every interval
// until ctx ends or Stop is called. The first run does not block the caller.
func (s *Server) StartMaintenance(ctx context.Context, interval time.Duration) *Maintenance {
	ctx, cancel := context.WithCancel(ctx)
	m := &Maintenance{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(m.done)
		s.RunMaintenance(ctx)
		s.BackfillRepoSizes(ctx)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.RunMaintenance(ctx)
			}
		}
	}()
	return m
}

// Stop cancels the maintenance loop, which also cancels a run in progress,
// and waits for it to end or for ctx to end. It returns ctx.Err() if ctx
// ended first.
func (m *Maintenance) Stop(ctx context.Context) error {
	m.cancel()
	select {
	case <-m.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

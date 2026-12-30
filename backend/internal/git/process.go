package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// gracefulKillDelay is how long a canceled process group gets to clean up
// after SIGTERM before SIGKILL follows. Tests lower it.
var gracefulKillDelay = 5 * time.Second

// GraceContext returns a context that keeps parent's values but outlives it
// by grace. It is canceled grace after parent is done, whether parent was
// canceled or hit its deadline, or as soon as the CancelFunc is called. The
// caller must call the CancelFunc to release the timer and goroutine.
func GraceContext(parent context.Context, grace time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	// AfterFunc runs this in its own goroutine once parent is done. The
	// goroutine ends when the grace is over or when cancel is called, so it
	// does not matter if stop below comes too late to prevent it.
	stop := context.AfterFunc(parent, func() {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-ctx.Done():
		}
	})
	return ctx, func() {
		stop()
		cancel()
	}
}

// StopGracefully makes a canceled cmd end with SIGTERM instead of SIGKILL.
// A git that is killed while it holds a ref lock leaves the .lock file
// behind, and every later push to that branch fails. On SIGTERM git removes
// its lock files and temp files first.
//
// cmd must come from exec.CommandContext, and StopGracefully must be called
// before Start. The child gets its own process group. Cancel sends SIGTERM
// to the whole group, so hooks and helpers stop too. If the group is still
// there after gracefulKillDelay, it gets SIGKILL.
//
// The caller must call release after Wait returns. It stops the pending
// SIGKILL, so a process that reuses the pid is never signaled. release is
// safe to call when Start failed or cancel never happened, more than once,
// and at the same time as Cancel.
//
// cmd.WaitDelay stays unset on purpose. Its timer also starts when the
// process exits normally, and would then cut off output that is still being
// copied, for example to a slow HTTP client.
func StopGracefully(cmd *exec.Cmd) (release func()) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true

	delay := gracefulKillDelay
	var (
		mu        sync.Mutex
		released  bool
		killTimer *time.Timer
	)
	cmd.Cancel = func() error {
		mu.Lock()
		defer mu.Unlock()
		if released {
			return os.ErrProcessDone
		}
		// Setpgid makes the child the group leader, so its pid is the
		// group id.
		pgid := cmd.Process.Pid
		if err := signalGroup(pgid, syscall.SIGTERM); err != nil {
			return err
		}
		killTimer = time.AfterFunc(delay, func() {
			mu.Lock()
			defer mu.Unlock()
			if !released {
				_ = signalGroup(pgid, syscall.SIGKILL)
			}
		})
		return nil
	}
	return func() {
		mu.Lock()
		defer mu.Unlock()
		released = true
		if killTimer != nil {
			killTimer.Stop()
		}
	}
}

// signalGroup sends sig to every process in the group pgid. It returns
// os.ErrProcessDone when the group has no running process left.
func signalGroup(pgid int, sig syscall.Signal) error {
	err := syscall.Kill(-pgid, sig)
	// macOS reports EPERM, not ESRCH, for a group whose only members have
	// exited but were not waited for yet. The group runs as our own user, so
	// EPERM has no other cause here.
	if errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
		return os.ErrProcessDone
	}
	return err
}

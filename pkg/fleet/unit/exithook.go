package unit

import (
	"context"
	"errors"
	"log/slog"
)

// ExitHook runs each time a launch of a unit has ended and all of it is gone:
// its processes are reaped, its cgroup leaf removed and its notify socket
// closed. It runs before the unit is launched again, and also after the
// unit's last launch, whether a Stop or a spent restart budget ended it. A
// launch that started no process is an exit too, with a zero PID. After a
// teardown that failed it does not run: part of the unit may still be there.
//
// An error is logged and kept in the unit's Report; it changes nothing else.
// The hook has Config.StopTimeout to return. After that its ctx is cancelled,
// the overrun is recorded as its error and a Stop no longer waits for it; the
// unit itself is not launched again until the hook has returned.
//
// Hooks of different units run side by side. A hook may read the supervisor
// (Report, Status, PID); it must not start, stop, restart or remove its own
// unit, which waits for the hook.
type ExitHook func(ctx context.Context, exit Exit) error

// runExitHook runs the exit hook for a launch of u that ended with exit, and
// returns once the hook has returned or has used up StopTimeout.
func (s *Supervisor) runExitHook(u *supervised, exit Exit) {
	if s.cfg.ExitHook == nil {
		return
	}
	// The hook has a context of its own: the run's is already over when a
	// Stop ended the launch.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan struct{})
	s.mu.Lock()
	s.hooks[exit.Unit] = returned
	s.mu.Unlock()

	expired := s.cfg.Clock.After(s.cfg.StopTimeout)
	result := make(chan error, 1)
	go func() {
		err := s.cfg.ExitHook(ctx, exit)
		s.mu.Lock()
		delete(s.hooks, exit.Unit)
		s.mu.Unlock()
		close(returned)
		result <- err
	}()

	var err error
	select {
	case err = <-result:
	case <-expired:
		err = errors.New("not done within " + s.cfg.StopTimeout.String())
	}
	if err != nil {
		err = &ExitHookError{Unit: exit.Unit, Cause: err}
		s.cfg.Logger.Error("unit supervisor: unit exit hook failed", slog.Any("error", err))
	}
	s.mu.Lock()
	u.hookErr = err
	s.mu.Unlock()
}

// awaitExitHook waits for an exit hook of the unit name that has overrun its
// time, so the hook never runs beside the unit's next launch. It goes by
// name: a unit that was removed and added again waits too.
func (s *Supervisor) awaitExitHook(ctx context.Context, name string) error {
	s.mu.Lock()
	returned, running := s.hooks[name]
	s.mu.Unlock()
	if !running {
		return nil
	}
	select {
	case <-returned:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

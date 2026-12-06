// Package notify hands new attention events to the user's notifyCommand (PLAN.md §3.5).
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/evesfect/cfas/workreg/internal/store"
)

// commandTimeout stops a notifyCommand that hangs, so later events still go out.
const commandTimeout = time.Minute

// Command runs command in the system shell (cmd /C on Windows, sh -c elsewhere)
// with event on stdin.
func Command(ctx context.Context, command string, event []byte) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := shell(ctx, command)
	cmd.Stdin = bytes.NewReader(event)
	cmd.WaitDelay = time.Second // a child that keeps the output open must not hold the wait
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// Start hands each attention event the store records from now on to run, as JSON,
// one at a time and in order, until ctx ends. Events recorded before Start are never
// handed over, so a restart replays nothing. run happens apart from the service, so
// a slow or failing command holds up nothing; a failure is logged and the event
// stays recorded.
func Start(ctx context.Context, s *store.Store, run func(ctx context.Context, event []byte) error, log *slog.Logger) error {
	changed, cancel := s.Subscribe() // before reading the last event, so none is missed
	after, err := s.LastSeq(ctx)
	if err != nil {
		cancel()
		return err
	}
	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
			events, err := s.Events(ctx, after, "")
			if err != nil {
				if ctx.Err() == nil {
					log.Error("read events to notify", "err", err)
				}
				continue
			}
			for _, ev := range events {
				after = ev.Seq
				if !ev.Attention {
					continue
				}
				raw, err := json.Marshal(ev)
				if err == nil {
					err = run(ctx, raw)
				}
				if err != nil && ctx.Err() == nil {
					log.Warn("notifyCommand failed", "seq", ev.Seq, "type", ev.Type, "err", err)
				}
			}
		}
	}()
	return nil
}

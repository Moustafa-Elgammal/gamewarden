package audit

import (
	"context"
	"testing"
	"time"
)

type liveCtx struct{ ok bool }

func (l *liveCtx) Record(ctx context.Context, _ Event) {
	d, set := ctx.Deadline()
	l.ok = ctx.Err() == nil && set && time.Until(d) > time.Second
}

// The event of a change is recorded with time of its own, whatever became of the context of the change.
func TestRecordDetached(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	late, cancelLate := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelLate()
	for name, ctx := range map[string]context.Context{"caller left": gone, "deadline used up": late, "fine": context.Background()} {
		t.Run(name, func(t *testing.T) {
			a := &liveCtx{}
			if RecordDetached(ctx, a, Event{}); !a.ok {
				t.Fatal("the auditor got a context that has ended or has no deadline")
			}
		})
	}
}

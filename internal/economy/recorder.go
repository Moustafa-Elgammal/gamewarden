package economy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

// RecorderConfig tunes a Recorder. The zero value has the defaults.
type RecorderConfig struct {
	Interval     time.Duration // between two writes; default 5s
	WriteTimeout time.Duration // bound on one write; default 5s
	MaxRows      int           // most different Keys that wait for a write; default 5000
	// OnDrop receives how many calls will never be in the totals. It must not block.
	OnDrop func(calls int64)
	// OnError receives a write that failed, and once for each interval why calls were dropped.
	OnError func(error)
}

// Recorder adds calls up in memory and writes the sums now and then from one goroutine. Record never waits
// for the store. A batch that could not be written is kept and sent again, with the same number, so the store
// counts it once even when only its answer was lost. Meanwhile new calls are added up next to it. So at most
// two times MaxRows rows are in memory.
type Recorder struct {
	w      Writer
	cfg    RecorderConfig
	writer string

	mu     sync.Mutex
	rows   map[Key]Totals // not in a batch yet
	closed bool
	lost   int64 // calls dropped by Record since the last report
	why    error

	// Of the goroutine, and of Close after it has ended.
	batch []Row // what is being written. It does not change until the store has it
	seq   int64

	ctx      context.Context // ends a write that runs when Close is called
	stop     context.CancelFunc
	done     chan struct{}
	once     sync.Once
	closeErr error
}

var (
	errFull   = errors.New("too many different totals are waiting")
	errClosed = errors.New("the gateway is stopping")
)

// NewRecorder starts a Recorder that writes to w. Close it to write what is left.
func NewRecorder(w Writer, cfg RecorderConfig) *Recorder {
	r := newRecorder(w, cfg)
	go r.run()
	return r
}

func newRecorder(w Writer, cfg RecorderConfig) *Recorder {
	if cfg.Interval <= 0 {
		cfg.Interval = 5 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 5 * time.Second
	}
	if cfg.MaxRows <= 0 {
		cfg.MaxRows = 5000
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	r := &Recorder{w: w, cfg: cfg, writer: hex.EncodeToString(id), rows: map[Key]Totals{}, done: make(chan struct{})}
	r.ctx, r.stop = context.WithCancel(context.Background())
	return r
}

// Record adds a row to the sums in memory. It does not wait for the store and never fails: a row that
// cannot be kept is dropped and counted.
func (r *Recorder) Record(row Row) {
	err := row.Check()
	r.mu.Lock()
	if err == nil {
		t, known := r.rows[row.Key]
		switch {
		case r.closed:
			err = errClosed
		case !known && len(r.rows) >= r.cfg.MaxRows:
			err = errFull
		default:
			r.rows[row.Key] = t.Plus(row.Totals)
		}
	}
	n := calls(row)
	if err != nil {
		r.lost, r.why = sum(r.lost, n), err
	}
	r.mu.Unlock()
	if err != nil {
		r.dropped(n)
	}
}

// calls is how many calls are in rows.
func calls(rows ...Row) (n int64) {
	for _, r := range rows {
		n = sum(n, sum(max(r.Calls, 0), max(r.UnknownCalls, 0)))
	}
	return n
}

func (r *Recorder) dropped(n int64) {
	if r.cfg.OnDrop != nil && n > 0 {
		r.cfg.OnDrop(n)
	}
}

func (r *Recorder) report(err error) {
	if r.cfg.OnError != nil {
		r.cfg.OnError(err)
	}
}

func (r *Recorder) run() {
	defer close(r.done)
	t := time.NewTicker(r.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
			if err := r.flush(r.ctx); err != nil && r.ctx.Err() == nil {
				r.report(err)
			}
			r.reportLost()
		}
	}
}

func (r *Recorder) reportLost() {
	r.mu.Lock()
	n, why := r.lost, r.why
	r.lost, r.why = 0, nil
	r.mu.Unlock()
	if n > 0 {
		r.report(fmt.Errorf("economy: %d calls are not in the daily totals: %w", n, why))
	}
}

// flush writes the batch that waits, if there is one, and then what was added up since.
func (r *Recorder) flush(ctx context.Context) error {
	if r.batch != nil {
		if err := r.write(ctx); err != nil {
			return err
		}
	}
	r.mu.Lock()
	rows := r.rows
	if len(rows) > 0 {
		r.rows = map[Key]Totals{}
	}
	r.mu.Unlock()
	if len(rows) == 0 {
		return nil
	}
	r.batch = sorted(rows)
	r.seq++
	return r.write(ctx)
}

// write sends the batch. It stays when the store may take it another time.
func (r *Recorder) write(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.WriteTimeout)
	defer cancel()
	err := r.w.AddOnce(ctx, r.writer, r.seq, r.batch)
	switch {
	case errors.Is(err, ErrRejected): // it would be refused for ever, and hold up all that comes after it
		n := calls(r.batch...)
		r.dropped(n)
		r.report(fmt.Errorf("economy: %d calls are not in the daily totals: %w", n, err))
	case err != nil:
		return fmt.Errorf("economy: %d rows are not written yet: %w", len(r.batch), err)
	}
	r.batch = nil
	return nil
}

// closeRest is the pause between two tries of Close.
const closeRest = 200 * time.Millisecond

// Close takes no more rows and writes what is left. It tries until ctx ends, and then drops and counts the
// rest. Call it when the last call is settled and before the store closes. More calls of Close do nothing.
func (r *Recorder) Close(ctx context.Context) error {
	r.once.Do(func() { r.closeErr = r.close(ctx) })
	return r.closeErr
}

func (r *Recorder) close(ctx context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.stop()
	<-r.done // at once, because that ended its write as well
	r.reportLost()
	for {
		err := r.flush(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-time.After(closeRest):
			continue
		case <-ctx.Done():
		}
		r.mu.Lock()
		n := sum(calls(r.batch...), calls(sorted(r.rows)...))
		r.rows = map[Key]Totals{}
		r.mu.Unlock()
		r.batch = nil
		r.dropped(n)
		return fmt.Errorf("%d calls are not in the daily totals: %w", n, err)
	}
}

package printpo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hackclub/merch/internal/swag"
)

const (
	defaultInitialBackoff = 5 * time.Second
	defaultMaxBackoff     = 60 * time.Second
)

// Lazy wraps a print PO Warehouse that may connect asynchronously after startup.
// Until connected and scope-verified, Ready returns false and reads return ErrUnavailable.
type Lazy struct {
	wh     atomic.Pointer[Warehouse]
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
	// closeExtra runs after the pool closes (the tailnet node, if any).
	closeExtra func()
}

// ConnectOrRetry connects to the print PO database and verifies its login scope.
// If the database cannot be reached (ErrUnavailable), it logs a warning, starts
// retrying in the background with exponential backoff, and returns a Lazy reader
// with Ready()==false so the server can start with PO reading off.
// Scope violations (ErrScopeViolation) and invalid URLs are returned immediately.
// With ts.AuthKey set, it reaches the database through an in-process Tailscale
// node; a failed login (ErrTailnetLogin) is logged as such and retried too.
func ConnectOrRetry(ctx context.Context, url string, ts TailnetConfig, log *slog.Logger) (*Lazy, error) {
	if _, err := parseURL(url); err != nil {
		return nil, err
	}
	if ts.AuthKey == "" {
		return connectOrRetry(ctx, log, func(c context.Context) (*Warehouse, error) {
			return Connect(c, url)
		}, defaultInitialBackoff, defaultMaxBackoff)
	}
	if log == nil {
		log = slog.Default()
	}
	if ts.Logf == nil {
		ts.Logf = func(format string, args ...any) {
			log.Info("print PO tailscale", "status", fmt.Sprintf(format, args...))
		}
	}
	return connectViaTailnet(ctx, log, url, &tsnetNode{cfg: ts}, connect, defaultInitialBackoff, defaultMaxBackoff)
}

// retryable failures leave PO reading off and keep trying in the background.
func retryable(err error) bool {
	return errors.Is(err, ErrUnavailable) || errors.Is(err, ErrTailnetLogin)
}

const tailnetLoginHint = "print PO Tailscale login failed; check PRINT_PO_TS_AUTHKEY (expired, revoked or wrong?)"

func connectOrRetry(ctx context.Context, log *slog.Logger, dial func(context.Context) (*Warehouse, error), initialBackoff, maxBackoff time.Duration) (*Lazy, error) {
	if log == nil {
		log = slog.Default()
	}
	w, err := dial(ctx)
	if err == nil {
		l := &Lazy{done: make(chan struct{})}
		l.wh.Store(w)
		close(l.done)
		return l, nil
	}
	if !retryable(err) {
		return nil, err
	}
	if errors.Is(err, ErrTailnetLogin) {
		log.Error(tailnetLoginHint+"; starting with PO reading off and retrying in background", "err", err)
	} else {
		log.Warn("print PO database unreachable at startup; starting with PO reading off and retrying in background", "err", err)
	}

	retryCtx, cancel := context.WithCancel(ctx)
	l := &Lazy{
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go l.retryLoop(retryCtx, log, dial, initialBackoff, maxBackoff)
	return l, nil
}

func (l *Lazy) retryLoop(ctx context.Context, log *slog.Logger, dial func(context.Context) (*Warehouse, error), initialBackoff, maxBackoff time.Duration) {
	defer close(l.done)
	delay := initialBackoff
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		w, err := dial(ctx)
		if err == nil {
			l.wh.Store(w)
			log.Info("print PO database connected; PO reading enabled")
			return
		}
		if errors.Is(err, ErrScopeViolation) {
			log.Error("print PO login rejected; PO reading permanently disabled", "err", err)
			return
		}
		if ctx.Err() != nil {
			return
		}
		delay = min(delay*2, maxBackoff)
		if errors.Is(err, ErrTailnetLogin) {
			log.Error(tailnetLoginHint+"; will retry", "err", err, "retry_in", delay.String())
		} else {
			log.Warn("print PO database still unreachable; will retry", "err", err, "retry_in", delay.String())
		}
	}
}

// Ready reports whether a verified print PO connection is active.
func (l *Lazy) Ready() bool {
	return l != nil && l.wh.Load() != nil
}

func (l *Lazy) Exact(ctx context.Context, link swag.PrintPOLink) (swag.PrintPOEvidence, error) {
	if l == nil {
		return swag.PrintPOEvidence{}, ErrUnavailable
	}
	w := l.wh.Load()
	if w == nil {
		return swag.PrintPOEvidence{}, ErrUnavailable
	}
	return w.Exact(ctx, link)
}

func (l *Lazy) Suggest(ctx context.Context, sku string) ([]swag.PrintPOEvidence, error) {
	if l == nil {
		return nil, ErrUnavailable
	}
	w := l.wh.Load()
	if w == nil {
		return nil, ErrUnavailable
	}
	return w.Suggest(ctx, sku)
}

func (l *Lazy) Close() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		if l.cancel != nil {
			l.cancel()
		}
		<-l.done
		if w := l.wh.Swap(nil); w != nil {
			w.Close()
		}
		if l.closeExtra != nil {
			l.closeExtra()
		}
	})
}

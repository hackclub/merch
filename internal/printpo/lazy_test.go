package printpo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hackclub/merch/internal/db/dbtest"
	"github.com/hackclub/merch/internal/swag"
)

func TestConnectDistinguishesScopeViolationFromUnreachable(t *testing.T) {
	// 1. Broad-access login returns ErrScopeViolation, not ErrUnavailable.
	pool := dbtest.New(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `CREATE SCHEMA agh_fulfillment_zenventory;
	CREATE TABLE agh_fulfillment_zenventory.purchase_orders (
	 id bigint, order_number text, supplier_name text, draft boolean, deleted boolean, completed boolean,
	 created_date timestamptz, required_by_date date, completed_date timestamptz, _synced_at timestamptz, items jsonb)`)
	if err != nil {
		t.Fatal(err)
	}
	err = verifyScope(ctx, pool)
	if !errors.Is(err, ErrScopeViolation) {
		t.Fatalf("broad login error = %v; want ErrScopeViolation", err)
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("broad login error should not match ErrUnavailable: %v", err)
	}

	// 2. Unreachable port returns ErrUnavailable, not ErrScopeViolation.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // closed port refuses connections immediately

	_, err = Connect(ctx, fmt.Sprintf("postgres://user:pass@%s/db?sslmode=disable", addr))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("refused port error = %v; want ErrUnavailable", err)
	}
	if errors.Is(err, ErrScopeViolation) {
		t.Fatalf("refused port error must not match ErrScopeViolation: %v", err)
	}
	if strings.Contains(err.Error(), "scoped read access") {
		t.Fatalf("refused port error misleadingly mentions scoped read access: %v", err)
	}

	// 3. Stalled TCP server hitting context deadline wraps DeadlineExceeded and ErrUnavailable.
	stall, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stall.Close()
	go func() {
		conn, err := stall.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		time.Sleep(2 * time.Second)
	}()
	tctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	_, err = Connect(tctx, fmt.Sprintf("postgres://user:pass@%s/db?sslmode=disable", stall.Addr().String()))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("timeout error = %v; want ErrUnavailable", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v; want wrapped context.DeadlineExceeded", err)
	}
	if errors.Is(err, ErrScopeViolation) {
		t.Fatalf("timeout error must not match ErrScopeViolation: %v", err)
	}
}

func TestConnectOrRetryScopeViolationIsFatal(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, err := connectOrRetry(context.Background(), discard, func(context.Context) (*Warehouse, error) {
		return nil, ErrScopeViolation
	}, time.Millisecond, 5*time.Millisecond)
	if !errors.Is(err, ErrScopeViolation) {
		t.Fatalf("err = %v; want ErrScopeViolation", err)
	}
}

func TestConnectOrRetryInvalidURLIsFatal(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, err := ConnectOrRetry(context.Background(), "://bad-url", TailnetConfig{}, discard)
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("invalid URL should not be treated as transient ErrUnavailable: %v", err)
	}
}

func TestConnectOrRetryRecoversFromUnreachable(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `CREATE SCHEMA agh_fulfillment_zenventory;
	CREATE TABLE agh_fulfillment_zenventory.purchase_orders (
	 id bigint, order_number text, supplier_name text, draft boolean, deleted boolean, completed boolean,
	 created_date timestamptz, required_by_date date, completed_date timestamptz, _synced_at timestamptz, items jsonb);
	INSERT INTO agh_fulfillment_zenventory.purchase_orders VALUES
	(12,'DEMO-12','Demo printer',false,false,true,now(),null,null,now(),
	 '[{"id":34,"sku":"Demo/Card","quantity":800}]')`)
	if err != nil {
		t.Fatal(err)
	}

	var attempts atomic.Int32
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	lazy, err := connectOrRetry(ctx, discard, func(context.Context) (*Warehouse, error) {
		if attempts.Add(1) < 3 {
			return nil, fmt.Errorf("%w: dial failed", ErrUnavailable)
		}
		return New(pool), nil
	}, 5*time.Millisecond, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("ConnectOrRetry failed on unreachable DB: %v", err)
	}
	defer lazy.Close()

	if lazy.Ready() {
		t.Fatal("expected Ready() == false immediately after unreachable startup")
	}
	if _, err := lazy.Suggest(ctx, "Demo/Card"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Suggest while disconnected = %v; want ErrUnavailable", err)
	}
	if _, err := lazy.Exact(ctx, swag.PrintPOLink{POID: 12, LineID: 34, SKU: "Demo/Card"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Exact while disconnected = %v; want ErrUnavailable", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for !lazy.Ready() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !lazy.Ready() {
		t.Fatalf("expected Ready() == true after retries (attempts=%d)", attempts.Load())
	}
	rows, err := lazy.Suggest(ctx, "Demo/Card")
	if err != nil || len(rows) != 1 {
		t.Fatalf("Suggest after recovery = %+v, %v", rows, err)
	}
}

func TestConnectOrRetryStopsOnBackgroundScopeViolation(t *testing.T) {
	var attempts atomic.Int32
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	lazy, err := connectOrRetry(context.Background(), discard, func(context.Context) (*Warehouse, error) {
		if attempts.Add(1) == 1 {
			return nil, fmt.Errorf("%w: dial failed", ErrUnavailable)
		}
		return nil, ErrScopeViolation
	}, 5*time.Millisecond, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected startup error: %v", err)
	}
	defer lazy.Close()

	select {
	case <-lazy.done:
	case <-time.After(2 * time.Second):
		t.Fatal("retry loop did not stop after background ErrScopeViolation")
	}
	if lazy.Ready() {
		t.Fatal("Lazy must never become Ready after ErrScopeViolation")
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts = %d; want 2 (initial + 1 retry)", got)
	}
}

func TestConnectOrRetryLogsRetryDelayAsDuration(t *testing.T) {
	var buf safeBuffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	var attempts atomic.Int32
	lazy, err := connectOrRetry(context.Background(), log, func(context.Context) (*Warehouse, error) {
		if attempts.Add(1) > 2 {
			return nil, ErrScopeViolation
		}
		return nil, fmt.Errorf("%w: dial failed", ErrUnavailable)
	}, 5*time.Millisecond, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	<-lazy.done
	lazy.Close()
	if out := buf.String(); !strings.Contains(out, `"retry_in":"10ms"`) {
		t.Fatalf("retry log lacks a readable retry_in: %s", out)
	}
}

type safeBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestConnectOrRetryHonorsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	lazy, err := connectOrRetry(ctx, discard, func(context.Context) (*Warehouse, error) {
		return nil, fmt.Errorf("%w: dial failed", ErrUnavailable)
	}, 5*time.Second, 10*time.Second)
	if err != nil {
		t.Fatalf("unexpected startup error: %v", err)
	}
	cancel()
	select {
	case <-lazy.done:
	case <-time.After(time.Second):
		t.Fatal("retry loop did not exit on context cancellation")
	}
	lazy.Close()
}

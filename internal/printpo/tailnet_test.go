package printpo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hackclub/merch/internal/db/dbtest"
	"tailscale.com/ipn/store/mem"
)

func TestTailnetServerIsEphemeralTaggedAndInMemory(t *testing.T) {
	var logged []string
	srv := newTSServer(TailnetConfig{
		AuthKey:  "tskey-client-example",
		Hostname: "merch-print-po",
		Logf:     func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) },
	}, "/state")
	if !srv.Ephemeral {
		t.Error("node must be ephemeral: the pod has no volume, so every start is a new node")
	}
	if !slices.Equal(srv.AdvertiseTags, []string{"tag:merch-po"}) {
		t.Errorf("AdvertiseTags = %v; OAuth client secrets mint keys only for requested tags", srv.AdvertiseTags)
	}
	if srv.Hostname != "merch-print-po" || srv.AuthKey != "tskey-client-example" || srv.Dir != "/state" {
		t.Errorf("server = hostname %q dir %q key set %v", srv.Hostname, srv.Dir, srv.AuthKey != "")
	}
	if _, ok := srv.Store.(*mem.Store); !ok {
		t.Errorf("Store = %T; want in-memory state (distroless, no volume)", srv.Store)
	}
	if srv.Logf != nil {
		t.Error("backend debug logs must stay off")
	}
	srv.UserLogf("state is %s", "Running")
	if len(logged) != 1 || logged[0] != "state is Running" {
		t.Errorf("UserLogf not routed: %v", logged)
	}
}

func TestTailnetLoginFailureNamesAuthKey(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid key", http.StatusUnauthorized)
	}))
	defer control.Close()
	n := &tsnetNode{cfg: TailnetConfig{AuthKey: "tskey-auth-revoked", Hostname: "merch-print-po-test", controlURL: control.URL}}
	defer n.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := n.Up(ctx)
	if !errors.Is(err, ErrTailnetLogin) {
		t.Fatalf("Up = %v; want ErrTailnetLogin", err)
	}
	if errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "PRINT_PO_TS_AUTHKEY") {
		t.Fatalf("login error must name the key, not the database: %v", err)
	}
	if strings.Contains(err.Error(), "tskey-auth-revoked") {
		t.Fatal("error leaks the auth key")
	}
	if n.srv != nil || n.dir != "" {
		t.Fatal("failed login must not leave a node behind")
	}
	if _, err := n.Dial(ctx, "tcp", "100.64.0.1:8433"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Dial before login = %v; want ErrUnavailable", err)
	}
}

type fakeTailnet struct {
	mu      sync.Mutex
	upErrs  []error
	ups     int
	dialed  []string
	closed  bool
	onClose func()
}

func (f *fakeTailnet) Up(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ups++
	if len(f.upErrs) > 0 {
		err := f.upErrs[0]
		f.upErrs = f.upErrs[1:]
		return err
	}
	return nil
}

func (f *fakeTailnet) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	f.mu.Lock()
	f.dialed = append(f.dialed, addr)
	f.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

func (f *fakeTailnet) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	if f.onClose != nil {
		f.onClose()
	}
	return nil
}

func TestConnectDialsThroughTailnet(t *testing.T) {
	pool := dbtest.New(t)
	if _, err := pool.Exec(context.Background(), `CREATE SCHEMA agh_fulfillment_zenventory;
	CREATE TABLE agh_fulfillment_zenventory.purchase_orders (
	 id bigint, order_number text, supplier_name text, draft boolean, deleted boolean, completed boolean,
	 created_date timestamptz, required_by_date date, completed_date timestamptz, _synced_at timestamptz, items jsonb)`); err != nil {
		t.Fatal(err)
	}
	ts := &fakeTailnet{}
	cfg := pool.Config().ConnConfig
	url := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.Database)
	// The test owner sees everything, so the scope check refuses it: proof the
	// query went through the tailnet dialer to a real Postgres.
	_, err := connect(context.Background(), url, ts.Dial)
	if !errors.Is(err, ErrScopeViolation) {
		t.Fatalf("connect = %v; want ErrScopeViolation from the real database", err)
	}
	want := net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port))
	if len(ts.dialed) == 0 || ts.dialed[0] != want {
		t.Fatalf("dialed %v; want %s through the tailnet", ts.dialed, want)
	}
}

func TestTailnetLoginFailureRetriesAndLogsDistinctly(t *testing.T) {
	pool := dbtest.New(t)
	var buf safeBuffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	ts := &fakeTailnet{upErrs: []error{
		fmt.Errorf("%w: tsnet.Up: backend: invalid key: unable to validate API key", ErrTailnetLogin),
		fmt.Errorf("%w: tsnet.Up: backend: invalid key: unable to validate API key", ErrTailnetLogin),
	}}
	var connects atomic.Int32
	lazy, err := connectViaTailnet(context.Background(), log, "postgres://reader@100.64.0.1:8433/warehouse", ts,
		func(_ context.Context, url string, dial DialFunc) (*Warehouse, error) {
			if dial == nil || url == "" {
				t.Error("connect must get the URL and the tailnet dialer")
			}
			if connects.Add(1) == 1 {
				return nil, fmt.Errorf("%w: dial failed", ErrUnavailable)
			}
			return New(pool), nil
		}, 5*time.Millisecond, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("login failure must not stop the server: %v", err)
	}
	if lazy.Ready() {
		t.Fatal("Ready before the tailnet is up")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !lazy.Ready() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !lazy.Ready() {
		t.Fatalf("never connected (ups=%d connects=%d)", ts.ups, connects.Load())
	}
	<-lazy.done // the success line is logged just after Ready
	out := buf.String()
	for _, want := range []string{"PRINT_PO_TS_AUTHKEY", "invalid key: unable to validate API key", "print PO database still unreachable", "PO reading enabled"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
	if strings.Count(out, "database unreachable at startup") != 0 {
		t.Errorf("a login failure was logged as an unreachable database: %s", out)
	}
	if connects.Load() != 2 {
		t.Errorf("connects = %d; the database is only tried once the tailnet is up", connects.Load())
	}

	poolClosed := false
	ts.onClose = func() { poolClosed = lazy.wh.Load() == nil }
	lazy.Close()
	if !ts.closed || !poolClosed {
		t.Fatalf("Close must close the PO pool, then the tailnet node (closed=%v poolFirst=%v)", ts.closed, poolClosed)
	}
}

func TestTailnetScopeViolationIsFatalAndClosesNode(t *testing.T) {
	ts := &fakeTailnet{}
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, err := connectViaTailnet(context.Background(), discard, "postgres://reader@100.64.0.1:8433/warehouse", ts,
		func(context.Context, string, DialFunc) (*Warehouse, error) { return nil, ErrScopeViolation },
		time.Millisecond, 5*time.Millisecond)
	if !errors.Is(err, ErrScopeViolation) || !ts.closed {
		t.Fatalf("err = %v closed = %v; want fatal ErrScopeViolation and the node closed", err, ts.closed)
	}
}

func TestTailnetInvalidURLFailsBeforeLogin(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	// A real login would hang on the unreachable control URL; failing fast
	// shows the URL is checked first.
	start := time.Now()
	_, err := ConnectOrRetry(context.Background(), "://bad-url",
		TailnetConfig{AuthKey: "tskey-auth-example", controlURL: "http://127.0.0.1:1"}, discard)
	if err == nil || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrTailnetLogin) {
		t.Fatalf("invalid URL = %v; want a fatal error", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("tried to log in to Tailscale for an invalid URL")
	}
}

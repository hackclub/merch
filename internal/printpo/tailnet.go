package printpo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"tailscale.com/ipn/store/mem"
	"tailscale.com/tsnet"
)

// TailnetTag is the ACL tag the warehouse relay admits. OAuth client secrets
// only mint keys for the tags the node asks for, so it is always advertised.
const TailnetTag = "tag:merch-po"

// ErrTailnetLogin means merch couldn't join the tailnet that routes to the PO
// database: usually an expired, revoked or wrong PRINT_PO_TS_AUTHKEY. It is
// distinct from ErrUnavailable (the database itself didn't answer).
var ErrTailnetLogin = errors.New("Tailscale login with PRINT_PO_TS_AUTHKEY failed")

// A good or revoked key answers in seconds; only an unreachable control server
// waits this long, and the first try blocks startup (like the 10 s scope check).
const tailnetUpTimeout = 15 * time.Second

// TailnetConfig turns on the in-process Tailscale node. An empty AuthKey dials
// the database directly.
type TailnetConfig struct {
	AuthKey  string // auth key or OAuth client secret (tskey-client-…)
	Hostname string
	Logf     func(format string, args ...any) // login and status updates

	controlURL string // tests only
}

// newTSServer configures an ephemeral node with in-memory state: the image is
// distroless with no volume, so each start registers a fresh node and Tailscale
// removes it after it goes offline. dir holds only tsnet's log buffer.
func newTSServer(cfg TailnetConfig, dir string) *tsnet.Server {
	return &tsnet.Server{
		Dir:           dir,
		Store:         new(mem.Store),
		Hostname:      cfg.Hostname,
		AuthKey:       cfg.AuthKey,
		Ephemeral:     true,
		AdvertiseTags: []string{TailnetTag},
		ControlURL:    cfg.controlURL,
		UserLogf:      cfg.Logf,
		// Logf (backend debug logs) stays nil: discarded.
	}
}

type tailnet interface {
	Up(ctx context.Context) error
	Dial(ctx context.Context, network, addr string) (net.Conn, error)
	Close() error
}

// tsnetNode logs in once and keeps the node up; a failed login is torn down
// so the next retry starts clean.
type tsnetNode struct {
	cfg TailnetConfig
	mu  sync.Mutex
	srv *tsnet.Server
	dir string
}

func (n *tsnetNode) Up(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.srv != nil {
		return nil
	}
	dir, err := os.MkdirTemp("", "merch-print-po-tsnet-")
	if err != nil {
		return fmt.Errorf("%w: state dir: %w", ErrTailnetLogin, err)
	}
	srv := newTSServer(n.cfg, dir)
	if err := srv.Start(); err != nil {
		// Start cleans up after itself; Close isn't safe on a failed Start.
		os.RemoveAll(dir)
		return fmt.Errorf("%w: %w", ErrTailnetLogin, err)
	}
	upCtx, cancel := context.WithTimeout(ctx, tailnetUpTimeout)
	defer cancel()
	if _, err := srv.Up(upCtx); err != nil {
		srv.Close()
		os.RemoveAll(dir)
		return fmt.Errorf("%w: %w", ErrTailnetLogin, err)
	}
	n.srv, n.dir = srv, dir
	return nil
}

func (n *tsnetNode) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.mu.Lock()
	srv := n.srv
	n.mu.Unlock()
	if srv == nil {
		return nil, fmt.Errorf("%w: not on the tailnet", ErrUnavailable)
	}
	return srv.Dial(ctx, network, addr)
}

func (n *tsnetNode) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.srv == nil {
		return nil
	}
	err := n.srv.Close()
	os.RemoveAll(n.dir)
	n.srv, n.dir = nil, ""
	return err
}

// connectViaTailnet logs in to the tailnet before each database attempt
// (a no-op once up) and closes the node after the PO pool.
func connectViaTailnet(ctx context.Context, log *slog.Logger, url string, node tailnet,
	connectFn func(context.Context, string, DialFunc) (*Warehouse, error), initialBackoff, maxBackoff time.Duration) (*Lazy, error) {
	l, err := connectOrRetry(ctx, log, func(c context.Context) (*Warehouse, error) {
		if err := node.Up(c); err != nil {
			return nil, err
		}
		return connectFn(c, url, node.Dial)
	}, initialBackoff, maxBackoff)
	if err != nil {
		node.Close()
		return nil, err
	}
	l.closeExtra = func() { node.Close() }
	return l, nil
}

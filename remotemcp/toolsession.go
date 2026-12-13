package remotemcp

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	mcp "github.com/daltoniam/switchboard"
)

const (
	toolFetchTimeout = 30 * time.Second
	toolRetryAfter   = time.Minute
)

// ToolSession is one remote MCP client and the tool list its server offers,
// for adapters whose signed-in tools come from the server (Panther, Metabase).
// Search, health checks, and calls share one background fetch, so concurrent
// callers make one ListTools call and a failed fetch is retried at most once
// a minute.
type ToolSession struct {
	remote mcp.Integration
	origin string

	lifetime context.Context
	stop     context.CancelFunc
	fetches  sync.WaitGroup

	mu       sync.Mutex
	tools    []mcp.ToolDefinition
	known    bool
	fetching bool
	// fetchDone is closed when the running background fetch ends.
	fetchDone     chan struct{}
	fetchFailedAt time.Time
	fetchErr      error
	// toolsGen changes when the list is reset, so a fetch that started for
	// an older login does not store its result.
	toolsGen uint64
	// servedWithout records that a caller went ahead without the list; the
	// next stored list then calls onListed.
	servedWithout bool
	onListed      func()
}

// NewToolSession wraps remote, served from origin. onListed, when set, runs
// once in its own goroutine when a list arrives after ToolsOrMarkMissing
// returned without it, so search can reindex.
func NewToolSession(remote mcp.Integration, origin string, onListed func()) *ToolSession {
	// #nosec G118 -- stop is called by End when the session is replaced or
	// the adapter closes.
	lifetime, stop := context.WithCancel(context.Background())
	return &ToolSession{remote: remote, origin: origin, lifetime: lifetime, stop: stop, onListed: onListed}
}

// Remote is the wrapped client.
func (s *ToolSession) Remote() mcp.Integration { return s.remote }

// Origin is the server origin the session was built for.
func (s *ToolSession) Origin() string { return s.origin }

// Cached returns the tool list and whether it is known yet.
func (s *ToolSession) Cached() ([]mcp.ToolDefinition, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tools, s.known
}

// ToolsOrMarkMissing returns the known list, or records under the same lock
// that the caller is going ahead without it, so a list stored at any later
// moment still calls onListed.
func (s *ToolSession) ToolsOrMarkMissing() []mcp.ToolDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.known {
		s.servedWithout = true
	}
	return s.tools
}

// ResetTools forgets the list, for a new login that may carry different
// consent.
func (s *ToolSession) ResetTools() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tools, s.known, s.fetching, s.fetchFailedAt, s.fetchErr = nil, false, false, time.Time{}, nil
	s.toolsGen++
}

// StartFetch starts a background tool list fetch unless one is running, the
// list is known, the session ended, or a fetch failed within toolRetryAfter.
// It returns a channel closed when the running fetch ends, or nil when
// there is nothing to wait for.
func (s *ToolSession) StartFetch() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetching {
		return s.fetchDone
	}
	if s.known || s.lifetime.Err() != nil || (!s.fetchFailedAt.IsZero() && time.Since(s.fetchFailedAt) < toolRetryAfter) {
		return nil
	}
	s.fetching = true
	done := make(chan struct{})
	s.fetchDone = done
	// The generation is taken here, under the lock that schedules the
	// fetch, so a reset before the goroutine runs still invalidates it.
	generation := s.toolsGen
	s.fetches.Add(1)
	go func() {
		defer s.fetches.Done()
		defer close(done)
		ctx, cancel := context.WithTimeout(s.lifetime, toolFetchTimeout)
		defer cancel()
		s.fetchTools(ctx, generation)
	}()
	return done
}

func (s *ToolSession) listTools(ctx context.Context) ([]mcp.ToolDefinition, error) {
	lister, ok := s.remote.(ToolLister)
	if !ok {
		return nil, fmt.Errorf("remote MCP client cannot list tools")
	}
	return lister.ListTools(ctx)
}

// fetchTools stores the listing for generation, or its failure, unless the
// list was reset meanwhile.
func (s *ToolSession) fetchTools(ctx context.Context, generation uint64) {
	listed, err := s.listTools(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolsGen != generation {
		return
	}
	s.fetching = false
	if err != nil {
		s.fetchFailedAt, s.fetchErr = time.Now(), err
		return
	}
	s.tools, s.known, s.fetchErr = slices.Clone(listed), true, nil
	if s.servedWithout && s.onListed != nil {
		s.servedWithout = false
		// Asynchronous, because reindexing reads the tools again.
		go s.onListed()
	}
}

// Await waits, at most until ctx ends, for the shared background fetch when
// the list is not known yet. It returns why the list is still unknown.
func (s *ToolSession) Await(ctx context.Context) error {
	if _, known := s.Cached(); known {
		return nil
	}
	if done := s.StartFetch(); done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.known:
		return nil
	case s.fetchErr != nil:
		return s.fetchErr
	default:
		return fmt.Errorf("the tool list is not available yet")
	}
}

// Lists reports whether the known list has a tool named name.
func (s *ToolSession) Lists(name mcp.ToolName) bool {
	tools, _ := s.Cached()
	return slices.ContainsFunc(tools, func(t mcp.ToolDefinition) bool { return t.Name == name })
}

// Ended reports whether End has been called.
func (s *ToolSession) Ended() bool { return s.lifetime.Err() != nil }

// End cancels the session's tool fetches, waits for them, and closes the
// client. It is nil-safe so callers can end whatever session they detached.
func (s *ToolSession) End() error {
	if s == nil {
		return nil
	}
	// Stopping under s.mu orders it with StartFetch's check, so no fetch is
	// added after Wait starts.
	s.mu.Lock()
	s.stop()
	s.mu.Unlock()
	s.fetches.Wait()
	return CloseIntegration(s.remote)
}

// CloseIntegration closes i when it holds resources.
func CloseIntegration(i mcp.Integration) error {
	if closer, ok := i.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

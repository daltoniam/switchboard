package diagram

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubBrowser struct {
	mu       sync.Mutex
	sessions int
	pages    []*stubPage
	evaluate func(p *stubPage, expression string, args ...any) (any, error)
}

func (b *stubBrowser) NewSession(context.Context) (mcp.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sessions++
	return &stubSession{browser: b}, nil
}

func (b *stubBrowser) Close() error { return nil }

type stubSession struct{ browser *stubBrowser }

func (s *stubSession) AddCookies(context.Context, []mcp.BrowserCookie) error { return nil }
func (s *stubSession) Close() error                                          { return nil }
func (s *stubSession) NewPage(context.Context) (mcp.BrowserPage, error) {
	p := &stubPage{browser: s.browser, closed: make(chan struct{})}
	s.browser.mu.Lock()
	s.browser.pages = append(s.browser.pages, p)
	s.browser.mu.Unlock()
	return p, nil
}

type stubPage struct {
	browser   *stubBrowser
	closed    chan struct{}
	closeOnce sync.Once
}

func (p *stubPage) Navigate(context.Context, string) error             { return nil }
func (p *stubPage) Fill(context.Context, string, string) error         { return nil }
func (p *stubPage) Click(context.Context, string) error                { return nil }
func (p *stubPage) SelectOption(context.Context, string, string) error { return nil }
func (p *stubPage) InnerText(context.Context, string) (string, error)  { return "", nil }
func (p *stubPage) InnerHTML(context.Context, string) (string, error)  { return "", nil }
func (p *stubPage) Content(context.Context) (string, error)            { return "", nil }
func (p *stubPage) WaitForSelector(context.Context, string) error      { return nil }
func (p *stubPage) Screenshot(context.Context) ([]byte, error)         { return nil, nil }
func (p *stubPage) ScreenshotElement(context.Context, string) ([]byte, error) {
	return nil, errors.New("no capture in stub")
}
func (p *stubPage) Evaluate(_ context.Context, expression string, args ...any) (any, error) {
	return p.browser.evaluate(p, expression, args...)
}
func (p *stubPage) Close() error {
	p.closeOnce.Do(func() { close(p.closed) })
	return nil
}

func TestChromiumRenderer_TimeoutClosesTabAndRecovers(t *testing.T) {
	var hang atomic.Bool
	hang.Store(true)
	started := make(chan struct{})
	release := make(chan struct{})
	browser := &stubBrowser{}
	browser.evaluate = func(p *stubPage, expression string, _ ...any) (any, error) {
		if expression == setupScript {
			return true, nil
		}
		if hang.Load() {
			close(started)
			select {
			case <-p.closed:
			case <-release:
			}
			return nil, errors.New("target closed")
		}
		return map[string]any{"error": "Parse error on line 4:\nbad", "line": float64(4)}, nil
	}
	renderer := NewChromiumRenderer(browser)
	defer func() {
		close(release)
		_ = renderer.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := renderer.Render(ctx, "graph TD", ThemeLight); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("render did not reach evaluation")
	}
	cancel()
	var err error
	select {
	case err = <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("canceled render did not return")
	}
	select {
	case <-browser.pages[0].closed:
	case <-time.After(time.Second):
		t.Fatal("timed out render must close the tab")
	}

	hang.Store(false)
	_, err = renderer.Render(context.Background(), "graph TD", ThemeDark)
	var verr *ValidationError
	require.ErrorAs(t, err, &verr)
	assert.Equal(t, 4, verr.Line)
	assert.Equal(t, 2, browser.sessions, "a fresh tab is opened after a timeout")

	_, err = renderer.Render(context.Background(), "graph TD", ThemeDark)
	require.ErrorAs(t, err, &verr)
	require.Len(t, browser.pages, 2, "validation errors keep the warm tab")
	select {
	case <-browser.pages[1].closed:
		t.Fatal("validation error closed the warm tab")
	default:
	}

	require.NoError(t, renderer.Close())
	require.NoError(t, renderer.Close())
	_, err = renderer.Render(context.Background(), "graph TD", ThemeDark)
	assert.ErrorContains(t, err, "closed")
}

func TestChromiumRenderer_NoBrowser(t *testing.T) {
	_, err := NewChromiumRenderer(nil).Render(context.Background(), "graph TD", ThemeLight)
	assert.ErrorContains(t, err, "no browser")
}

func TestChromiumRenderer_QueuedRenderObservesDeadline(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	browser := &stubBrowser{evaluate: func(_ *stubPage, expression string, _ ...any) (any, error) {
		if expression == setupScript {
			return true, nil
		}
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		return map[string]any{"error": "invalid"}, nil
	}}
	renderer := NewChromiumRenderer(browser)
	defer func() { _ = renderer.Close() }()
	active := make(chan struct{})
	go func() { defer close(active); _, _ = renderer.Render(context.Background(), "graph TD", ThemeLight) }()
	defer close(release)
	select {
	case <-started:
	case <-active:
		t.Fatal("active render exited before evaluation")
	case <-time.After(5 * time.Second):
		t.Fatal("active render did not reach evaluation")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	queued := make(chan error, 1)
	go func() { _, err := renderer.Render(ctx, "graph TD", ThemeLight); queued <- err }()
	select {
	case err := <-queued:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(time.Second):
		t.Error("queued render did not observe its deadline")
	}
}

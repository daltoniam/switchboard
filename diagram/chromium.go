package diagram

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	_ "image/png" // register the PNG decoder for image.DecodeConfig
	"io"
	"sync"
	"time"

	mcp "github.com/daltoniam/switchboard"
)

//go:embed assets/mermaid.min.js.gz
var mermaidGzip []byte

//go:embed assets/setup.js
var setupScript string

//go:embed assets/render.js
var renderScript string

var (
	mermaidOnce   sync.Once
	mermaidSource string
	mermaidErr    error
)

func mermaidLibrary() (string, error) {
	mermaidOnce.Do(func() {
		zr, err := gzip.NewReader(bytes.NewReader(mermaidGzip))
		if err != nil {
			mermaidErr = fmt.Errorf("diagram: open bundled mermaid: %w", err)
			return
		}
		data, err := io.ReadAll(zr)
		if err != nil {
			mermaidErr = fmt.Errorf("diagram: read bundled mermaid: %w", err)
			return
		}
		mermaidSource = string(data)
	})
	return mermaidSource, mermaidErr
}

// installHint tells users how to get the headless browser diagrams render in.
const installHint = "install Chromium with `go run github.com/mxschmitt/playwright-go/cmd/playwright install chromium`"

const (
	// DefaultRenderTimeout bounds one render when the caller's context has
	// no deadline.
	DefaultRenderTimeout = 30 * time.Second
	renderScale          = 2.0
	renderMaxSide        = 8000
	renderPadding        = 16
)

// ChromiumRenderer renders Mermaid diagrams with the bundled mermaid.js in a
// headless browser tab. The tab is kept between renders so mermaid.js loads
// once; renders are serialized.
type ChromiumRenderer struct {
	browser mcp.BrowserService
	timeout time.Duration

	gate    chan struct{}
	session mcp.BrowserSession
	page    mcp.BrowserPage
	loaded  bool
	closed  bool
}

// NewChromiumRenderer returns a renderer that opens tabs in browser.
func NewChromiumRenderer(browser mcp.BrowserService) *ChromiumRenderer {
	return &ChromiumRenderer{browser: browser, timeout: DefaultRenderTimeout, gate: make(chan struct{}, 1)}
}

// Render validates source and renders it to a PNG. Invalid Mermaid text
// returns a *ValidationError.
func (r *ChromiumRenderer) Render(ctx context.Context, source string, theme Theme) (*Rendered, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.timeout)
		defer cancel()
	}
	if theme != ThemeDark {
		theme = ThemeLight
	}

	select {
	case r.gate <- struct{}{}:
		defer func() { <-r.gate }()
	case <-ctx.Done():
		return nil, fmt.Errorf("diagram: waiting to render: %w", ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.closed {
		return nil, errors.New("diagram: renderer closed")
	}

	page, err := r.ensurePageLocked(ctx)
	if err != nil {
		return nil, err
	}
	needsSetup := !r.loaded

	type outcome struct {
		rendered *Rendered
		err      error
	}
	done := make(chan outcome, 1)
	go func() {
		if needsSetup {
			if err := loadMermaid(ctx, page); err != nil {
				done <- outcome{err: err}
				return
			}
		}
		rendered, err := renderOnPage(ctx, page, source, theme)
		done <- outcome{rendered: rendered, err: err}
	}()

	select {
	case out := <-done:
		var verr *ValidationError
		if out.err != nil && !errors.As(out.err, &verr) {
			r.resetLocked()
			return nil, out.err
		}
		r.loaded = true
		return out.rendered, out.err
	case <-ctx.Done():
		// Closing the tab aborts the in-flight evaluation; the next render
		// opens a fresh one.
		r.resetLocked()
		return nil, fmt.Errorf("diagram: render timed out: %w", ctx.Err())
	}
}

func (r *ChromiumRenderer) ensurePageLocked(ctx context.Context) (mcp.BrowserPage, error) {
	if r.page != nil {
		return r.page, nil
	}
	if r.browser == nil {
		return nil, errors.New("diagram: no browser available to render diagrams; " + installHint)
	}
	session, err := r.browser.NewSession(ctx)
	if err != nil {
		return nil, fmt.Errorf("diagram: start browser (%s): %w", installHint, err)
	}
	page, err := session.NewPage(ctx)
	if err != nil {
		_ = session.Close()
		return nil, fmt.Errorf("diagram: open browser tab: %w", err)
	}
	r.session = session
	r.page = page
	r.loaded = false
	return page, nil
}

func loadMermaid(ctx context.Context, page mcp.BrowserPage) error {
	library, err := mermaidLibrary()
	if err != nil {
		return err
	}
	loaded, err := page.Evaluate(ctx, setupScript, library)
	if err != nil {
		return fmt.Errorf("diagram: load mermaid: %w", err)
	}
	if ok, _ := loaded.(bool); !ok {
		return errors.New("diagram: mermaid did not load in the browser")
	}
	return nil
}

func renderOnPage(ctx context.Context, page mcp.BrowserPage, source string, theme Theme) (*Rendered, error) {
	raw, err := page.Evaluate(ctx, renderScript, map[string]any{
		"source":  source,
		"theme":   string(theme),
		"scale":   renderScale,
		"maxSide": renderMaxSide,
		"padding": renderPadding,
	})
	if err != nil {
		return nil, fmt.Errorf("diagram: render: %w", err)
	}
	out, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("diagram: unexpected render result %T", raw)
	}
	if msg, _ := out["error"].(string); msg != "" {
		return nil, &ValidationError{Message: msg, Line: toInt(out["line"])}
	}
	png, err := page.ScreenshotElement(ctx, "#frame")
	if err != nil {
		return nil, fmt.Errorf("diagram: capture: %w", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(png))
	if err != nil {
		return nil, fmt.Errorf("diagram: decode capture: %w", err)
	}
	return &Rendered{PNG: png, Width: cfg.Width, Height: cfg.Height}, nil
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func (r *ChromiumRenderer) resetLocked() {
	if r.page != nil {
		_ = r.page.Close()
		r.page = nil
	}
	if r.session != nil {
		_ = r.session.Close()
		r.session = nil
	}
	r.loaded = false
}

// Close releases the browser tab. It is safe to call more than once.
func (r *ChromiumRenderer) Close() error {
	r.gate <- struct{}{}
	defer func() { <-r.gate }()
	r.closed = true
	r.resetLocked()
	return nil
}

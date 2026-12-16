package webfetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/netpolicy"
)

var _ mcp.Integration = (*webfetch)(nil)
var _ mcp.MarkdownIntegration = (*webfetch)(nil)

const (
	maxTimeout  = 30
	defTimeout  = 10
	maxRedirect = 5
	maxURL      = 4096
	maxBody     = 40_000 // bytes per page, leaving room for metadata under the MCP limit
	maxSource   = 1 << 20
	userAgent   = "switchboard-mcp/1.0 (web_fetch; +https://github.com/daltoniam/switchboard)"
)

type webfetch struct {
	client           *http.Client
	allowPrivateAddr bool // testing only: bypass private address check
}

func New() mcp.Integration {
	// The shared transport checks resolved addresses at dial time, including on redirects.
	w := &webfetch{client: netpolicy.NewUserHTTPClient(netpolicy.UserHTTPClientConfig{
		Timeout: defTimeout * time.Second,
	})}
	w.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirect {
			return fmt.Errorf("too many redirects (max %d)", maxRedirect)
		}
		req.Close = true
		return w.validateURL(req.URL)
	}
	return w
}

func (w *webfetch) Name() string { return "web" }

func (w *webfetch) Configure(_ context.Context, _ mcp.Credentials) error { return nil }

func (w *webfetch) Tools() []mcp.ToolDefinition { return tools }

func (w *webfetch) Execute(ctx context.Context, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	fn, ok := dispatch[toolName]
	if !ok {
		return mcp.ErrResult(fmt.Errorf("unknown tool: %s", toolName))
	}
	return fn(ctx, w, args)
}

func (w *webfetch) Healthy(_ context.Context) bool { return true }

type handlerFunc func(ctx context.Context, w *webfetch, args map[string]any) (*mcp.ToolResult, error)

var dispatch = map[mcp.ToolName]handlerFunc{
	"web_fetch": fetchURL,
}

func (w *webfetch) validateURL(u *url.URL) error {
	switch {
	case u.Scheme != "https":
		return errors.New("only https:// URLs are supported")
	case u.Hostname() == "":
		return errors.New("URL must include a host")
	case u.User != nil:
		return errors.New("URL must not contain credentials")
	case len(u.String()) > maxURL:
		return fmt.Errorf("URL exceeds %d bytes", maxURL)
	case !w.allowPrivateAddr && netpolicy.HostDisallowed(u.Hostname()):
		return errors.New("requests to private/local addresses are not allowed")
	}
	return nil
}

func fetchURL(ctx context.Context, w *webfetch, args map[string]any) (*mcp.ToolResult, error) {
	r := mcp.NewArgs(args)
	rawURL := strings.TrimSpace(r.Str("url"))
	timeout := r.Int("timeout")
	start := r.Int("start_index")
	length := r.Int("max_length")
	if err := r.Err(); err != nil {
		return mcp.ErrResult(errors.New(shortLine(err.Error())))
	}
	// Args.Int also accepts JSON floats; rounding an offset would repeat text.
	for _, key := range []string{"start_index", "max_length"} {
		if v, ok := args[key].(float64); ok && v != float64(int(v)) {
			return mcp.ErrResult(fmt.Errorf("%s must be an integer", key))
		}
	}
	if rawURL == "" {
		return mcp.ErrResult(errors.New("error: url parameter is required"))
	}
	if timeout <= 0 {
		timeout = defTimeout
	}
	if start < 0 || start >= maxSource {
		return mcp.ErrResult(fmt.Errorf("start_index must be between 0 and %d", maxSource-1))
	}
	if args["max_length"] == nil {
		length = maxBody
	}
	if length < 1 || length > maxBody {
		return mcp.ErrResult(fmt.Errorf("max_length must be between 1 and %d", maxBody))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return mcp.ErrResult(errors.New("error: invalid URL"))
	}
	if err := w.validateURL(req.URL); err != nil {
		return mcp.ErrResult(err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html, text/plain, application/json, text/markdown, */*;q=0.8")
	req.Close = true // Do not retain idle connections to arbitrary sites.

	duration := time.Duration(min(timeout, maxTimeout)) * time.Second
	doc, err := w.fetch(req, duration)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return mcp.ErrResult(fmt.Errorf("request timed out after %s", duration))
		}
		return mcp.ErrResult(errors.New(shortLine(err.Error())))
	}
	page, err := doc.page(start, length)
	if err != nil {
		return mcp.ErrResult(err)
	}
	return &mcp.ToolResult{Data: string(page)}, nil
}

func (w *webfetch) fetch(req *http.Request, timeout time.Duration) (document, error) {
	ctx, cancel := context.WithTimeout(req.Context(), timeout)
	defer cancel()
	client := *w.client
	client.Timeout = 0 // Use one observable deadline across redirects and body reads.
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		// Avoid echoing the URL (including query parameters) in failures.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return document{}, fmt.Errorf("error fetching URL: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return document{}, fmt.Errorf("error: HTTP %d — %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	doc, err := readDocument(resp)
	// A transport can report EOF rather than a read error on cancellation.
	if ctx.Err() != nil {
		return document{}, ctx.Err()
	}
	return doc, err
}

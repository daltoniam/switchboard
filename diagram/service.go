package diagram

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	mcp "github.com/daltoniam/switchboard"
)

// Service validates, renders, stores, and displays Mermaid diagrams.
type Service struct {
	store      *Store
	renderer   Renderer
	opener     Opener
	appearance func(context.Context) Theme
	settings   func() mcp.DiagramsConfig
	baseURL    string
	now        func() time.Time
}

// Option configures a Service.
type Option func(*Service)

// WithOpener replaces the system opener.
func WithOpener(o Opener) Option { return func(s *Service) { s.opener = o } }

// WithAppearance replaces host light/dark detection.
func WithAppearance(fn func(context.Context) Theme) Option {
	return func(s *Service) { s.appearance = fn }
}

// WithBaseURL sets the address Switchboard's web UI is served on, such as
// "http://127.0.0.1:3847". Without it, the url output mode is unavailable.
func WithBaseURL(base string) Option {
	return func(s *Service) { s.baseURL = strings.TrimRight(base, "/") }
}

// WithClock replaces time.Now.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService returns a Service. settings is read on every call so changes
// made in the web UI apply immediately; nil uses the defaults.
func NewService(store *Store, renderer Renderer, settings func() mcp.DiagramsConfig, opts ...Option) *Service {
	s := &Service{
		store:      store,
		renderer:   renderer,
		opener:     NewSystemOpener(),
		appearance: DetectAppearance,
		settings:   settings,
		now:        time.Now,
	}
	if s.settings == nil {
		s.settings = func() mcp.DiagramsConfig { return mcp.DiagramsConfig{} }
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Store returns the diagram history store.
func (s *Service) Store() *Store { return s.store }

// Settings returns the current diagram settings.
func (s *Service) Settings() mcp.DiagramsConfig { return s.settings() }

// URLAvailable reports whether diagrams can be returned as links.
func (s *Service) URLAvailable() bool { return s.baseURL != "" }

// ImageURL returns the link to a stored diagram's PNG, or "" when no base
// URL is configured.
func (s *Service) ImageURL(id string) string {
	if s.baseURL == "" {
		return ""
	}
	return s.baseURL + ImagePath(id)
}

// ImagePath returns the web UI path serving a diagram's PNG.
func ImagePath(id string) string {
	return "/diagrams/" + url.PathEscape(id) + "/image.png"
}

// Display validates and renders req, stores the result in the history, and
// delivers it as requested. Invalid Mermaid text returns a
// *ValidationError; invalid arguments return a *RequestError.
func (s *Service) Display(ctx context.Context, req Request) (*Result, error) {
	source := strings.TrimSpace(req.Source)
	switch {
	case source == "":
		return nil, &RequestError{Message: "mermaid source is required"}
	case len(source) > MaxSourceBytes:
		return nil, &RequestError{Message: fmt.Sprintf("mermaid source is %d bytes; the limit is %d", len(source), MaxSourceBytes)}
	case !utf8.ValidString(source):
		return nil, &RequestError{Message: "mermaid source must be valid UTF-8"}
	}
	output, err := ParseOutput(string(req.Output))
	if err != nil {
		return nil, err
	}
	theme, err := ParseTheme(string(req.Theme))
	if err != nil {
		return nil, err
	}
	if output == OutputURL && s.baseURL == "" {
		return nil, &RequestError{Message: "output \"url\" needs Switchboard's web UI, which is not running (stdio mode); use \"inline\" or \"open\""}
	}
	if theme == ThemeAuto {
		theme = s.appearance(ctx)
	}

	rendered, err := s.renderer.Render(ctx, source, theme)
	if err != nil {
		return nil, err
	}

	id, err := NewID()
	if err != nil {
		return nil, err
	}
	rec := Record{
		ID:        id,
		Title:     strings.TrimSpace(req.Title),
		Source:    source,
		Theme:     theme,
		Output:    output,
		Width:     rendered.Width,
		Height:    rendered.Height,
		Bytes:     len(rendered.PNG),
		CreatedAt: s.now().UTC(),
	}
	path, err := s.store.Save(rec, rendered.PNG)
	if err != nil {
		return nil, err
	}
	if _, err := s.Prune(); err != nil {
		log.Printf("diagram: prune history: %v", err)
	}

	result := &Result{Record: rec, Path: path, URL: s.ImageURL(id)}
	switch output {
	case OutputInline:
		result.PNG = rendered.PNG
	case OutputOpen:
		if err := s.opener.Open(ctx, path, s.settings().OpenCommand); err != nil {
			return nil, fmt.Errorf("diagram %s was rendered and saved to %s but could not be opened: %w", id, path, err)
		}
	}
	return result, nil
}

// Open shows a stored diagram in the configured viewer.
func (s *Service) Open(ctx context.Context, id string) error {
	path, err := s.store.PNGPath(id)
	if err != nil {
		return err
	}
	return s.opener.Open(ctx, path, s.settings().OpenCommand)
}

// Prune deletes diagrams older than the retention period and returns how
// many were removed. Nothing is removed when diagrams are kept forever.
func (s *Service) Prune() (int, error) {
	days := s.settings().EffectiveRetentionDays()
	if days <= 0 {
		return 0, nil
	}
	cutoff := s.now().Add(-time.Duration(days) * 24 * time.Hour)
	return s.store.PruneBefore(cutoff)
}

// StartPruner prunes the history now and then every interval until ctx is
// cancelled.
func (s *Service) StartPruner(ctx context.Context, interval time.Duration) {
	prune := func() {
		if n, err := s.Prune(); err != nil {
			log.Printf("diagram: prune history: %v", err)
		} else if n > 0 {
			log.Printf("diagram: removed %d diagram(s) past retention", n)
		}
	}
	prune()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				prune()
			}
		}
	}()
}

// IsUserError reports whether err was caused by the caller's input (invalid
// Mermaid text or arguments) rather than a Switchboard failure.
func IsUserError(err error) bool {
	var verr *ValidationError
	var rerr *RequestError
	return errors.As(err, &verr) || errors.As(err, &rerr)
}

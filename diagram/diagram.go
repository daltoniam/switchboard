// Package diagram validates and renders Mermaid diagrams to PNG, keeps a
// history of rendered diagrams on disk, and shows them to the user.
//
// The Service is the entry point. It depends on three ports: a Renderer that
// turns Mermaid text into a PNG (ChromiumRenderer in production), an Opener
// that shows a file in a desktop app (SystemOpener), and an appearance
// detector that reports whether the host prefers light or dark mode.
package diagram

import (
	"context"
	"fmt"
	"time"
)

// Theme selects the colour scheme a diagram is rendered with.
type Theme string

const (
	// ThemeAuto follows the host system's light or dark mode preference.
	ThemeAuto  Theme = "auto"
	ThemeLight Theme = "light"
	ThemeDark  Theme = "dark"
)

// Output selects how a rendered diagram is delivered to the caller.
type Output string

const (
	// OutputOpen opens the PNG in the desktop's default app (or the
	// configured override).
	OutputOpen Output = "open"
	// OutputInline returns the PNG bytes to the caller.
	OutputInline Output = "inline"
	// OutputURL returns a link to the copy served by Switchboard.
	OutputURL Output = "url"
)

// MaxSourceBytes caps the Mermaid text accepted for one diagram.
const MaxSourceBytes = 100 * 1024

// Request describes one diagram to render and display.
type Request struct {
	Source string
	Title  string
	Output Output
	Theme  Theme
}

// Record is the stored metadata for one rendered diagram.
type Record struct {
	ID        string    `json:"id"`
	Title     string    `json:"title,omitempty"`
	Source    string    `json:"source"`
	Theme     Theme     `json:"theme"`
	Output    Output    `json:"output"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	Bytes     int       `json:"bytes"`
	CreatedAt time.Time `json:"created_at"`
}

// Result is the outcome of a successful Display call.
type Result struct {
	Record Record
	PNG    []byte
	Path   string
	URL    string
}

// Rendered is a PNG produced by a Renderer.
type Rendered struct {
	PNG    []byte
	Width  int
	Height int
}

// Renderer validates Mermaid text and renders it to a PNG. Invalid text must
// produce a *ValidationError so callers can tell it apart from render
// infrastructure failures.
type Renderer interface {
	Render(ctx context.Context, source string, theme Theme) (*Rendered, error)
}

// Opener shows a file in a desktop app. command overrides the system default
// app when non-empty.
type Opener interface {
	Open(ctx context.Context, path, command string) error
}

// ValidationError reports Mermaid text that failed to parse.
type ValidationError struct {
	Message string
	// Line is the 1-based source line of the error, or 0 when unknown.
	Line int
}

func (e *ValidationError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("invalid mermaid diagram (line %d): %s", e.Line, e.Message)
	}
	return "invalid mermaid diagram: " + e.Message
}

// RequestError reports a Display request with invalid arguments.
type RequestError struct {
	Message string
}

func (e *RequestError) Error() string { return e.Message }

// ParseOutput converts a caller-supplied output mode. Empty means OutputOpen.
func ParseOutput(raw string) (Output, error) {
	switch Output(raw) {
	case "":
		return OutputOpen, nil
	case OutputOpen, OutputInline, OutputURL:
		return Output(raw), nil
	}
	return "", &RequestError{Message: fmt.Sprintf("output must be one of open, inline, or url (got %q)", raw)}
}

// ParseTheme converts a caller-supplied theme. Empty means ThemeAuto.
func ParseTheme(raw string) (Theme, error) {
	switch Theme(raw) {
	case "":
		return ThemeAuto, nil
	case ThemeAuto, ThemeLight, ThemeDark:
		return Theme(raw), nil
	}
	return "", &RequestError{Message: fmt.Sprintf("theme must be one of auto, light, or dark (got %q)", raw)}
}

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	playwright "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
)

// uiLinkPlaywrightCache points the isolated HOME's cache at the real one so
// the development binary finds the installed Chromium it renders diagrams in.
func uiLinkPlaywrightCache(t *testing.T) func(home string) {
	return func(home string) {
		t.Helper()
		realHome, err := os.UserHomeDir()
		require.NoError(t, err)
		relative := ".cache"
		switch runtime.GOOS {
		case "darwin":
			relative = filepath.Join("Library", "Caches")
		case "windows":
			relative = filepath.Join("AppData", "Local")
		}
		target := filepath.Join(home, relative)
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.Symlink(filepath.Join(realHome, relative), target))
	}
}

func uiDiagramSession(t *testing.T, app *uiApp) *mcpsdk.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "ui-acceptance", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{Endpoint: app.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func uiDisplayMermaid(t *testing.T, session *mcpsdk.ClientSession, args map[string]any) (*mcpsdk.CallToolResult, map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "display_mermaid", Arguments: args})
	require.NoError(t, err)
	require.NotEmpty(t, result.Content)
	text, ok := result.Content[0].(*mcpsdk.TextContent)
	require.True(t, ok)
	if result.IsError {
		return result, map[string]any{"error": text.Text}
	}
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(text.Text), &body), text.Text)
	return result, body
}

func TestUIDiagrams(t *testing.T) {
	app := newUIApp(t, uiLinkPlaywrightCache(t))
	page := uiPage(t)

	uiNavigate(t, page, app.URL+"/diagrams")
	uiText(t, page.Locator("main"), "No diagrams yet")
	current, err := page.Locator(`[aria-current="page"]`).GetAttribute("href")
	require.NoError(t, err)
	require.Equal(t, "/diagrams", current)
	days, err := page.Locator("#retention_days").InputValue()
	require.NoError(t, err)
	require.Equal(t, "30", days, "default retention is 30 days")

	// A harmless viewer override proves "open" runs the configured command
	// instead of the desktop's default app.
	require.NoError(t, page.Locator("#retention_days").Fill("14"))
	require.NoError(t, page.Locator("#open_command").Fill("touch {file}.opened"))
	require.NoError(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Save", Exact: playwright.Bool(true)}).Click())
	uiText(t, page.Locator("body"), "Diagram settings saved.")

	session := uiDiagramSession(t, app)
	tools, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	require.Contains(t, names, "display_mermaid")

	result, body := uiDisplayMermaid(t, session, map[string]any{"mermaid": "flowchart LR\n  A --> B\n  B --> {oops"})
	require.True(t, result.IsError)
	require.Contains(t, body["error"], "line 3")

	result, body = uiDisplayMermaid(t, session, map[string]any{
		"mermaid": "flowchart LR\n  Agent -->|display_mermaid| Switchboard --> PNG",
		"title":   "Inline dark",
		"output":  "inline",
		"theme":   "dark",
	})
	require.False(t, result.IsError, body)
	require.Len(t, result.Content, 2)
	image, ok := result.Content[1].(*mcpsdk.ImageContent)
	require.True(t, ok)
	require.Equal(t, "image/png", image.MIMEType)
	config, err := png.DecodeConfig(bytes.NewReader(image.Data))
	require.NoError(t, err)
	require.Equal(t, float64(config.Width), body["width"])

	_, body = uiDisplayMermaid(t, session, map[string]any{
		"mermaid": "sequenceDiagram\n  Agent->>Switchboard: display_mermaid\n  Switchboard-->>Agent: url",
		"title":   "Hosted link",
		"output":  "url",
	})
	link, _ := body["url"].(string)
	require.Equal(t, app.URL+"/diagrams/"+body["id"].(string)+"/image.png", link)
	response, err := http.Get(link)
	require.NoError(t, err)
	hosted, err := io.ReadAll(response.Body)
	require.NoError(t, response.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "image/png", response.Header.Get("Content-Type"))
	_, err = png.DecodeConfig(bytes.NewReader(hosted))
	require.NoError(t, err)

	_, body = uiDisplayMermaid(t, session, map[string]any{
		"mermaid": "pie title Outputs\n  \"open\" : 1\n  \"inline\" : 1\n  \"url\" : 1",
		"title":   "Opened locally",
	})
	require.Equal(t, true, body["opened"])
	opened := body["path"].(string) + ".opened"
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(opened)
		return statErr == nil
	}, 10*time.Second, 100*time.Millisecond, "the configured open command must run")

	uiNavigate(t, page, app.URL+"/diagrams")
	uiText(t, page.Locator("main"), "3 diagrams")
	items := page.Locator("#diagram-history li")
	count, err := items.Count()
	require.NoError(t, err)
	require.Equal(t, 3, count)
	uiText(t, items.First(), "Opened locally")
	uiCapture(t, page, "diagrams-desktop")

	require.NoError(t, items.Nth(1).Locator("a").Click())
	uiText(t, page.Locator("#diagram-source"), "Agent->>Switchboard: display_mermaid")
	_, err = page.WaitForFunction(`() => (document.getElementById("diagram-image")?.naturalWidth ?? 0) > 0`, nil)
	require.NoError(t, err, "detail page must load the PNG")
	uiCapture(t, page, "diagram-detail-desktop")
	require.NoError(t, page.SetViewportSize(390, 844))
	uiCapture(t, page, "diagram-detail-mobile")
	require.NoError(t, page.SetViewportSize(1280, 900))

	page.OnDialog(func(dialog playwright.Dialog) { _ = dialog.Accept() })
	require.NoError(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Delete", Exact: playwright.Bool(true)}).Click())
	uiText(t, page.Locator("body"), "Diagram deleted.")
	count, err = page.Locator("#diagram-history li").Count()
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.NoError(t, page.SetViewportSize(390, 844))
	uiCapture(t, page, "diagrams-mobile")
	require.NoError(t, page.SetViewportSize(1280, 900))
	uiDiagramImagesLoaded(t, page)

	app.restart()
	uiNavigate(t, page, app.URL+"/diagrams")
	count, err = page.Locator("#diagram-history li").Count()
	require.NoError(t, err)
	require.Equal(t, 2, count, "history survives a restart")
	days, err = page.Locator("#retention_days").InputValue()
	require.NoError(t, err)
	require.Equal(t, "14", days)
	command, err := page.Locator("#open_command").InputValue()
	require.NoError(t, err)
	require.Equal(t, "touch {file}.opened", command)

	require.NoError(t, page.Locator(`input[name="retention"][value="forever"]`).Check())
	require.NoError(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Save", Exact: playwright.Bool(true)}).Click())
	uiText(t, page.Locator("body"), "Diagram settings saved.")
	forever, err := page.Locator(`input[name="retention"][value="forever"]`).IsChecked()
	require.NoError(t, err)
	require.True(t, forever)
	uiDiagramImagesLoaded(t, page)
}

// uiDiagramImagesLoaded waits for lazy history thumbnails before the server
// stops; the restarted server's cleanup runs before the browser closes, so
// a thumbnail still loading would be refused and fail the test.
func uiDiagramImagesLoaded(t *testing.T, page playwright.Page) {
	t.Helper()
	_, err := page.WaitForFunction(`() => [...document.images].every((img) => img.complete && img.naturalWidth > 0)`, nil)
	require.NoError(t, err, "diagram thumbnails must finish loading before the server stops")
}

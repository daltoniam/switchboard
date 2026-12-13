package web

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	playwright "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const uiRedmineIssue = `{"id":42,"subject":"UI release readiness","project":{"id":7,"name":"UI project"},"tracker":{"id":1,"name":"Bug"},"status":{"id":1,"name":"New","is_closed":false},"priority":{"id":2,"name":"Normal"},"created_on":"2026-10-01T10:00:00Z","updated_on":"2026-10-18T12:00:00Z","closed_on":null,"description":"Review **release** as inert text.","author":{"name":"SECRET_SENTINEL"},"custom_fields":[{"value":"SECRET_SENTINEL"}],"journals":[{"notes":"SECRET_SENTINEL"}]}`

func uiRedmineMCP(t *testing.T, app *uiApp, enabled bool) {
	t.Helper()
	session := liveSession(t, app)
	for _, query := range []string{"find Redmine issue tickets", "get Redmine bug description"} {
		names := liveSearch(t, session, "redmine", query)
		if !enabled {
			require.Empty(t, names)
			continue
		}
		require.ElementsMatch(t, []string{"redmine_list_issues", "redmine_get_issue"}, names)
	}
	if !enabled {
		return
	}
	text, isError := liveCall(t, session, "execute", map[string]any{"tool_name": "redmine_list_issues", "arguments": map[string]any{}})
	require.False(t, isError, text)
	require.Contains(t, text, "UI release readiness")
	require.NotContains(t, text, "SECRET_SENTINEL")
	for _, tool := range []string{"redmine_list_issues", "redmine_get_issue"} {
		args := map[string]any{}
		if tool == "redmine_get_issue" {
			args["id"] = 42
		}
		text, isError := liveCall(t, session, "execute", map[string]any{"tool_name": tool, "arguments": args})
		require.False(t, isError, text)
		require.Contains(t, text, "UI release readiness")
		require.NotContains(t, text, "SECRET_SENTINEL")
		encoded, err := json.Marshal(args)
		require.NoError(t, err)
		raw, isError := liveCall(t, session, "execute", map[string]any{"script": fmt.Sprintf("JSON.stringify(api.call(%q,%s))", tool, encoded)})
		require.False(t, isError, raw)
		require.NotContains(t, raw, "SECRET_SENTINEL")
		require.Contains(t, raw, "UI release readiness")
	}
}

func TestUIRedmine(t *testing.T) {
	app := newUIApp(t)
	t.Logf("isolated development URL: %s", app.URL)
	var unauthorized, calls atomic.Int32
	var unavailable atomic.Bool
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.Header.Get("X-Redmine-API-Key") != "ui-redmine-key" {
			unauthorized.Add(1)
			w.WriteHeader(401)
			return
		}
		if unavailable.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		assert.Equal(t, http.MethodGet, request.Method)
		assert.Empty(t, request.Header.Get("Authorization"))
		assert.Empty(t, request.Header.Get("X-Redmine-Switch-User"))
		w.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/redmine/issues.json":
			assert.Equal(t, "7", request.URL.Query().Get("project_id"))
			assert.Equal(t, "!*", request.URL.Query().Get("op[subproject_id]"))
			assert.Equal(t, "o", request.URL.Query().Get("op[status_id]"))
			_, _ = fmt.Fprintf(w, `{"issues":[%s],"total_count":1,"offset":0,"limit":%s}`, uiRedmineIssue, request.URL.Query().Get("limit"))
		case "/redmine/issues/42.json":
			assert.Empty(t, request.URL.RawQuery)
			_, _ = io.WriteString(w, `{"issue":`+uiRedmineIssue+`}`)
		default:
			t.Errorf("unexpected Redmine endpoint")
			http.NotFound(w, request)
		}
	}))
	t.Cleanup(provider.Close)
	var insecureCalls atomic.Int32
	insecureProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		insecureCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issues":[%s],"total_count":1,"offset":0,"limit":%s}`, uiRedmineIssue, request.URL.Query().Get("limit"))
	}))
	t.Cleanup(insecureProvider.Close)
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})
	credentials := map[string]string{"base_url": provider.URL + "/redmine", "api_key": "ui-redmine-key", "project_id": "7", "ca_cert": strings.ReplaceAll(string(certificate), "\n", `\n`)}
	page := uiPage(t)
	uiNavigate(t, page, app.URL+"/integrations")
	card := page.Locator(`a.integration-card[href="/integrations/redmine"]`)
	count, err := card.Count()
	require.NoError(t, err)
	require.Equal(t, 1, count, "fresh install must register Redmine")
	uiText(t, card, "Disabled")
	uiRedmineMCP(t, app, false)
	require.NoError(t, card.Click())
	require.Equal(t, app.URL+"/integrations/redmine", page.URL())
	form := page.Locator("#integration-configuration")
	action, err := form.GetAttribute("action")
	require.NoError(t, err)
	require.Equal(t, "/integrations/redmine", action)
	count, err = form.Locator(`input[id^="cred_"]`).Count()
	require.NoError(t, err)
	require.Equal(t, 4, count)
	for _, field := range []struct{ key, kind, hint string }{{"base_url", "text", "HTTPS"}, {"api_key", "password", "API key"}, {"project_id", "text", "numeric"}, {"ca_cert", "text", "PEM CA certificate"}} {
		input := form.Locator("#cred_" + field.key)
		kind, err := input.GetAttribute("type")
		require.NoError(t, err)
		require.Equal(t, field.kind, kind)
		value, err := input.InputValue()
		require.NoError(t, err)
		require.Empty(t, value)
		hint, err := input.GetAttribute("placeholder")
		require.NoError(t, err)
		require.Contains(t, hint, field.hint)
		label, err := form.Locator(`label[for="cred_` + field.key + `"]`).TextContent()
		require.NoError(t, err)
		want := field.key
		if field.key == "ca_cert" {
			want += " (optional)"
		}
		require.Equal(t, want, strings.TrimSpace(label))
		require.NoError(t, input.Fill(credentials[field.key]))
	}
	uiText(t, page.Locator("body"), "Available Tools (2)")
	require.NoError(t, form.Locator("#cred_api_key").Fill("invalid-key"))
	require.NoError(t, form.Locator(".toggle").Click())
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Not Verified")
	require.Positive(t, unauthorized.Load())
	require.NoError(t, form.Locator("#cred_api_key").Fill(credentials["api_key"]))
	for _, invalid := range []struct{ key, value string }{{"project_id", "project-slug"}, {"base_url", insecureProvider.URL + "/redmine"}, {"ca_cert", ""}, {"ca_cert", "invalid PEM"}, {"api_key", ""}} {
		before := calls.Load()
		require.NoError(t, form.Locator("#cred_"+invalid.key).Fill(invalid.value))
		uiSave(t, page)
		require.Zero(t, insecureCalls.Load(), "invalid credentials must not reach the plain-HTTP provider")
		uiText(t, page.Locator(".badge").First(), "Not Verified")
		require.Equal(t, before, calls.Load())
		require.NoError(t, form.Locator("#cred_"+invalid.key).Fill(credentials[invalid.key]))
	}
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Connected")
	uiNavigate(t, page, app.URL+"/integrations/redmine")
	uiText(t, page.Locator(".badge").First(), "Connected")
	uiRedmineMCP(t, app, true)
	uiCapture(t, page, "redmine-desktop")
	require.NoError(t, page.SetViewportSize(390, 844))
	require.NoError(t, page.Locator("[data-sidebar-close]").Click())
	uiCapture(t, page, "redmine-mobile")
	require.NoError(t, page.SetViewportSize(1280, 900))
	app.restart()
	t.Logf("restarted isolated development URL: %s", app.URL)
	uiNavigate(t, page, app.URL+"/integrations/redmine")
	uiText(t, page.Locator(".badge").First(), "Connected")
	for key, expected := range credentials {
		value, err := form.Locator("#cred_" + key).InputValue()
		require.NoError(t, err)
		require.Equal(t, expected, value)
	}
	uiRedmineMCP(t, app, true)
	uiNavigate(t, page, app.URL+"/integrations")
	before := calls.Load()
	unavailable.Store(true)
	require.NoError(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Re-check all", Exact: playwright.Bool(true)}).Click())
	uiText(t, card, "Not Verified")
	require.Greater(t, calls.Load(), before)
	before = calls.Load()
	unavailable.Store(false)
	require.NoError(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Re-check all", Exact: playwright.Bool(true)}).Click())
	uiText(t, card, "Connected")
	require.Greater(t, calls.Load(), before)
	require.NoError(t, card.Click())
	require.NoError(t, form.Locator(".toggle").Click())
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Disabled")
	uiRedmineMCP(t, app, false)
	app.restart()
	uiNavigate(t, page, app.URL+"/integrations/redmine")
	uiText(t, page.Locator(".badge").First(), "Disabled")
	uiRedmineMCP(t, app, false)
}

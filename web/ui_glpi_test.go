package web

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func uiGLPIMCP(t *testing.T, app *uiApp) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "glpi-ui-acceptance", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{Endpoint: app.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, session.Close()) }()
	result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "search", Arguments: map[string]any{"query": "GLPI computer inventory identity serial status", "integration": "glpi", "limit": 10}})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.NotEmpty(t, result.Content)
	text, ok := result.Content[0].(*mcpsdk.TextContent)
	require.True(t, ok)
	names := uiToolNames(t, text.Text)
	if len(names) == 0 {
		return nil
	}
	require.ElementsMatch(t, []string{"glpi_list_computers", "glpi_get_computer"}, names)
	for _, name := range names {
		args := map[string]any{}
		if name == "glpi_get_computer" {
			args["computer_id"] = 3
		}
		result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "execute", Arguments: map[string]any{"tool_name": name, "arguments": args}})
		require.NoError(t, err)
		require.False(t, result.IsError)
		text, ok := result.Content[0].(*mcpsdk.TextContent)
		require.True(t, ok)
		require.Contains(t, text.Text, "UI Computer")
		require.NotContains(t, text.Text, "SENTINEL")
	}
	return names
}

func TestUIGLPI(t *testing.T) {
	app := newUIApp(t)
	computer := `{"id":3,"name":"UI Computer","serial":"SN-3","otherserial":"INV-3","states_id":1,"locations_id":2,"computermodels_id":4,"entities_id":7,"date_mod":"2026-12-28 12:00:00","comment":"SECRET_SENTINEL","contact":"PII_SENTINEL"}`
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/prefix/apirest.php/")
		if path == "initSession" {
			if r.Header.Get("Authorization") != "user_token ui-glpi-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `["ERROR_GLPI_LOGIN_USER_TOKEN","invalid"]`)
				return
			}
			_, _ = io.WriteString(w, `{"session_token":"ui-session"}`)
			return
		}
		if r.Header.Get("Session-Token") != "ui-session" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch path {
		case "getMyProfiles":
			_, _ = io.WriteString(w, `{"myprofiles":[{"id":9,"entities":[{"id":7,"is_recursive":0}]}]}`)
		case "getActiveProfile":
			_, _ = io.WriteString(w, `{"active_profile":{"id":9,"interface":"central","computer":1,"ticket":0,"entities":{"7":{"id":7,"is_recursive":0}}}}`)
		case "getActiveEntities":
			_, _ = io.WriteString(w, `{"active_entity":{"id":7,"active_entity_recursive":0,"active_entities":[{"id":7}]}}`)
		case "Computer":
			w.Header().Set("Content-Range", "0-0/1")
			_, _ = io.WriteString(w, "["+computer+"]")
		case "Computer/3":
			_, _ = io.WriteString(w, computer)
		case "killSession":
			_, _ = io.WriteString(w, `true`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw}))
	page := uiPage(t)
	uiNavigate(t, page, app.URL+"/integrations")
	card := page.Locator(`a.integration-card[href="/integrations/glpi"]`)
	uiText(t, card, "Disabled")
	require.Empty(t, uiGLPIMCP(t, app))
	require.NoError(t, card.Click())
	form := page.Locator("#integration-configuration")
	for _, field := range []struct{ key, kind, placeholder string }{
		{"base_url", "text", "HTTPS GLPI 12.0.0"}, {"user_token", "password", "Computer Read-only"},
		{"app_token", "password", "App-Token"}, {"profile_id", "text", "Computer Read profile"},
		{"entity_id", "text", "root 0"}, {"ca_cert", "text", "PEM CA"},
	} {
		input := form.Locator("#cred_" + field.key)
		kind, err := input.GetAttribute("type")
		require.NoError(t, err)
		require.Equal(t, field.kind, kind)
		value, err := input.InputValue()
		require.NoError(t, err)
		require.Empty(t, value)
		placeholder, err := input.GetAttribute("placeholder")
		require.NoError(t, err)
		require.Contains(t, placeholder, field.placeholder)
	}
	uiText(t, form.Locator(`label[for="cred_app_token"]`), "optional")
	uiText(t, form.Locator(`label[for="cred_ca_cert"]`), "optional")
	uiText(t, page.Locator("body"), "Available Tools (2)")
	require.NoError(t, form.Locator("#cred_base_url").Fill(provider.URL+"/prefix"))
	require.NoError(t, form.Locator("#cred_profile_id").Fill("9"))
	require.NoError(t, form.Locator("#cred_entity_id").Fill("7"))
	require.NoError(t, form.Locator("#cred_ca_cert").Fill(strings.ReplaceAll(cert, "\n", `\n`)))
	require.NoError(t, form.Locator("#cred_user_token").Fill("invalid-token"))
	require.NoError(t, form.Locator(".toggle").Click())
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Not Verified")
	require.NoError(t, form.Locator("#cred_user_token").Fill("ui-glpi-token"))
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Connected")
	require.Len(t, uiGLPIMCP(t, app), 2)
	uiCapture(t, page, "glpi-desktop")
	require.NoError(t, page.SetViewportSize(390, 844))
	require.NoError(t, page.Locator("[data-sidebar-close]").Click())
	uiCapture(t, page, "glpi-mobile")
	require.NoError(t, page.SetViewportSize(1280, 900))
	app.restart()
	uiNavigate(t, page, app.URL+"/integrations/glpi")
	uiText(t, page.Locator(".badge").First(), "Connected")
	require.Len(t, uiGLPIMCP(t, app), 2)
	require.NoError(t, form.Locator("#cred_user_token").Fill(""))
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Not Verified")
	require.NoError(t, form.Locator("#cred_user_token").Fill("ui-glpi-token"))
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Connected")
	require.NoError(t, form.Locator(".toggle").Click())
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Disabled")
	require.Empty(t, uiGLPIMCP(t, app))
	uiNavigate(t, page, app.URL+"/integrations")
	uiText(t, card, "Disabled")
	t.Log("Isolated GLPI browser lifecycle and MCP reads passed with TLS fixtures; desktop/mobile evidence masked; no browser console or network failures")
}

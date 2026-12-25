package web

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func uiTypesenseMCP(t *testing.T, app *uiApp) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "typesense-ui-acceptance", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{Endpoint: app.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, session.Close()) }()
	result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "search", Arguments: map[string]any{"query": "Typesense collection schema keyword document search", "integration": "typesense", "limit": 10}})
	require.NoError(t, err)
	require.False(t, result.IsError)
	text, ok := result.Content[0].(*mcpsdk.TextContent)
	require.True(t, ok)
	names := uiToolNames(t, text.Text)
	if len(names) == 0 {
		return nil
	}
	require.ElementsMatch(t, []string{"typesense_list_collections", "typesense_get_collection", "typesense_search_documents"}, names)
	for _, name := range names {
		args := map[string]any{}
		switch name {
		case "typesense_get_collection":
			args["collection"] = "books"
		case "typesense_search_documents":
			args = map[string]any{"collection": "books", "q": "switchboard", "query_by": "title"}
		}
		for _, mode := range []string{"normal", "script"} {
			arguments := map[string]any{"tool_name": name, "arguments": args}
			if mode == "script" {
				encoded, err := json.Marshal(args)
				require.NoError(t, err)
				arguments = map[string]any{"script": fmt.Sprintf("JSON.stringify(api.call(%q, %s))", name, encoded)}
			}
			result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "execute", Arguments: arguments})
			require.NoError(t, err)
			require.False(t, result.IsError)
			text, ok := result.Content[0].(*mcpsdk.TextContent)
			require.True(t, ok)
			require.NotContains(t, text.Text, "SECRET_SENTINEL")
			if name == "typesense_search_documents" {
				require.Contains(t, text.Text, "book-1")
			} else {
				require.Contains(t, text.Text, "books")
			}
		}
	}
	return names
}

func TestUITypesense(t *testing.T) {
	app := newUIApp(t)
	collection := `{"name":"books","num_documents":2,"default_sorting_field":"year","fields":[{"name":"title","type":"string","facet":false,"sort":false,"optional":false,"index":true,"embed":{"api_key":"SECRET_SENTINEL"}}],"metadata":"SECRET_SENTINEL"}`
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TYPESENSE-API-KEY") != "ui-typesense-key" {
			http.Error(w, "SECRET_SENTINEL", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/collections":
			_, _ = io.WriteString(w, `[`+collection+`]`)
		case "/collections/books":
			_, _ = io.WriteString(w, collection)
		case "/collections/books/documents/search":
			query := r.URL.Query()
			if query.Get("q") != "switchboard" || query.Get("query_by") != "title" {
				http.Error(w, "unexpected search arguments", http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"found":1,"page":1,"search_time_ms":1,"search_cutoff":false,"hits":[{"document":{"id":"book-1","title":"SECRET_SENTINEL"},"text_match":123,"highlights":[{"snippet":"SECRET_SENTINEL"}]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})
	credentials := map[string]string{"base_url": provider.URL, "api_key": "ui-typesense-key", "collections": "books", "ca_cert": strings.ReplaceAll(string(certificate), "\n", `\n`)}
	page := uiPage(t)
	uiNavigate(t, page, app.URL+"/integrations")
	card := page.Locator(`a.integration-card[href="/integrations/typesense"]`)
	uiText(t, card, "Disabled")
	require.Empty(t, uiTypesenseMCP(t, app))
	require.NoError(t, card.Click())
	form := page.Locator("#integration-configuration")
	for _, field := range []struct{ key, kind, hint string }{
		{"base_url", "text", "HTTPS Typesense 30.2"}, {"api_key", "password", "expiring API key"},
		{"collections", "text", "approved collection"}, {"ca_cert", "text", "PEM CA certificate"},
	} {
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
	}
	uiText(t, form.Locator(`label[for="cred_ca_cert"]`), "optional")
	uiText(t, page.Locator("body"), "Available Tools (3)")
	for key, value := range credentials {
		require.NoError(t, form.Locator("#cred_"+key).Fill(value))
	}
	require.NoError(t, form.Locator("#cred_api_key").Fill("invalid-key"))
	require.NoError(t, form.Locator(".toggle").Click())
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Not Verified")
	require.NoError(t, form.Locator("#cred_api_key").Fill(credentials["api_key"]))
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Connected")
	require.Len(t, uiTypesenseMCP(t, app), 3)
	uiCapture(t, page, "typesense-desktop")
	require.NoError(t, page.SetViewportSize(390, 844))
	require.NoError(t, page.Locator("[data-sidebar-close]").Click())
	uiCapture(t, page, "typesense-mobile")
	require.NoError(t, page.SetViewportSize(1280, 900))
	app.restart()
	uiNavigate(t, page, app.URL+"/integrations/typesense")
	uiText(t, page.Locator(".badge").First(), "Connected")
	for key, expected := range credentials {
		value, err := form.Locator("#cred_" + key).InputValue()
		require.NoError(t, err)
		require.Equal(t, expected, value)
	}
	require.Len(t, uiTypesenseMCP(t, app), 3)
	require.NoError(t, form.Locator("#cred_api_key").Fill(""))
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Not Verified")
	require.NoError(t, form.Locator("#cred_api_key").Fill(credentials["api_key"]))
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Connected")
	require.NoError(t, form.Locator(".toggle").Click())
	uiSave(t, page)
	uiText(t, page.Locator(".badge").First(), "Disabled")
	require.Empty(t, uiTypesenseMCP(t, app))
	uiNavigate(t, page, app.URL+"/integrations")
	uiText(t, card, "Disabled")
}

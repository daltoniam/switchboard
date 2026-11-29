package web

import (
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/integrations/metabase"
	playwright "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
)

// TestUIMetabase drives the development binary through both Metabase setup
// options against one local fixture of a Metabase v1.65.6 instance: API key
// mode against its REST API, then Sign in with Metabase against its OAuth
// discovery, dynamic client registration, and MCP endpoint, including the
// errors shown when the MCP server is off or a proxy answers instead of
// Metabase. No real Metabase is contacted.
func TestUIMetabase(t *testing.T) {
	app := newUIApp(t)
	f := newMetabaseFixture(t)
	page := uiPage(t)
	// Playwright runs route callbacks off the test goroutine, so problems
	// are recorded and checked here, and every request is answered.
	var routeMu sync.Mutex
	var routeProblems []string
	denied := false
	require.NoError(t, page.Route(f.server.URL+"/oauth/authorize*", func(route playwright.Route) {
		routeMu.Lock()
		defer routeMu.Unlock()
		authorize, err := url.Parse(route.Request().URL())
		if err != nil {
			routeProblems = append(routeProblems, err.Error())
			_ = route.Abort()
			return
		}
		query := authorize.Query()
		if got := query.Get("resource"); got != f.server.URL+"/api/metabase-mcp" {
			routeProblems = append(routeProblems, "resource="+got)
		}
		if got := query.Get("scope"); got != metabaseCoarseScopes {
			routeProblems = append(routeProblems, "scope="+got)
		}
		if query.Get("code_challenge_method") != "S256" {
			routeProblems = append(routeProblems, "missing PKCE")
		}
		// Metabase registers http://localhost:<port>/...; the browser
		// sandbox only reaches 127.0.0.1, so the fixture answers on the same
		// port and path through that address.
		appURL, err := url.Parse(app.URL)
		if err != nil {
			routeProblems = append(routeProblems, err.Error())
			_ = route.Abort()
			return
		}
		callback, err := url.Parse(query.Get("redirect_uri"))
		want := "http://localhost:" + appURL.Port() + "/api/remote/metabase/oauth/callback"
		if err != nil || callback.String() != want {
			routeProblems = append(routeProblems, "redirect_uri="+query.Get("redirect_uri")+", want "+want)
			_ = route.Abort()
			return
		}
		callback.Host = appURL.Host
		reply := url.Values{"state": {query.Get("state")}}
		if denied {
			reply.Set("error", "access_denied")
		} else {
			reply.Set("code", "fixture-code")
		}
		callback.RawQuery = reply.Encode()
		if err := route.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(http.StatusFound), Headers: map[string]string{"Location": callback.String()}}); err != nil {
			routeProblems = append(routeProblems, err.Error())
		}
	}))
	setDenied := func(value bool) {
		routeMu.Lock()
		defer routeMu.Unlock()
		denied = value
	}
	t.Cleanup(func() {
		routeMu.Lock()
		defer routeMu.Unlock()
		require.Empty(t, routeProblems, "authorize requests must carry the MCP resource, the coarse scopes, PKCE, and the app callback")
	})

	// Fresh install: the card routes to the setup page, which shows only
	// the Metabase URL, the enabled toggle, and the API key field, all
	// empty, and cannot sign in before a URL is saved.
	uiNavigate(t, page, app.URL+"/integrations")
	card := page.Locator(`a.integration-card[href="/integrations/metabase"]`)
	uiText(t, card, "metabase")
	uiText(t, card, fmt.Sprintf("%d tools", len(metabase.New().Tools())))
	uiText(t, card, "Disabled")
	require.NoError(t, card.Click())
	require.NoError(t, page.WaitForURL(app.URL+"/integrations/metabase/setup"))
	uiText(t, page.Locator("h1"), "Metabase Setup")
	uiExactText(t, page.Locator(".badge").First(), "Not Connected")
	uiText(t, page.Locator("#metabase-sign-in"), "Option 1: Sign in with Metabase")
	uiText(t, page.Locator("#metabase-api-key"), "Option 2: API key")
	inputs, err := page.Locator("main input:not([type=hidden])").Count()
	require.NoError(t, err)
	require.Equal(t, 3, inputs)
	for id, placeholder := range map[string]string{"#cred_url": "https://your-metabase-instance.com", "#cred_api_key": "Paste your Metabase API key"} {
		value, err := page.Locator(id).InputValue()
		require.NoError(t, err)
		require.Empty(t, value, id)
		got, err := page.Locator(id).GetAttribute("placeholder")
		require.NoError(t, err)
		require.Equal(t, placeholder, got, id)
	}
	disabled, err := page.Locator("#metabase-oauth-start").IsDisabled()
	require.NoError(t, err)
	require.True(t, disabled, "sign-in needs a saved URL")
	require.Empty(t, uiMetabaseSearch(t, app, "metabase databases list"))
	uiCapture(t, page, "metabase-fresh-desktop")

	require.NoError(t, page.Locator("#cred_api_key").Fill(metabaseFixtureAPIKey))
	require.NoError(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Save Configuration", Exact: playwright.Bool(true)}).Click())
	uiText(t, page.Locator(".flash-error").First(), "Save your Metabase URL first")

	// Option 2: API key against the fixture REST API. One Save
	// Configuration stores the URL typed above with the key.
	require.NoError(t, page.Locator("#cred_url").Fill(f.server.URL+"/"))
	uiMetabaseSaveAPIKey(t, page, "wrong-fixture-key")
	uiExactText(t, page.Locator(".badge").First(), "Connection Error")
	uiText(t, page.Locator(".flash-success"), "Metabase did not accept the API key")
	uiText(t, page.Locator("#metabase-mode"), "API key")
	value, err := page.Locator("#cred_url").InputValue()
	require.NoError(t, err)
	require.Equal(t, f.server.URL, value, "the saved URL is normalized")

	require.NoError(t, page.Locator("#cred_api_key").Fill(metabaseFixtureAPIKey))
	require.NoError(t, page.Locator("#cred_api_key").Press("Enter"))
	uiText(t, page.Locator(".flash-success"), "Configuration saved")
	uiExactText(t, page.Locator(".badge").First(), "Connected")
	content, err := page.Content()
	require.NoError(t, err)
	require.NotContains(t, content, metabaseFixtureAPIKey, "the saved key is never rendered")
	saved := uiMetabaseSaved(t, app)
	require.True(t, saved.Enabled)
	require.Equal(t, metabaseFixtureAPIKey, saved.Credentials["api_key"])
	require.Equal(t, f.server.URL, saved.Credentials["url"])
	uiMetabaseAPIRead(t, app)
	uiCapture(t, page, "metabase-api-key-desktop")
	require.NoError(t, page.SetViewportSize(390, 844))
	uiNavigate(t, page, app.URL+"/integrations/metabase/setup")
	uiCapture(t, page, "metabase-api-key-mobile")
	require.NoError(t, page.SetViewportSize(1280, 900))

	app.restart()
	uiMetabaseRecheck(t, page, app, "Connected")
	uiMetabaseAPIRead(t, app)

	// Option 1: sign-in errors are explained before Metabase is visited.
	uiNavigate(t, page, app.URL+"/integrations/metabase/setup")
	f.refuse(metabaseRefusal(http.StatusForbidden, "MCP server is not enabled."))
	require.NoError(t, page.Locator("#metabase-oauth-start").Click())
	uiText(t, page.Locator("#metabase-oauth-error"), "Ask a Metabase admin to turn it on under Admin > AI > MCP")
	f.refuse(metabaseRefusal(http.StatusUnauthorized, `{"error":"missing x-api-key"}`))
	require.NoError(t, page.Locator("#metabase-oauth-retry").Click())
	uiText(t, page.Locator("#metabase-oauth-error"), "did not answer like Metabase")
	uiText(t, page.Locator("#metabase-oauth-error"), "Tailscale")
	uiCapture(t, page, "metabase-sign-in-error-desktop")
	f.refuse(nil)

	setDenied(true)
	require.NoError(t, page.Locator("#metabase-oauth-retry").Click())
	uiText(t, page.Locator(".flash-error").First(), "access_denied")
	require.Empty(t, uiMetabaseSaved(t, app).Credentials["mcp_access_token"])
	require.Equal(t, metabaseFixtureAPIKey, uiMetabaseSaved(t, app).Credentials["api_key"], "a cancelled sign-in keeps API key mode")

	setDenied(false)
	require.NoError(t, page.Locator("#metabase-oauth-start").Click())
	uiText(t, page.Locator(".flash-success"), "Connected via MCP OAuth")
	content, err = page.Content()
	require.NoError(t, err)
	require.NotContains(t, content, metabaseFixtureToken)
	require.NotContains(t, content, "metabase-refresh-token")
	saved = uiMetabaseSaved(t, app)
	require.True(t, saved.Enabled)
	require.Equal(t, metabaseFixtureToken, saved.Credentials["mcp_access_token"])
	require.Equal(t, "metabase-refresh-token", saved.Credentials["mcp_refresh_token"])
	require.Equal(t, "metabase-client", saved.Credentials["mcp_client_id"])
	require.Empty(t, saved.Credentials["api_key"], "signing in replaces API key mode")
	require.Equal(t, f.server.URL, saved.Credentials["url"])

	uiMetabaseRecheck(t, page, app, "Connected")
	uiNavigate(t, page, app.URL+"/integrations/metabase/setup")
	uiExactText(t, page.Locator(".badge").First(), "Connected")
	uiText(t, page.Locator("#metabase-mode"), "Sign in with Metabase")
	uiText(t, page.Locator("#metabase-oauth-start"), "Re-authorize with Metabase")
	uiMetabaseSignedInRead(t, app)
	uiCapture(t, page, "metabase-signed-in-desktop")
	require.NoError(t, page.SetViewportSize(390, 844))
	uiNavigate(t, page, app.URL+"/integrations/metabase/setup")
	uiCapture(t, page, "metabase-signed-in-mobile")
	require.NoError(t, page.SetViewportSize(1280, 900))

	app.restart()
	uiMetabaseRecheck(t, page, app, "Connected")
	uiMetabaseSignedInRead(t, app)

	// An admin turns the MCP server off: the health check fails and the
	// setup page says what to ask for.
	f.refuse(metabaseRefusal(http.StatusForbidden, "MCP server is not enabled."))
	uiMetabaseRecheck(t, page, app, "Not Verified")
	uiNavigate(t, page, app.URL+"/integrations/metabase/setup")
	uiExactText(t, page.Locator(".badge").First(), "Connection Error")
	uiText(t, page.Locator("#metabase-health-error"), "Admin > AI > MCP")
	uiCapture(t, page, "metabase-mcp-off-desktop")
	f.refuse(nil)

	// Disabled integrations drop out of MCP discovery.
	app.stop()
	saved = uiMetabaseSaved(t, app)
	saved.Enabled = false
	uiMetabaseWrite(t, app, saved)
	app.start()
	uiNavigate(t, page, app.URL+"/integrations/metabase/setup")
	uiExactText(t, page.Locator(".badge").First(), "Disabled")
	require.Empty(t, uiMetabaseSearch(t, app, "metabase search dashboards"))
}

func uiMetabaseSaveAPIKey(t *testing.T, page playwright.Page, key string) {
	t.Helper()
	require.NoError(t, page.Locator("#cred_api_key").Fill(key))
	enabled := page.Locator(`#metabase-api-key-form input[type="checkbox"][name="enabled"]`)
	checked, err := enabled.IsChecked()
	require.NoError(t, err)
	if !checked {
		require.NoError(t, page.Locator("#metabase-api-key-form .toggle").Click())
	}
	uiSave(t, page)
}

func uiMetabaseRecheck(t *testing.T, page playwright.Page, app *uiApp, want string) {
	t.Helper()
	uiNavigate(t, page, app.URL+"/integrations")
	require.NoError(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Re-check all"}).Click())
	uiExactText(t, page.Locator(`a.integration-card[href="/integrations/metabase"] .badge`).Last(), want)
}

func uiMetabaseSaved(t *testing.T, app *uiApp) *mcp.IntegrationConfig {
	t.Helper()
	return uiIntegrationSaved(t, app, "metabase")
}

func uiMetabaseWrite(t *testing.T, app *uiApp, ic *mcp.IntegrationConfig) {
	t.Helper()
	uiIntegrationWrite(t, app, "metabase", ic)
}

// uiMetabaseSearch searches Metabase tools over the binary's MCP endpoint.
func uiMetabaseSearch(t *testing.T, app *uiApp, query string) []string {
	t.Helper()
	session, ctx := uiPantherSession(t, app)
	return uiPantherToolNames(t, uiPantherCall(t, session, ctx, "search", map[string]any{"query": query, "integration": "metabase", "limit": 5}))
}

// uiMetabaseAPIRead finds and runs the native database list in API key
// mode; the compacted result keeps the database name.
func uiMetabaseAPIRead(t *testing.T, app *uiApp) {
	t.Helper()
	require.Contains(t, uiMetabaseSearch(t, app, "metabase_list_databases list databases"), "metabase_list_databases")
	session, ctx := uiPantherSession(t, app)
	text := uiPantherCall(t, session, ctx, "execute", map[string]any{"tool_name": "metabase_list_databases", "arguments": map[string]any{}})
	require.Contains(t, text, "Fixture warehouse")
}

// uiMetabaseSignedInRead finds the server's search tool, which shares its
// name with a native tool, and runs it against the MCP endpoint.
func uiMetabaseSignedInRead(t *testing.T, app *uiApp) {
	t.Helper()
	require.Contains(t, uiMetabaseSearch(t, app, "metabase search dashboards"), "metabase_search")
	// A query aimed at the native database list, which API key mode ranks
	// first, must not find it while signed in.
	require.NotContains(t, uiMetabaseSearch(t, app, "metabase_list_databases list databases"), "metabase_list_databases", "native tools are not offered while signed in")
	session, ctx := uiPantherSession(t, app)
	text := uiPantherCall(t, session, ctx, "execute", map[string]any{"tool_name": "metabase_search", "arguments": map[string]any{"term_queries": []any{"revenue"}}})
	require.Contains(t, text, "Fixture revenue dashboard")
}

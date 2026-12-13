package web

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/config"
	"github.com/daltoniam/switchboard/integrations/metabase"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	metabaseFixtureToken  = "metabase-oauth-token"
	metabaseFixtureAPIKey = "mb_fixture_key"
	metabaseCoarseScopes  = "agent:content:read agent:query:run agent:content:write agent:sql:run agent:delivery:write"
)

// metabaseFixture fakes one Metabase v1.65.6 instance, with the discovery
// documents, 401 challenge, and scopes a real instance sends: the MCP
// endpoint at /api/metabase-mcp, RFC 9728 and RFC 8414 metadata naming the
// instance as issuer, dynamic client registration as a public client, the
// token endpoint, and the REST API that API key mode uses.
type metabaseFixture struct {
	server     *httptest.Server
	mu         sync.Mutex
	registered map[string]any
	tokenForm  url.Values
	// siteURL, when set, is what the metadata names instead of the
	// fixture's own address, like a Metabase whose Site URL differs.
	siteURL string
	// refusal, when set, answers every MCP request.
	refusal func(w http.ResponseWriter)
}

func newMetabaseFixture(t *testing.T) *metabaseFixture {
	t.Helper()
	f := &metabaseFixture{}
	notDestructive := false
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "metabase-fixture", Version: "v1.65.6"}, nil)
	server.AddTool(&mcpsdk.Tool{Name: "search", Description: "Find content across the Metabase instance by relevance.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"term_queries": map[string]any{"type": "array", "description": "Search terms"}}}, Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &notDestructive}},
		func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: `{"data":[{"name":"Fixture revenue dashboard","model":"dashboard"}]}`}}}, nil
		})
	server.AddTool(&mcpsdk.Tool{Name: "question_write", Description: "Create, update, or archive a saved question or model.", InputSchema: map[string]any{"type": "object"}, Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: &notDestructive}},
		func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "{}"}}}, nil
		})
	mcpHandler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return server }, &mcpsdk.StreamableHTTPOptions{JSONResponse: true})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/api/metabase-mcp", func(w http.ResponseWriter, _ *http.Request) {
		site := f.site()
		writeJSON(w, http.StatusOK, map[string]any{"resource": site + "/api/metabase-mcp", "authorization_servers": []string{site}, "scopes_supported": strings.Fields(metabaseCoarseScopes), "bearer_methods_supported": []string{"header"}})
	})
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		site := f.site()
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer": site, "authorization_endpoint": site + "/oauth/authorize", "token_endpoint": site + "/oauth/token",
			"registration_endpoint": site + "/oauth/register", "revocation_endpoint": site + "/oauth/revoke",
			"grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post", "none"},
			"code_challenge_methods_supported": []string{"S256"}, "response_types_supported": []string{"code"}, "resource_indicators_supported": true,
			"scopes_supported": []string{"agent:collection:create", "agent:content:read", "agent:content:write", "agent:query", "agent:query:run", "agent:search", "agent:sql:run", "agent:delivery:write"},
		})
	})
	mux.HandleFunc("POST /oauth/register", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.registered = body
		f.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"client_id": "metabase-client", "redirect_uris": body["redirect_uris"]})
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.tokenForm = r.PostForm
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"access_token": metabaseFixtureToken, "token_type": "Bearer", "refresh_token": "metabase-refresh-token", "expires_in": 3600, "scope": "agent:content:read agent:query:run"})
	})
	mux.HandleFunc("/api/metabase-mcp", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		refusal := f.refusal
		f.mu.Unlock()
		if refusal != nil {
			refusal(w)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+metabaseFixtureToken {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mcp", resource_metadata="`+f.site()+`/.well-known/oauth-protected-resource/api/metabase-mcp", scope="`+metabaseCoarseScopes+`"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"jsonrpc": "2.0", "error": map[string]any{"code": -32603, "message": "Authentication required"}, "id": 1})
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != metabaseFixtureAPIKey {
			http.Error(w, "Unauthenticated", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/user/current":
			writeJSON(w, http.StatusOK, map[string]any{"id": 1, "email": "fixture@example.test"})
		case "/api/database":
			writeJSON(w, http.StatusOK, map[string]any{"data": []any{map[string]any{"id": 1, "name": "Fixture warehouse", "engine": "postgres"}}})
		default:
			http.NotFound(w, r)
		}
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *metabaseFixture) site() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.siteURL != "" {
		return f.siteURL
	}
	return f.server.URL
}

func (f *metabaseFixture) refuse(fn func(w http.ResponseWriter)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusal = fn
}

func metabaseRefusal(status int, body string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func startMetabaseOAuth(t *testing.T, ws *WebServer, header map[string]string) map[string]string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/remote/metabase/oauth/start", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	ws.Handler().ServeHTTP(rr, req)
	var started map[string]string
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &started), rr.Body.String())
	return started
}

func TestMetabaseOAuthProfile(t *testing.T) {
	profile, ok := remoteOAuthProfiles["metabase"]
	require.True(t, ok)
	assert.True(t, profile.Options.AdvertisedScope, "the protected resource lists the scopes Metabase's tools check")
	assert.Equal(t, "/api/remote/metabase/oauth/callback", profile.CallbackPath)
	assert.Equal(t, "mcp_access_token", profile.CredentialKey)
	assert.Equal(t, "api_key", profile.ClearCredentialKey, "signing in must leave API key mode")
	assert.True(t, profile.Renewable)
}

func TestMetabaseSetup(t *testing.T) {
	for _, tc := range []struct {
		name string
		ic   *mcp.IntegrationConfig
		want []string
	}{
		{name: "missing config", want: []string{"Not Connected", "Save your Metabase URL first.", "disabled"}},
		{name: "existing API key config", ic: &mcp.IntegrationConfig{Enabled: true, Credentials: mcp.Credentials{"url": "https://metabase.example.com", "api_key": "private-token"}}, want: []string{"API Key Saved", "Active option: <strong>API key</strong>", "Sign in with Metabase →", `value="https://metabase.example.com"`}},
		{name: "enabled with sign-in", ic: &mcp.IntegrationConfig{Enabled: true, Credentials: mcp.Credentials{"url": "https://metabase.example.com", "mcp_access_token": "private-token"}}, want: []string{"Token Saved", "Active option: <strong>Sign in with Metabase</strong>", "Re-authorize with Metabase"}},
		{name: "disabled with sign-in", ic: &mcp.IntegrationConfig{Credentials: mcp.Credentials{"url": "https://metabase.example.com", "mcp_access_token": "private-token"}}, want: []string{"Disabled"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, reg, cfg := setupTestWeb()
			integration := &mockIntegration{name: "metabase"}
			reg.integrations["metabase"] = integration
			if tc.ic != nil {
				cfg.cfg.Integrations["metabase"] = tc.ic
			}
			rr := httptest.NewRecorder()
			ws.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/integrations/metabase/setup", nil))
			require.Equal(t, http.StatusOK, rr.Code)
			body := rr.Body.String()
			for _, text := range []string{"Metabase Setup", "Your Metabase instance", `id="cred_url"`, `action="/integrations/metabase/instance"`, "Option 1: Sign in with Metabase", "/api/remote/metabase/oauth/start", "Admin → AI → MCP", "Tailscale", "localhost", "Option 2: API key", `action="/integrations/metabase/api-key"`, `id="cred_api_key"`, "Only admins can create API keys", "Try Again"} {
				assert.Contains(t, body, text)
			}
			for _, text := range tc.want {
				assert.Contains(t, body, text)
			}
			assert.NotContains(t, body, "private-token")
			assert.Nil(t, integration.lastCreds, "setup GET must not reconfigure the adapter")
		})
	}
}

func TestMetabaseDetailRedirect(t *testing.T) {
	ws, reg, _ := setupTestWeb()
	reg.integrations["metabase"] = metabase.New()
	rr := httptest.NewRecorder()
	ws.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/integrations/metabase", nil))
	assert.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Equal(t, "/integrations/metabase/setup", rr.Header().Get("Location"))
}

func TestMetabaseInstanceSave(t *testing.T) {
	cleared := mcp.Credentials{"api_key": "", "mcp_access_token": "", "mcp_refresh_token": "", "mcp_token_expiry": "", "mcp_token_issued": "", "mcp_client_id": "", "mcp_client_secret": "", mcp.CredKeyTokenSource: ""}
	with := func(url string) mcp.Credentials {
		creds := maps.Clone(cleared)
		creds["url"] = url
		return creds
	}
	signedIn := mcp.Credentials{"url": "https://metabase.example.com", "mcp_access_token": "oauth-token", "mcp_refresh_token": "refresh", mcp.CredKeyTokenSource: "oauth"}
	for _, tc := range []struct {
		name       string
		creds      mcp.Credentials
		form       url.Values
		header     map[string]string
		wantStatus int
		wantFlash  string
		want       mcp.Credentials
	}{
		{name: "bare host gets https", creds: mcp.Credentials{}, form: url.Values{"cred_url": {" metabase.render.com/ "}}, wantStatus: http.StatusSeeOther, wantFlash: "Metabase URL saved", want: with("https://metabase.render.com")},
		{name: "MCP endpoint is trimmed", creds: mcp.Credentials{}, form: url.Values{"cred_url": {"https://metabase.render.com/api/metabase-mcp"}}, wantStatus: http.StatusSeeOther, wantFlash: "Metabase URL saved", want: with("https://metabase.render.com")},
		{name: "plain HTTP is kept for API key mode", creds: mcp.Credentials{}, form: url.Values{"cred_url": {"http://metabase.internal:3000"}}, wantStatus: http.StatusSeeOther, wantFlash: "Metabase URL saved", want: with("http://metabase.internal:3000")},
		{name: "same instance keeps the sign-in", creds: signedIn, form: url.Values{"cred_url": {"https://metabase.example.com/"}}, wantStatus: http.StatusSeeOther, wantFlash: "Instance URL unchanged", want: signedIn},
		{name: "new instance clears both modes", creds: mcp.Credentials{"url": "https://metabase.example.com", "api_key": "old", "mcp_access_token": "oauth-token"}, form: url.Values{"cred_url": {"https://other.example.com"}}, wantStatus: http.StatusSeeOther, wantFlash: "Metabase URL saved", want: with("https://other.example.com")},
		{name: "invalid URL refused", creds: signedIn, form: url.Values{"cred_url": {"ftp://metabase.example.com"}}, wantStatus: http.StatusSeeOther, wantFlash: "invalid url", want: signedIn},
		{name: "cross-site post refused", creds: signedIn, form: url.Values{"cred_url": {"https://evil.example.com"}}, header: map[string]string{"Sec-Fetch-Site": "cross-site"}, wantStatus: http.StatusForbidden, want: signedIn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, reg, cfg := setupTestWeb()
			integration := metabase.New()
			t.Cleanup(func() { assert.NoError(t, integration.(io.Closer).Close()) })
			reg.integrations["metabase"] = integration
			cfg.cfg.Integrations["metabase"] = &mcp.IntegrationConfig{Credentials: maps.Clone(tc.creds)}
			rr := postPantherForm(ws, "/integrations/metabase/instance", tc.form, tc.header)
			require.Equal(t, tc.wantStatus, rr.Code)
			if tc.wantFlash != "" {
				location, err := url.Parse(rr.Header().Get("Location"))
				require.NoError(t, err)
				assert.Equal(t, metabaseSetupPath, location.Path)
				assert.Contains(t, location.Query().Get("result")+location.Query().Get("error"), tc.wantFlash)
			}
			assert.Equal(t, tc.want, cfg.cfg.Integrations["metabase"].Credentials)
		})
	}
}

func TestMetabaseAPIKeySave(t *testing.T) {
	f := newMetabaseFixture(t)
	signedIn := mcp.Credentials{"url": f.server.URL, "mcp_access_token": "oauth-token", "mcp_refresh_token": "refresh", "mcp_client_id": "client", mcp.CredKeyTokenSource: "oauth"}
	for _, tc := range []struct {
		name        string
		creds       mcp.Credentials
		form        url.Values
		header      map[string]string
		wantStatus  int
		wantFlash   string
		wantKey     string
		wantEnabled bool
		wantHealthy bool
		unchanged   bool
	}{
		{name: "URL required", creds: mcp.Credentials{}, form: url.Values{"enabled": {"true"}, "cred_api_key": {metabaseFixtureAPIKey}}, wantStatus: http.StatusSeeOther, wantFlash: "Save your Metabase URL first", unchanged: true},
		{name: "key required", creds: mcp.Credentials{"url": f.server.URL}, form: url.Values{"enabled": {"true"}}, wantStatus: http.StatusSeeOther, wantFlash: "API key is required", unchanged: true},
		{name: "switches a sign-in to the API key", creds: signedIn, form: url.Values{"enabled": {"true"}, "cred_api_key": {" " + metabaseFixtureAPIKey + " "}}, wantStatus: http.StatusSeeOther, wantFlash: "Configuration saved", wantKey: metabaseFixtureAPIKey, wantEnabled: true, wantHealthy: true},
		{name: "blank key keeps the saved key", creds: mcp.Credentials{"url": f.server.URL, "api_key": metabaseFixtureAPIKey}, form: url.Values{"cred_api_key": {""}}, wantStatus: http.StatusSeeOther, wantFlash: "Configuration saved", wantKey: metabaseFixtureAPIKey},
		{name: "rejected key saves but is unhealthy", creds: mcp.Credentials{"url": f.server.URL}, form: url.Values{"enabled": {"true"}, "cred_api_key": {"wrong"}}, wantStatus: http.StatusSeeOther, wantFlash: "Metabase did not accept the API key", wantKey: "wrong", wantEnabled: true},
		{name: "URL and key save together", creds: mcp.Credentials{}, form: url.Values{"enabled": {"true"}, "cred_url": {f.server.URL + "/"}, "cred_api_key": {metabaseFixtureAPIKey}}, wantStatus: http.StatusSeeOther, wantFlash: "Configuration saved", wantKey: metabaseFixtureAPIKey, wantEnabled: true, wantHealthy: true},
		{name: "cross-site post refused", creds: mcp.Credentials{"url": f.server.URL}, form: url.Values{"cred_api_key": {metabaseFixtureAPIKey}}, header: map[string]string{"Sec-Fetch-Site": "cross-site"}, wantStatus: http.StatusForbidden, unchanged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, reg, cfg := setupTestWeb()
			integration := metabase.New()
			t.Cleanup(func() { assert.NoError(t, integration.(io.Closer).Close()) })
			reg.integrations["metabase"] = integration
			before := maps.Clone(tc.creds)
			cfg.cfg.Integrations["metabase"] = &mcp.IntegrationConfig{Credentials: maps.Clone(tc.creds)}
			rr := postPantherForm(ws, "/integrations/metabase/api-key", tc.form, tc.header)
			require.Equal(t, tc.wantStatus, rr.Code)
			saved := cfg.cfg.Integrations["metabase"]
			if tc.unchanged {
				assert.Equal(t, before, saved.Credentials)
			} else {
				assert.Equal(t, tc.wantKey, saved.Credentials["api_key"])
				assert.Equal(t, f.server.URL, saved.Credentials["url"])
				assert.Equal(t, tc.wantEnabled, saved.Enabled)
				for _, key := range remoteSignInKeys {
					assert.Empty(t, saved.Credentials[key], "%s must be cleared", key)
				}
			}
			if tc.wantFlash != "" {
				location, err := url.Parse(rr.Header().Get("Location"))
				require.NoError(t, err)
				assert.Contains(t, location.Query().Get("result")+location.Query().Get("error"), tc.wantFlash)
			}
			if tc.wantEnabled {
				entry, ok := ws.health.get("metabase")
				require.True(t, ok)
				assert.Equal(t, tc.wantHealthy, entry.Healthy)
			}
		})
	}
}

func TestMetabaseOAuthFlow(t *testing.T) {
	f := newMetabaseFixture(t)
	ws, reg, _ := setupTestWeb()
	t.Setenv("HOME", t.TempDir())
	store, err := config.NewManager()
	require.NoError(t, err)
	ws.services.Config = store
	require.NoError(t, store.SetIntegration("metabase", &mcp.IntegrationConfig{Credentials: mcp.Credentials{"url": f.server.URL, "api_key": "previous-key"}}))
	integration := metabase.New()
	t.Cleanup(func() { assert.NoError(t, integration.(io.Closer).Close()) })
	reg.integrations["metabase"] = integration

	started := startMetabaseOAuth(t, ws, nil)
	require.Empty(t, started["error"])
	authorizeURL, err := url.Parse(started["authorize_url"])
	require.NoError(t, err)
	auth := authorizeURL.Query()
	assert.Equal(t, f.server.URL+"/oauth/authorize", authorizeURL.Scheme+"://"+authorizeURL.Host+authorizeURL.Path)
	assert.Equal(t, metabaseCoarseScopes, auth.Get("scope"), "the protected resource's coarse scopes, not the authorization server's list")
	assert.Equal(t, f.server.URL+"/api/metabase-mcp", auth.Get("resource"))
	assert.Equal(t, "S256", auth.Get("code_challenge_method"))
	assert.Equal(t, "http://localhost:3847/api/remote/metabase/oauth/callback", auth.Get("redirect_uri"))
	assert.Equal(t, "metabase-client", auth.Get("client_id"))
	f.mu.Lock()
	assert.Equal(t, []any{"http://localhost:3847/api/remote/metabase/oauth/callback"}, f.registered["redirect_uris"])
	assert.Equal(t, "none", f.registered["token_endpoint_auth_method"], "a public client")
	assert.Equal(t, "native", f.registered["application_type"], "Metabase allows loopback HTTP redirects for native clients")
	f.mu.Unlock()

	rr := httptest.NewRecorder()
	query := url.Values{"code": {"metabase-code"}, "state": {auth.Get("state")}}
	ws.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/remote/metabase/oauth/callback?"+query.Encode(), nil))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	location, err := url.Parse(rr.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, metabaseSetupPath, location.Path)
	assert.Equal(t, "Connected via MCP OAuth", location.Query().Get("result"))

	require.NoError(t, store.Load())
	saved, _ := store.GetIntegration("metabase")
	assert.True(t, saved.Enabled)
	assert.Equal(t, metabaseFixtureToken, saved.Credentials["mcp_access_token"])
	assert.Equal(t, "metabase-refresh-token", saved.Credentials["mcp_refresh_token"])
	assert.Equal(t, "metabase-client", saved.Credentials["mcp_client_id"])
	assert.Empty(t, saved.Credentials["api_key"], "signing in replaces API key mode")
	expiry, err := time.Parse(time.RFC3339, saved.Credentials["mcp_token_expiry"])
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(time.Hour), expiry, time.Minute)

	assert.True(t, integration.Healthy(t.Context()), "the adapter uses the new login immediately")
	tools := integration.Tools()
	require.Len(t, tools, 2)
	search, ok := findMetabaseTool(tools, "metabase_search")
	require.True(t, ok)
	assert.Equal(t, mcp.AccessRead, search.Access)
	write, ok := findMetabaseTool(tools, "metabase_question_write")
	require.True(t, ok)
	assert.Equal(t, mcp.AccessWrite, write.Access)
	result, err := integration.Execute(t.Context(), "metabase_search", map[string]any{"term_queries": []any{"revenue"}})
	require.NoError(t, err)
	require.False(t, result.IsError, result.Data)
	assert.Contains(t, result.Data, "Fixture revenue dashboard")
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, "metabase-code", f.tokenForm.Get("code"))
	assert.Equal(t, f.server.URL+"/api/metabase-mcp", f.tokenForm.Get("resource"))
	assert.NotEmpty(t, f.tokenForm.Get("code_verifier"))
}

func findMetabaseTool(tools []mcp.ToolDefinition, name mcp.ToolName) (mcp.ToolDefinition, bool) {
	for _, tool := range tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return mcp.ToolDefinition{}, false
}

func TestMetabaseOAuthStartErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		creds   func(f *metabaseFixture) mcp.Credentials
		refusal func(w http.ResponseWriter)
		siteURL string
		header  map[string]string
		want    []string
	}{
		{name: "no URL saved", creds: func(*metabaseFixture) mcp.Credentials { return mcp.Credentials{} }, want: []string{"Save your Metabase URL first"}},
		{name: "plain HTTP instance", creds: func(*metabaseFixture) mcp.Credentials { return mcp.Credentials{"url": "http://metabase.internal:3000"} }, want: []string{"needs an https:// instance URL", "API key option"}},
		{name: "MCP server off", refusal: metabaseRefusal(http.StatusForbidden, "MCP server is not enabled."), want: []string{"MCP server is turned off", "Admin > AI > MCP"}},
		{name: "AI features off", refusal: metabaseRefusal(http.StatusForbidden, "AI features are not enabled."), want: []string{"AI features are turned off", "Admin > AI > MCP"}},
		{name: "proxy in front of Metabase", refusal: metabaseRefusal(http.StatusUnauthorized, `{"error":"missing x-api-key"}`), want: []string{"did not answer like Metabase", "missing x-api-key", "Tailscale", "ask your Metabase admin"}},
		{name: "Site URL differs", siteURL: "https://metabase.example.com", want: []string{"Site URL (Admin > Settings > General)"}},
		{name: "cross-site start refused", header: map[string]string{"Sec-Fetch-Site": "cross-site"}, want: []string{"Same-origin request required"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMetabaseFixture(t)
			f.refuse(tc.refusal)
			f.siteURL = tc.siteURL
			creds := mcp.Credentials{"url": f.server.URL}
			if tc.creds != nil {
				creds = tc.creds(f)
			}
			ws, reg, cfg := setupTestWeb()
			reg.integrations["metabase"] = &mockIntegration{name: "metabase"}
			cfg.cfg.Integrations["metabase"] = &mcp.IntegrationConfig{Credentials: creds}
			started := startMetabaseOAuth(t, ws, tc.header)
			for _, want := range tc.want {
				assert.Contains(t, started["error"], want)
			}
			assert.Empty(t, started["authorize_url"])
		})
	}
}

func TestMetabaseSetupShowsHealthError(t *testing.T) {
	f := newMetabaseFixture(t)
	ws, reg, cfg := setupTestWeb()
	integration := metabase.New()
	t.Cleanup(func() { assert.NoError(t, integration.(io.Closer).Close()) })
	reg.integrations["metabase"] = integration
	ic := &mcp.IntegrationConfig{Enabled: true, Credentials: mcp.Credentials{"url": f.server.URL, "mcp_access_token": metabaseFixtureToken}}
	cfg.cfg.Integrations["metabase"] = ic
	require.NoError(t, integration.Configure(t.Context(), ic.Credentials))
	f.refuse(metabaseRefusal(http.StatusForbidden, "MCP server is not enabled."))
	require.False(t, integration.Healthy(t.Context()))
	ws.publishModeHealth("metabase", ic, healthEntry{Enabled: true, CheckedAt: time.Now()})

	rr := httptest.NewRecorder()
	ws.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/integrations/metabase/setup", nil))
	body := rr.Body.String()
	assert.Contains(t, body, "Connection Error")
	assert.Contains(t, body, `id="metabase-health-error"`)
	assert.Contains(t, body, "Ask a Metabase admin to turn it on under Admin &gt; AI &gt; MCP")
}

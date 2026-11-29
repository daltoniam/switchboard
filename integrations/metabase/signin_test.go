package metabase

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
	"github.com/daltoniam/switchboard/remotemcp"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixtureToken = "metabase-oauth-token"

// The 401 challenge and body a Metabase v1.65.6 instance sends to an
// unauthenticated initialize.
const (
	challengeBody   = `{"jsonrpc":"2.0","error":{"code":-32603,"message":"Authentication required"},"id":1}`
	challengeScopes = "agent:content:read agent:query:run agent:content:write agent:sql:run agent:delivery:write"
)

func challengeHeader(origin string) string {
	return `Bearer realm="mcp", resource_metadata="` + origin + `/.well-known/oauth-protected-resource/api/metabase-mcp", scope="` + challengeScopes + `"`
}

// mcpFixture is a fake Metabase serving its MCP endpoint, the REST API used
// in API key mode, and, when oauth is set, OAuth discovery.
type mcpFixture struct {
	server *httptest.Server
	mu     sync.Mutex
	calls  []string
	rest   []string
	// refusal, when set, is how Metabase answers every MCP request, such
	// as the 403 of a disabled MCP server.
	refusal func(w http.ResponseWriter)
	bearers []string
	oauth   http.Handler
	// toolError, when set, makes every tool return it as its own error.
	toolError string
	// listGate, when set, holds every tools/list until it is closed.
	listGate chan struct{}
}

func newMCPFixture(t *testing.T) *mcpFixture {
	t.Helper()
	f := &mcpFixture{}
	notDestructive, destructive := false, true
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fake-metabase", Version: "v1.65.6"}, nil)
	tools := []*mcpsdk.Tool{
		{Name: "search", Description: "Find content across the Metabase instance by relevance.", Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &notDestructive}},
		{Name: "execute_query", Description: "Validate and execute a structured (MBQL) query.", Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &notDestructive}},
		{Name: "execute_sql", Description: "Execute a raw SQL string.", Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: &destructive}},
		{Name: "question_write", Description: "Create, update, or archive a saved question.", Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: &notDestructive}},
		{Name: "refresh_ui_credential", Description: "Refresh the scoped credential used by a Metabase MCP App.", Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true}, Meta: mcpsdk.Meta{"ui": map[string]any{"visibility": []any{"app"}}}},
	}
	for _, tool := range tools {
		tool.InputSchema = map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string", "description": "Search terms"}}}
		server.AddTool(tool, func(_ context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			f.mu.Lock()
			f.calls = append(f.calls, req.Params.Name)
			toolError := f.toolError
			f.mu.Unlock()
			if toolError != "" {
				return &mcpsdk.CallToolResult{IsError: true, Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: toolError}}}, nil
			}
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "{}"}}, StructuredContent: map[string]any{"tool": req.Params.Name, "source": "mcp"}}, nil
		})
	}
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return server }, &mcpsdk.StreamableHTTPOptions{JSONResponse: true})
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == mcpPath:
			f.serveMCP(w, r, handler)
		case strings.HasPrefix(r.URL.Path, "/api/"):
			f.mu.Lock()
			f.rest = append(f.rest, r.URL.Path)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":1,"name":"REST result","model":"card"}]}`)
		case f.oauth != nil:
			f.oauth.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *mcpFixture) serveMCP(w http.ResponseWriter, r *http.Request, handler http.Handler) {
	f.mu.Lock()
	f.bearers = append(f.bearers, r.Header.Get("Authorization"))
	refusal := f.refusal
	f.mu.Unlock()
	if refusal != nil {
		refusal(w)
		return
	}
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	f.mu.Lock()
	gate := f.listGate
	f.mu.Unlock()
	if gate != nil && strings.Contains(string(body), `"tools/list"`) {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	if r.Header.Get("Authorization") != "Bearer "+fixtureToken {
		w.Header().Set("WWW-Authenticate", challengeHeader(f.server.URL))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, challengeBody)
		return
	}
	handler.ServeHTTP(w, r)
}

func (f *mcpFixture) refuse(fn func(w http.ResponseWriter)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusal = fn
}

func plainRefusal(status int, body string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func signedIn(t *testing.T, f *mcpFixture) *metabase {
	t.Helper()
	m := New().(*metabase)
	t.Cleanup(func() { assert.NoError(t, m.Close()) })
	require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": f.server.URL, remotemcp.CredKeyAccessToken: fixtureToken}))
	return m
}

func findTool(tools []mcp.ToolDefinition, name mcp.ToolName) (mcp.ToolDefinition, bool) {
	for _, tool := range tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return mcp.ToolDefinition{}, false
}

func TestCredentialKeys(t *testing.T) {
	m := New()
	assert.Equal(t, []string{"url"}, m.(mcp.PlainTextCredentials).PlainTextKeys())
	assert.ElementsMatch(t, []string{"api_key", "mcp_access_token"}, m.(mcp.OptionalCredentials).OptionalKeys())
}

func TestConfigure_SelectsMode(t *testing.T) {
	tests := []struct {
		name       string
		creds      mcp.Credentials
		wantErr    string
		wantNative bool
		wantHosted bool
	}{
		{name: "existing API key config", creds: mcp.Credentials{"url": "http://metabase.internal:3000/", "api_key": "mb_key"}, wantNative: true},
		{name: "sign-in", creds: mcp.Credentials{"url": "https://metabase.example.com", "mcp_access_token": "t"}, wantHosted: true},
		{name: "API key wins over a sign-in", creds: mcp.Credentials{"url": "https://metabase.example.com", "api_key": "mb_key", "mcp_access_token": "t"}, wantNative: true},
		{name: "no credential", creds: mcp.Credentials{"url": "https://metabase.example.com"}, wantErr: "api_key is required"},
		{name: "API key without url", creds: mcp.Credentials{"api_key": "mb_key"}, wantErr: "url is required"},
		{name: "sign-in over plain HTTP", creds: mcp.Credentials{"url": "http://metabase.example.com", "mcp_access_token": "t"}, wantErr: "needs an https:// instance URL"},
		{name: "sign-in without url", creds: mcp.Credentials{"mcp_access_token": "t"}, wantErr: "url is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := New().(*metabase)
			t.Cleanup(func() { assert.NoError(t, m.Close()) })
			err := m.Configure(context.Background(), tt.creds)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantNative, m.native != nil)
			assert.Equal(t, tt.wantHosted, m.hosted != nil)
		})
	}
}

func TestSignIn_ToolsComeFromServer(t *testing.T) {
	f := newMCPFixture(t)
	m := signedIn(t, f)
	tools := m.Tools()
	require.Len(t, tools, 4, "the app-only tool is not offered to the model")
	want := map[mcp.ToolName]mcp.ToolAccess{
		"metabase_search":         mcp.AccessRead,
		"metabase_execute_query":  mcp.AccessRead,
		"metabase_execute_sql":    mcp.AccessDestructive,
		"metabase_question_write": mcp.AccessWrite,
	}
	for name, access := range want {
		tool, ok := findTool(tools, name)
		require.True(t, ok, name)
		assert.Equal(t, access, tool.Access, name)
		assert.Equal(t, "Search terms", tool.Parameters["query"])
	}
	search, _ := findTool(tools, "metabase_search")
	assert.Contains(t, search.Description, "Start here")
	_, native := findTool(tools, "metabase_list_databases")
	assert.False(t, native, "native tools are not offered while signed in")
}

func TestUnconfigured_ToolsAreNativeCatalog(t *testing.T) {
	tools := New().Tools()
	assert.Len(t, tools, len(nativeTools))
	for _, tool := range tools {
		assert.True(t, tool.Access.Declared(), "%s declares Access", tool.Name)
	}
}

func TestRouting_SharedNamesFollowActiveMode(t *testing.T) {
	f := newMCPFixture(t)
	m := New().(*metabase)
	t.Cleanup(func() { assert.NoError(t, m.Close()) })

	require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": f.server.URL, "api_key": "mb_key"}))
	result, err := m.Execute(context.Background(), "metabase_search", map[string]any{"query": "revenue"})
	require.NoError(t, err)
	require.False(t, result.IsError, result.Data)
	assert.Contains(t, result.Data, "REST result")
	_, ok := m.CompactSpec("metabase_search")
	assert.True(t, ok, "API key mode compacts REST responses")

	require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": f.server.URL, "mcp_access_token": fixtureToken}))
	for _, name := range []mcp.ToolName{"metabase_search", "metabase_execute_query"} {
		result, err = m.Execute(context.Background(), name, map[string]any{"query": "revenue"})
		require.NoError(t, err)
		require.False(t, result.IsError, result.Data)
		assert.Contains(t, result.Data, `"source":"mcp"`, name)
		_, ok = m.CompactSpec(name)
		assert.False(t, ok, "a native spec never projects an MCP response for %s", name)
		_, ok = m.MaxBytes(name)
		assert.False(t, ok)
	}
	result, err = m.Execute(context.Background(), "metabase_list_databases", nil)
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Data, "unknown tool")

	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, []string{"/api/search"}, f.rest, "only the API key call reached the REST API")
	assert.Equal(t, []string{"search", "execute_query"}, f.calls)
}

func TestSignIn_ErrorsAreExplained(t *testing.T) {
	tests := []struct {
		name    string
		token   string
		refusal func(w http.ResponseWriter)
		want    string
	}{
		{name: "MCP server off", token: fixtureToken, refusal: plainRefusal(http.StatusForbidden, "MCP server is not enabled."), want: "Admin > AI > MCP"},
		{name: "AI features off", token: fixtureToken, refusal: plainRefusal(http.StatusForbidden, "AI features are not enabled."), want: "turn on AI features under Admin > AI"},
		{name: "revoked token", token: "revoked-token", want: "Sign in with Metabase again"},
		{name: "proxy in front", token: fixtureToken, refusal: plainRefusal(http.StatusUnauthorized, `{"error":"missing x-api-key"}`), want: "did not answer like Metabase"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMCPFixture(t)
			f.refuse(tt.refusal)
			m := New().(*metabase)
			t.Cleanup(func() { assert.NoError(t, m.Close()) })
			require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": f.server.URL, "mcp_access_token": tt.token}))

			assert.False(t, m.Healthy(context.Background()))
			require.Error(t, HealthError(m))
			assert.Contains(t, HealthError(m).Error(), tt.want)

			result, err := m.Execute(context.Background(), "metabase_search", nil)
			require.NoError(t, err)
			require.True(t, result.IsError)
			assert.Contains(t, result.Data, tt.want)
		})
	}
}

func TestSignIn_CallRefusedMidSessionIsExplained(t *testing.T) {
	f := newMCPFixture(t)
	m := signedIn(t, f)
	require.True(t, m.Healthy(context.Background()))
	assert.NoError(t, HealthError(m))
	f.refuse(plainRefusal(http.StatusForbidden, "MCP server is not enabled."))

	result, err := m.Execute(context.Background(), "metabase_search", nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, result.Data, ErrMCPDisabled.Error())
	assert.Contains(t, result.Data, "the call failed with")
}

func TestSignIn_ToolErrorIsNotProbed(t *testing.T) {
	f := newMCPFixture(t)
	f.toolError = "Forbidden"
	m := signedIn(t, f)
	require.True(t, m.Healthy(context.Background()))
	f.mu.Lock()
	before := len(f.bearers)
	f.mu.Unlock()

	result, err := m.Execute(context.Background(), "metabase_search", nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Equal(t, "Forbidden", result.Data, "the tool's own error is returned as is")
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Len(t, f.bearers, before+1, "only the tool call reached Metabase, no diagnostic probe")
}

func TestSignIn_NewTokenRereadsTools(t *testing.T) {
	f := newMCPFixture(t)
	m := signedIn(t, f)
	require.True(t, m.Healthy(context.Background()))
	hosted := m.hosted
	_, known := hosted.Cached()
	require.True(t, known)

	require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": f.server.URL, "mcp_access_token": "other-token"}))
	assert.Same(t, hosted, m.hosted, "the same instance keeps its session")
	_, known = hosted.Cached()
	assert.False(t, known, "a new login may carry different consent")

	require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": f.server.URL, "api_key": "mb_key"}))
	assert.Nil(t, m.hosted)
	assert.True(t, hosted.Ended(), "switching to API key mode ends the MCP session")
}

func TestClose_IsIdempotent(t *testing.T) {
	f := newMCPFixture(t)
	m := signedIn(t, f)
	hosted := m.hosted
	require.NoError(t, m.Close())
	require.NoError(t, m.Close())
	assert.True(t, hosted.Ended())
	assert.Len(t, m.Tools(), len(nativeTools))
	result, err := m.Execute(context.Background(), "metabase_search", nil)
	require.NoError(t, err)
	assert.True(t, result.IsError)
}

func TestToolsChangedHook_FiresForLateList(t *testing.T) {
	previous := firstListWait
	firstListWait = 50 * time.Millisecond
	t.Cleanup(func() { firstListWait = previous })
	f := newMCPFixture(t)
	f.listGate = make(chan struct{})
	m := New().(*metabase)
	t.Cleanup(func() { assert.NoError(t, m.Close()) })
	changed := make(chan struct{}, 1)
	SetToolsChangedHook(m, func() { changed <- struct{}{} })
	require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": f.server.URL, "mcp_access_token": fixtureToken}))

	assert.Empty(t, m.Tools(), "Tools returns while the first listing is still held")
	select {
	case <-changed:
		t.Fatal("search was told about a list that has not arrived")
	default:
	}
	close(f.listGate)
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("search was not told about the late tool list")
	}
	assert.Len(t, m.Tools(), 4)
}

// sharedStore is a config service that only supports shared updates, which
// is all renewal uses.
type sharedStore struct {
	mcp.ConfigService
	mu    sync.Mutex
	creds mcp.Credentials
}

func (s *sharedStore) UpdateIntegrationShared(_ context.Context, _ string, update func(*mcp.IntegrationConfig) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ic := &mcp.IntegrationConfig{Enabled: true, Credentials: maps.Clone(s.creds)}
	if err := update(ic); err != nil {
		return err
	}
	s.creds = ic.Credentials
	return nil
}

func TestSignIn_RenewsTokenBeforeExpiry(t *testing.T) {
	f := newMCPFixture(t)
	var mu sync.Mutex
	var refreshes []url.Values
	f.oauth = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := f.server.URL
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/api/metabase-mcp":
			_ = json.NewEncoder(w).Encode(map[string]any{"resource": origin + mcpPath, "authorization_servers": []string{origin}, "scopes_supported": strings.Fields(challengeScopes)})
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": origin, "authorization_endpoint": origin + "/oauth/authorize", "token_endpoint": origin + "/oauth/token"})
		case "/oauth/token":
			_ = r.ParseForm()
			mu.Lock()
			refreshes = append(refreshes, r.PostForm)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fixtureToken, "refresh_token": "refresh-2", "expires_in": 3600})
		default:
			http.NotFound(w, r)
		}
	})
	expiring := mcp.Credentials{
		"url":                         f.server.URL,
		remotemcp.CredKeyAccessToken:  "old-token",
		remotemcp.CredKeyRefreshToken: "refresh-1",
		remotemcp.CredKeyTokenExpiry:  time.Now().Add(time.Minute).UTC().Format(time.RFC3339),
		remotemcp.CredKeyTokenIssued:  time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		remotemcp.CredKeyClientID:     "client-1",
	}
	store := &sharedStore{creds: maps.Clone(expiring)}
	m := New().(*metabase)
	t.Cleanup(func() { _ = m.Close() })
	SetConfigService(m, store)
	require.NoError(t, m.Configure(context.Background(), expiring))

	result, err := m.Execute(context.Background(), "metabase_search", nil)
	require.NoError(t, err)
	require.False(t, result.IsError, result.Data)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, refreshes, 1)
	assert.Equal(t, "refresh-1", refreshes[0].Get("refresh_token"))
	assert.Equal(t, f.server.URL+mcpPath, refreshes[0].Get("resource"), "the renewed token stays bound to the MCP resource")
	f.mu.Lock()
	assert.NotContains(t, f.bearers, "Bearer old-token")
	f.mu.Unlock()
	store.mu.Lock()
	assert.Equal(t, "refresh-2", store.creds[remotemcp.CredKeyRefreshToken])
	store.mu.Unlock()
}

func TestDiagnose_SkipsReplacedSession(t *testing.T) {
	old := newMCPFixture(t)
	current := newMCPFixture(t)
	m := signedIn(t, old)
	stale := m.hosted
	require.NoError(t, m.Configure(context.Background(), mcp.Credentials{"url": current.server.URL, remotemcp.CredKeyAccessToken: "new-instance-token"}))
	require.NotSame(t, stale, m.hosted)

	assert.NoError(t, m.diagnose(context.Background(), stale))
	old.mu.Lock()
	defer old.mu.Unlock()
	assert.NotContains(t, old.bearers, "Bearer new-instance-token", "the new instance's token never reaches the old one")
}

func TestNativeTools_ArchiveCapableUpdatesAreDestructive(t *testing.T) {
	for _, name := range []mcp.ToolName{"metabase_update_card", "metabase_update_dashboard", "metabase_update_collection", "metabase_delete_card", "metabase_delete_dashboard", "metabase_execute_query"} {
		tool, ok := findTool(nativeTools, name)
		require.True(t, ok, name)
		assert.Equal(t, mcp.AccessDestructive, tool.Access, "%s can archive, delete, or run arbitrary SQL", name)
	}
}

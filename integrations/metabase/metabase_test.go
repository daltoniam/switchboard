package metabase

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	i := New()
	require.NotNil(t, i)
	assert.Equal(t, "metabase", i.Name())
}

func TestConfigure_Success(t *testing.T) {
	i := New()
	err := i.Configure(context.Background(), mcp.Credentials{"api_key": "mb_key", "url": "https://metabase.example.com"})
	assert.NoError(t, err)
}

func TestConfigure_MissingAPIKey(t *testing.T) {
	i := New()
	err := i.Configure(context.Background(), mcp.Credentials{"api_key": "", "url": "https://metabase.example.com"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "api_key is required")
}

func TestConfigure_MissingURL(t *testing.T) {
	i := New()
	err := i.Configure(context.Background(), mcp.Credentials{"api_key": "key", "url": ""})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "url is required")
}

func TestConfigure_TrimsTrailingSlash(t *testing.T) {
	m := &metabase{}
	err := m.Configure(context.Background(), mcp.Credentials{"api_key": "key", "url": "https://metabase.example.com/"})
	assert.NoError(t, err)
	require.NotNil(t, m.native)
	assert.Equal(t, "https://metabase.example.com", m.native.baseURL)
}

func TestTools(t *testing.T) {
	i := New()
	tools := i.Tools()
	assert.NotEmpty(t, tools)

	for _, tool := range tools {
		assert.NotEmpty(t, tool.Name, "tool has empty name")
		assert.NotEmpty(t, tool.Description, "tool %s has empty description", tool.Name)
	}
}

func TestTools_AllHaveMetabasePrefix(t *testing.T) {
	i := New()
	for _, tool := range i.Tools() {
		assert.Contains(t, tool.Name, "metabase_", "tool %s missing metabase_ prefix", tool.Name)
	}
}

func TestTools_NoDuplicateNames(t *testing.T) {
	i := New()
	seen := make(map[mcp.ToolName]bool)
	for _, tool := range i.Tools() {
		assert.False(t, seen[tool.Name], "duplicate tool name: %s", tool.Name)
		seen[tool.Name] = true
	}
}

func TestExecute_UnknownTool(t *testing.T) {
	m := &metabase{native: newClient("key", "http://localhost")}
	result, err := m.Execute(context.Background(), "metabase_nonexistent", nil)
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Data, "unknown tool")
}

func TestDispatchMap_AllToolsCovered(t *testing.T) {
	i := New()
	for _, tool := range i.Tools() {
		_, ok := dispatch[tool.Name]
		assert.True(t, ok, "tool %s has no dispatch handler", tool.Name)
	}
}

func TestDispatchMap_NoOrphanHandlers(t *testing.T) {
	i := New()
	toolNames := make(map[mcp.ToolName]bool)
	for _, tool := range i.Tools() {
		toolNames[tool.Name] = true
	}
	for name := range dispatch {
		assert.True(t, toolNames[name], "dispatch handler %s has no tool definition", name)
	}
}

// --- HTTP helper tests ---

func TestDoRequest_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "test-key", r.Header.Get("x-api-key"))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":1}`))
	}))
	defer ts.Close()

	m := &client{apiKey: "test-key", baseURL: ts.URL, client: ts.Client()}
	data, err := m.get(context.Background(), "/api/test")
	require.NoError(t, err)
	assert.Contains(t, string(data), "1")
}

func TestDoRequest_APIError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"message":"unauthorized"}`))
	}))
	defer ts.Close()

	m := &client{apiKey: "bad-key", baseURL: ts.URL, client: ts.Client()}
	_, err := m.get(context.Background(), "/api/test")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "metabase API error (401)")
}

func TestDoRequest_204NoContent(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(204)
	}))
	defer ts.Close()

	m := &client{apiKey: "key", baseURL: ts.URL, client: ts.Client()}
	data, err := m.doRequest(context.Background(), "DELETE", "/api/test", nil)
	require.NoError(t, err)
	assert.Contains(t, string(data), "success")
}

func TestPost(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		assert.Equal(t, "val", body["key"])
		w.Write([]byte(`{"created":true}`))
	}))
	defer ts.Close()

	m := &client{apiKey: "key", baseURL: ts.URL, client: ts.Client()}
	data, err := m.post(context.Background(), "/api/test", map[string]string{"key": "val"})
	require.NoError(t, err)
	assert.Contains(t, string(data), "created")
}

// --- helper function tests ---

func TestRawResult(t *testing.T) {
	data := json.RawMessage(`{"key":"value"}`)
	result, err := mcp.RawResult(data)
	require.NoError(t, err)
	assert.False(t, result.IsError)
	assert.Equal(t, `{"key":"value"}`, result.Data)
}

func TestErrResult(t *testing.T) {
	result, err := mcp.ErrResult(fmt.Errorf("test error"))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Equal(t, "test error", result.Data)
}

func TestDoRequest_Redirects(t *testing.T) {
	var leaked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = append(leaked, r.Header.Get("x-api-key"))
		w.Write([]byte(`{"elsewhere":true}`))
	}))
	defer other.Close()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cross":
			http.Redirect(w, r, other.URL+"/api/user/current", http.StatusFound)
		case "/api/same":
			http.Redirect(w, r, ts.URL+"/api/final", http.StatusFound)
		case "/api/final":
			assert.Equal(t, "key", r.Header.Get("x-api-key"))
			w.Write([]byte(`{"final":true}`))
		}
	}))
	defer ts.Close()
	tests := []struct {
		name, path, wantErr, wantBody string
	}{
		{name: "same origin is followed", path: "/api/same", wantBody: "final"},
		{name: "another origin is refused", path: "/api/cross", wantErr: "refusing to follow a redirect"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := newClient("key", ts.URL).get(context.Background(), "%s", tt.path)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, string(data), tt.wantBody)
		})
	}
	assert.Empty(t, leaked, "the API key never reaches another origin")
}

func TestDoRequest_ResponseTooLarge(t *testing.T) {
	previous := maxResponseBytes
	maxResponseBytes = 16
	t.Cleanup(func() { maxResponseBytes = previous })
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"data":"more than sixteen bytes"}`))
	}))
	defer ts.Close()
	_, err := newClient("key", ts.URL).get(context.Background(), "/api/dataset")
	require.ErrorContains(t, err, "is larger than")
}

func TestDoRequest_UnfollowedRedirectIsAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusFound)
	}))
	defer ts.Close()
	c := newClient("key", ts.URL)
	_, err := c.get(context.Background(), "/api/user/current")
	require.ErrorContains(t, err, "metabase API error (302)")
	assert.False(t, c.healthy(context.Background()))
}

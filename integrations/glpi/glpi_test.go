package glpi

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const computerFixture = `{"id":3,"name":"Approved Computer","serial":"SN-3","otherserial":"INV-3","states_id":1,"locations_id":2,"computermodels_id":4,"entities_id":7,"date_mod":"2026-10-23 12:00:00","contact":"PII_SENTINEL","comment":"SECRET_SENTINEL","uuid":"SECRET_SENTINEL"}`
const profileFixture = `{"active_profile":{"id":9,"name":"Computer Reader","interface":"central","is_default":0,"computer":1,"ticket":0,"config":0,"entities":[{"id":7,"is_recursive":0}]}}`

func fixture(t *testing.T, overrides map[string]string, handle http.HandlerFunc) (*glpi, mcp.Credentials, *atomic.Int32) {
	t.Helper()
	var initializations atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "fixture-app", r.Header.Get("App-Token"))
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/prefix/apirest.php/")
		if path == "initSession" {
			initializations.Add(1)
			assert.Equal(t, "user_token fixture-user", r.Header.Get("Authorization"))
			assert.Empty(t, r.Header.Get("Session-Token"))
			assert.Equal(t, "false", r.URL.Query().Get("get_full_session"))
		} else {
			assert.Empty(t, r.Header.Get("Authorization"))
			assert.Equal(t, "fixture-session", r.Header.Get("Session-Token"))
		}
		if value, ok := overrides[path]; ok {
			_, _ = io.WriteString(w, value)
			return
		}
		switch path {
		case "initSession":
			_, _ = io.WriteString(w, `{"session_token":"fixture-session"}`)
		case "getMyProfiles":
			_, _ = io.WriteString(w, `{"myprofiles":[{"id":9,"name":"Computer Reader","entities":[{"id":7,"is_recursive":0}]}]}`)
		case "getActiveProfile":
			_, _ = io.WriteString(w, profileFixture)
		case "getActiveEntities":
			_, _ = io.WriteString(w, `{"active_entity":{"id":7,"active_entity_recursive":false,"active_entities":[{"id":7}]}}`)
		case "killSession":
			_, _ = io.WriteString(w, `true`)
		default:
			handle(w, r)
		}
	}))
	t.Cleanup(server.Close)
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	creds := mcp.Credentials{"base_url": server.URL + "/prefix", "user_token": "fixture-user", "app_token": "fixture-app", "profile_id": "9", "entity_id": "7", "ca_cert": cert}
	adapter := New().(*glpi)
	require.NoError(t, adapter.Configure(t.Context(), creds))
	t.Cleanup(func() { require.NoError(t, adapter.Close()) })
	return adapter, creds, &initializations
}

func execute(t *testing.T, adapter mcp.Integration, name mcp.ToolName, args map[string]any) *mcp.ToolResult {
	t.Helper()
	result, err := adapter.Execute(t.Context(), name, args)
	require.NoError(t, err)
	require.NotNil(t, result)
	return result
}

func TestConfigure(t *testing.T) {
	for _, test := range []struct{ name, key, value string }{
		{"missing URL", "base_url", ""}, {"HTTP", "base_url", "http://localhost"},
		{"query", "base_url", "https://example.com?secret=1"}, {"fragment", "base_url", "https://example.com#secret"},
		{"encoded path", "base_url", "https://example.com/%2e%2e"}, {"traversal", "base_url", "https://example.com/a/../b"},
		{"bad port", "base_url", "https://example.com:99999"}, {"userinfo", "base_url", "https://user@example.com"},
		{"missing user token", "user_token", ""}, {"token whitespace", "user_token", "secret\n"},
		{"app token whitespace", "app_token", "secret\n"}, {"missing profile", "profile_id", ""},
		{"negative profile", "profile_id", "-1"}, {"zero profile", "profile_id", "0"},
		{"missing entity", "entity_id", ""}, {"entity path", "entity_id", "7/Computer"},
		{"invalid CA", "ca_cert", "not PEM"},
	} {
		t.Run(test.name, func(t *testing.T) {
			creds := mcp.Credentials{"base_url": "https://example.com", "user_token": "secret", "profile_id": "9", "entity_id": "7"}
			creds[test.key] = test.value
			err := New().Configure(t.Context(), creds)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret")
		})
	}
	adapter := New().(*glpi)
	require.NoError(t, adapter.Configure(t.Context(), mcp.Credentials{"base_url": "https://example.com/sub", "user_token": "token", "profile_id": "9", "entity_id": "0"}))
	require.NoError(t, adapter.Close())
}

func TestAuthorizationBoundary(t *testing.T) {
	for _, test := range []struct{ name, route, body string }{
		{"multiple profiles", "getMyProfiles", `{"myprofiles":[{"id":9,"entities":[{"id":7,"is_recursive":0}]},{"id":4,"entities":[{"id":7,"is_recursive":0}]}]}`},
		{"wrong profile", "getMyProfiles", `{"myprofiles":[{"id":8,"entities":[{"id":7,"is_recursive":0}]}]}`},
		{"recursive assignment", "getMyProfiles", `{"myprofiles":[{"id":9,"entities":[{"id":7,"is_recursive":1}]}]}`},
		{"other entity", "getActiveEntities", `{"active_entity":{"id":8,"active_entity_recursive":false,"active_entities":[{"id":8}]}}`},
		{"recursive context", "getActiveEntities", `{"active_entity":{"id":7,"active_entity_recursive":true,"active_entities":[{"id":7}]}}`},
		{"missing context", "getActiveEntities", `{}`},
		{"write grant", "getActiveProfile", strings.Replace(profileFixture, `"computer":1`, `"computer":3`, 1)},
		{"ticket grant", "getActiveProfile", strings.Replace(profileFixture, `"ticket":0`, `"ticket":1`, 1)},
		{"unknown grant", "getActiveProfile", strings.Replace(profileFixture, `"config":0`, `"plugin_secret":1`, 1)},
		{"missing read grant", "getActiveProfile", strings.Replace(profileFixture, `"computer":1,`, ``, 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			var reads atomic.Int32
			adapter, _, _ := fixture(t, map[string]string{test.route: test.body}, func(w http.ResponseWriter, _ *http.Request) {
				reads.Add(1)
				_, _ = io.WriteString(w, computerFixture)
			})
			result := execute(t, adapter, "glpi_get_computer", map[string]any{"computer_id": 3})
			require.True(t, result.IsError, result.Data)
			require.Zero(t, reads.Load())
		})
	}
}

func TestComputerProjectionAndPaging(t *testing.T) {
	adapter, _, initialized := fixture(t, nil, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "false", r.URL.Query().Get("get_hateoas"))
		assert.Equal(t, "false", r.URL.Query().Get("expand_dropdowns"))
		if r.URL.Path == "/prefix/apirest.php/Computer" {
			assert.Equal(t, "0-0", r.URL.Query().Get("range"))
			assert.Equal(t, "id", r.URL.Query().Get("sort"))
			assert.Equal(t, "ASC", r.URL.Query().Get("order"))
			assert.Equal(t, "false", r.URL.Query().Get("is_deleted"))
			assert.Equal(t, "A & B", r.URL.Query().Get("searchText[name]"))
			w.Header().Set("Content-Range", "0-0/2")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "["+computerFixture+"]")
			return
		}
		assert.Equal(t, "/prefix/apirest.php/Computer/3", r.URL.Path)
		_, _ = io.WriteString(w, computerFixture)
	})
	for _, test := range []struct {
		name mcp.ToolName
		args map[string]any
	}{
		{"glpi_list_computers", map[string]any{"limit": 1, "name_search": "A & B"}},
		{"glpi_get_computer", map[string]any{"computer_id": 3}},
	} {
		t.Run(string(test.name), func(t *testing.T) {
			result := execute(t, adapter, test.name, test.args)
			require.False(t, result.IsError, result.Data)
			require.Contains(t, result.Data, "Approved Computer")
			require.NotContains(t, result.Data, "SENTINEL")
			fields, ok := adapter.CompactSpec(test.name)
			require.True(t, ok)
			var data any
			require.NoError(t, json.Unmarshal([]byte(result.Data), &data))
			if test.name == "glpi_list_computers" {
				page, ok := data.(map[string]any)
				require.True(t, ok)
				require.Equal(t, float64(1), page["next_offset"])
				require.Equal(t, float64(2), page["total"])
				require.Equal(t, true, page["has_more"])
				require.Equal(t, true, page["pagination_known"])
				require.Equal(t, float64(0), page["offset"])
				require.Equal(t, float64(1), page["returned_count"])
			}
			compacted := mcp.CompactAny(data, fields)
			encoded, err := json.Marshal(compacted)
			require.NoError(t, err)
			require.Contains(t, string(encoded), "Approved Computer")
			require.NotContains(t, string(encoded), "SENTINEL")
		})
	}
	require.Equal(t, int32(1), initialized.Load())
}

func TestInvalidArguments(t *testing.T) {
	var reads atomic.Int32
	adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if strings.HasSuffix(r.URL.Path, "/Computer") {
			_, _ = io.WriteString(w, "["+computerFixture+"]")
			return
		}
		_, _ = io.WriteString(w, computerFixture)
	})
	t.Run("valid responses", func(t *testing.T) {
		for _, tool := range []mcp.ToolName{"glpi_list_computers", "glpi_get_computer"} {
			t.Run(string(tool), func(t *testing.T) {
				args := map[string]any{}
				if tool == "glpi_get_computer" {
					args["computer_id"] = 3
				}
				before := reads.Load()
				result := execute(t, adapter, tool, args)
				require.False(t, result.IsError, result.Data)
				require.Contains(t, result.Data, "Approved Computer")
				require.Equal(t, before+1, reads.Load())
			})
		}
	})
	for _, test := range []struct {
		name string
		tool mcp.ToolName
		args map[string]any
	}{
		{"negative offset", "glpi_list_computers", map[string]any{"offset": -1}},
		{"large offset", "glpi_list_computers", map[string]any{"offset": 10001}},
		{"large limit", "glpi_list_computers", map[string]any{"limit": 51}},
		{"zero limit", "glpi_list_computers", map[string]any{"limit": 0}},
		{"fractional limit", "glpi_list_computers", map[string]any{"limit": 1.5}},
		{"fractional offset", "glpi_list_computers", map[string]any{"offset": 0.5}},
		{"boolean search", "glpi_list_computers", map[string]any{"name_search": true}},
		{"fraction", "glpi_get_computer", map[string]any{"computer_id": 1.5}},
		{"path", "glpi_get_computer", map[string]any{"computer_id": "3/../User"}},
		{"missing ID", "glpi_get_computer", nil},
		{"extra argument", "glpi_list_computers", map[string]any{"itemtype": "User"}},
		{"long search", "glpi_list_computers", map[string]any{"name_search": strings.Repeat("x", 129)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := reads.Load()
			result := execute(t, adapter, test.tool, test.args)
			require.True(t, result.IsError, result.Data)
			require.Equal(t, before, reads.Load(), "invalid arguments must not reach the computer handler")
		})
	}
}

func TestResponseBoundaries(t *testing.T) {
	for _, test := range []struct{ name, body, message string }{
		{"wrong entity", strings.Replace(computerFixture, `"entities_id":7`, `"entities_id":8`, 1), "identity or entity boundary mismatch"},
		{"missing entity", strings.Replace(computerFixture, `"entities_id":7,`, ``, 1), "identity or entity boundary mismatch"},
		{"missing id", strings.Replace(computerFixture, `"id":3,`, ``, 1), "identity or entity boundary mismatch"},
		{"invalid JSON", `<html>SECRET_SENTINEL</html>`, "malformed JSON response"},
		{"oversized", strings.Replace(computerFixture, "Approved Computer", strings.Repeat("x", 2*1024*1024), 1), "decoded response exceeds 2 MiB"},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, test.body) })
			result := execute(t, adapter, "glpi_get_computer", map[string]any{"computer_id": 3})
			require.True(t, result.IsError, result.Data)
			require.Contains(t, result.Data, test.message)
			require.NotContains(t, result.Data, "SENTINEL")
		})
	}
}

func TestConcurrentSessionAndClose(t *testing.T) {
	adapter, creds, initialized := fixture(t, nil, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, computerFixture) })
	results := make([]struct {
		result *mcp.ToolResult
		err    error
	}, 8)
	var workers sync.WaitGroup
	for i := range results {
		workers.Go(func() {
			results[i].result, results[i].err = adapter.Execute(t.Context(), "glpi_get_computer", map[string]any{"computer_id": 3})
		})
	}
	workers.Wait()
	for i, outcome := range results {
		require.NoError(t, outcome.err, "worker %d", i)
		require.NotNil(t, outcome.result, "worker %d", i)
		require.False(t, outcome.result.IsError, "worker %d: %s", i, outcome.result.Data)
	}
	require.Equal(t, int32(1), initialized.Load())
	require.NoError(t, adapter.Close())
	require.NoError(t, adapter.Close())
	require.False(t, adapter.Healthy(t.Context()))
	require.NoError(t, adapter.Configure(t.Context(), creds))
	require.False(t, execute(t, adapter, "glpi_get_computer", map[string]any{"computer_id": 3}).IsError)
	require.Equal(t, int32(2), initialized.Load())
}

func TestDispatchMap_AllToolsCovered(t *testing.T) {
	for _, tool := range New().Tools() {
		require.Contains(t, dispatch, tool.Name)
	}
}

func TestDispatchMap_NoOrphanHandlers(t *testing.T) {
	for name := range dispatch {
		found := false
		for _, tool := range New().Tools() {
			found = found || tool.Name == name
		}
		require.True(t, found, name)
	}
}

func TestTools(t *testing.T) {
	adapter := New()
	require.Equal(t, "glpi", adapter.Name())
	require.Len(t, adapter.Tools(), 2)
	require.Contains(t, adapter.Tools()[0].Description, "Start here")
	require.False(t, adapter.Healthy(t.Context()))
	require.Contains(t, execute(t, adapter, "unknown", nil).Data, "unknown tool")
	for _, tool := range adapter.Tools() {
		require.Equal(t, mcp.AccessRead, tool.Access)
		require.True(t, strings.HasPrefix(string(tool.Name), "glpi_"))
		require.NotEmpty(t, tool.Description)
		_, ok := adapter.(mcp.FieldCompactionIntegration).CompactSpec(tool.Name)
		require.True(t, ok, fmt.Sprint(tool.Name))
	}
}

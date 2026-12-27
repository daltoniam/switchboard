package typesense

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const collectionFixture = `{"name":"books","num_documents":2,"default_sorting_field":"year","metadata":{"secret":"SECRET_SENTINEL"},"fields":[{"name":"title","type":"string","facet":false,"sort":false,"optional":false,"index":true,"embed":{"api_key":"SECRET_SENTINEL"},"reference":"SECRET_SENTINEL"},{"name":"year","type":"int32","facet":null,"sort":true,"optional":null,"index":true}]}`
const searchFixture = `{"found":2,"page":1,"search_time_ms":3,"search_cutoff":true,"request_params":{"q":"SECRET_SENTINEL"},"hits":[{"document":{"id":"book-1","title":"SECRET_SENTINEL"},"text_match":578730123365187705,"highlights":[{"snippet":"SECRET_SENTINEL"}]},{"document":{},"text_match_info":{"secret":"SECRET_SENTINEL"}}]}`

func fixture(t *testing.T, handler http.HandlerFunc) (*typesense, mcp.Credentials) {
	t.Helper()
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "fixture-key", r.Header.Get("X-TYPESENSE-API-KEY"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		assert.Empty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
	t.Cleanup(provider.Close)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})
	creds := mcp.Credentials{"base_url": provider.URL, "api_key": "fixture-key", "collections": "books,articles", "ca_cert": string(cert)}
	adapter := New().(*typesense)
	require.NoError(t, adapter.Configure(t.Context(), creds))
	adapter.state.schemas["books"] = keywordSchema{fields: map[string]bool{"title": true}, expires: time.Now().Add(time.Minute)}
	t.Cleanup(func() { require.NoError(t, adapter.Close()) })
	return adapter, creds
}

func execute(t *testing.T, adapter mcp.Integration, name mcp.ToolName, args map[string]any) *mcp.ToolResult {
	t.Helper()
	result, err := adapter.Execute(t.Context(), name, args)
	require.NoError(t, err)
	require.NotNil(t, result)
	return result
}

func TestHTTPHandlersUseNonfatalAssertions(t *testing.T) {
	positions := token.NewFileSet()
	source, err := parser.ParseFile(positions, "typesense_test.go", nil, parser.SkipObjectResolution)
	require.NoError(t, err)
	var violations []string
	ast.Inspect(source, func(node ast.Node) bool {
		handler, ok := node.(*ast.FuncLit)
		if !ok {
			return true
		}
		for _, parameter := range handler.Type.Params.List {
			name, ok := parameter.Type.(*ast.SelectorExpr)
			if !ok || name.Sel.Name != "ResponseWriter" {
				continue
			}
			pkg, ok := name.X.(*ast.Ident)
			if !ok || pkg.Name != "http" {
				continue
			}
			ast.Inspect(handler.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				receiver, ok := selector.X.(*ast.Ident)
				if ok && (receiver.Name == "require" || receiver.Name == "t" && (selector.Sel.Name == "Fatal" || selector.Sel.Name == "Fatalf" || selector.Sel.Name == "FailNow")) {
					violations = append(violations, positions.Position(call.Pos()).String())
				}
				return true
			})
			break
		}
		return true
	})
	require.Empty(t, violations, "HTTP handler goroutines must use nonfatal assertions")
}

func TestConfigure(t *testing.T) {
	for _, test := range []struct{ name, key, value string }{
		{"missing URL", "base_url", ""}, {"HTTP", "base_url", "http://localhost"},
		{"userinfo", "base_url", "https://reader:SECRET_SENTINEL@example.com"}, {"query", "base_url", "https://example.com?key=SECRET_SENTINEL"},
		{"fragment", "base_url", "https://example.com#secret"}, {"path", "base_url", "https://example.com/prefix"},
		{"encoded path", "base_url", "https://example.com/%2f"}, {"port", "base_url", "https://example.com:99999"},
		{"empty port", "base_url", "https://example.com:"}, {"missing key", "api_key", ""},
		{"control key", "api_key", "SECRET_SENTINEL\n"}, {"oversize key", "api_key", strings.Repeat("x", 4097)},
		{"missing scope", "collections", ""}, {"wildcard", "collections", "*"}, {"regex", "collections", "books.*"},
		{"empty entry", "collections", "books,,articles"}, {"duplicate", "collections", "books,books"},
		{"traversal", "collections", "../books"}, {"encoded name", "collections", "%62ooks"}, {"invalid CA", "ca_cert", "SECRET_SENTINEL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			creds := mcp.Credentials{"base_url": "https://example.com", "api_key": "key", "collections": "books"}
			creds[test.key] = test.value
			err := New().Configure(t.Context(), creds)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "SECRET_SENTINEL")
		})
	}
}

func TestLifecycle(t *testing.T) {
	adapter := New().(*typesense)
	require.Equal(t, "typesense", adapter.Name())
	require.False(t, adapter.Healthy(t.Context()))
	require.True(t, execute(t, adapter, "typesense_list_collections", nil).IsError)
	require.Contains(t, execute(t, adapter, "unknown", nil).Data, "unknown tool")
	require.Len(t, adapter.Tools(), 3)
	require.Contains(t, adapter.Tools()[0].Description, "Start here")
	seen := map[mcp.ToolName]bool{}
	for _, tool := range adapter.Tools() {
		require.False(t, seen[tool.Name])
		seen[tool.Name] = true
		require.Equal(t, mcp.AccessRead, tool.Access)
		require.NotEmpty(t, tool.Description)
		require.True(t, strings.HasPrefix(string(tool.Name), "typesense_"))
	}
	require.NoError(t, adapter.Close())
	require.NoError(t, adapter.Close())
	configured, creds := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/collections", r.URL.Path)
		assert.Equal(t, "1", r.URL.Query().Get("limit"))
		_, _ = io.WriteString(w, `[]`)
	})
	require.True(t, configured.Healthy(t.Context()))
	require.NoError(t, configured.Close())
	require.False(t, configured.Healthy(t.Context()))
	require.NoError(t, configured.Configure(t.Context(), creds))
	require.True(t, configured.Healthy(t.Context()))
	creds["api_key"] = ""
	require.Error(t, configured.Configure(t.Context(), creds))
	require.False(t, configured.Healthy(t.Context()))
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

func TestReadProjection(t *testing.T) {
	for _, test := range []struct {
		tool                        mcp.ToolName
		path, query, body, expected string
		args                        map[string]any
	}{
		{"typesense_list_collections", "/collections", "exclude_fields=fields&limit=20&offset=0", `[` + collectionFixture + `,{"name":"private","num_documents":9,"metadata":"SECRET_SENTINEL"}]`, `"scanned_this_page":2`, nil},
		{"typesense_get_collection", "/collections/books", "", collectionFixture, `"facet":false`, map[string]any{"collection": "books"}},
		{"typesense_search_documents", "/collections/books/documents/search", "enable_highlight_v1=false&highlight_fields=none&include_fields=id&page=1&per_page=10&q=hello+world&query_by=title&search_cutoff_ms=2000", searchFixture, `578730123365187705`, map[string]any{"collection": "books", "q": "hello world", "query_by": "title"}},
	} {
		t.Run(string(test.tool), func(t *testing.T) {
			adapter, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, test.path, r.URL.Path)
				assert.Equal(t, test.query, r.URL.RawQuery)
				_, _ = io.WriteString(w, test.body)
			})
			result := execute(t, adapter, test.tool, test.args)
			require.False(t, result.IsError, result.Data)
			require.Contains(t, result.Data, test.expected)
			require.NotContains(t, result.Data, "SECRET_SENTINEL")
			require.NotContains(t, result.Data, "private")
			fields, ok := adapter.CompactSpec(test.tool)
			require.True(t, ok)
			compacted, err := mcp.CompactJSON([]byte(result.Data), fields)
			require.NoError(t, err)
			require.Contains(t, string(compacted), test.expected)
			require.NotContains(t, string(compacted), "SECRET_SENTINEL")
			if test.tool == "typesense_list_collections" {
				var output map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(compacted, &output))
				require.JSONEq(t, `[{"name":"books","num_documents":2}]`, string(output["collections"]))
			}
			if test.tool == "typesense_search_documents" {
				require.Contains(t, result.Data, `"search_cutoff":true`)
				require.NotContains(t, result.Data, `"document_id":""`)
				require.NotContains(t, result.Data, `"text_match":0`)
			}
		})
	}
}

func TestPagination(t *testing.T) {
	for _, test := range []struct {
		name, body    string
		offset, limit int
		next          any
		returned      int
	}{
		{"filtered full", `[{"name":"private","num_documents":1}]`, 0, 1, float64(1), 0},
		{"middle", `[{"name":"books","num_documents":2}]`, 5, 1, float64(6), 1},
		{"last", `[{"name":"books","num_documents":2}]`, 0, 2, float64(-1), 1},
		{"empty", `[]`, 0, 20, float64(-1), 0},
		{"maximum", `[{"name":"books","num_documents":2}]`, 10000, 1, float64(-1), 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, fmt.Sprint(test.offset), r.URL.Query().Get("offset"))
				assert.Equal(t, fmt.Sprint(test.limit), r.URL.Query().Get("limit"))
				_, _ = io.WriteString(w, test.body)
			})
			result := execute(t, adapter, "typesense_list_collections", map[string]any{"offset": test.offset, "limit": test.limit})
			require.False(t, result.IsError, result.Data)
			var output map[string]any
			require.NoError(t, json.Unmarshal([]byte(result.Data), &output))
			require.Equal(t, test.next, output["next_offset"])
			require.Equal(t, float64(test.returned), output["returned"])
		})
	}
}

func TestArgumentBoundary(t *testing.T) {
	var requests atomic.Int32
	adapter, creds := fixture(t, func(http.ResponseWriter, *http.Request) { requests.Add(1) })
	for _, test := range []struct {
		name string
		tool mcp.ToolName
		args map[string]any
	}{
		{"negative offset", "typesense_list_collections", map[string]any{"offset": -1}},
		{"large offset", "typesense_list_collections", map[string]any{"offset": 10001}},
		{"zero limit", "typesense_list_collections", map[string]any{"limit": 0}},
		{"large limit", "typesense_list_collections", map[string]any{"limit": 51}},
		{"fraction", "typesense_list_collections", map[string]any{"limit": 1.5}},
		{"bad type", "typesense_list_collections", map[string]any{"limit": true}},
		{"null", "typesense_list_collections", map[string]any{"limit": nil}},
		{"missing collection", "typesense_get_collection", nil},
		{"outside scope", "typesense_get_collection", map[string]any{"collection": "private"}},
		{"path", "typesense_get_collection", map[string]any{"collection": "../books"}},
		{"wrong text type", "typesense_get_collection", map[string]any{"collection": []string{"books"}}},
		{"wildcard", "typesense_search_documents", map[string]any{"q": " * "}},
		{"empty query", "typesense_search_documents", map[string]any{"q": " "}},
		{"long query", "typesense_search_documents", map[string]any{"q": strings.Repeat("x", 257)}},
		{"nested field", "typesense_search_documents", map[string]any{"query_by": "author.name"}},
		{"join field", "typesense_search_documents", map[string]any{"query_by": "$authors(name)"}},
		{"wildcard field", "typesense_search_documents", map[string]any{"query_by": "title*"}},
		{"zero page", "typesense_search_documents", map[string]any{"page": 0}},
		{"large page", "typesense_search_documents", map[string]any{"page": 101}},
		{"large page size", "typesense_search_documents", map[string]any{"per_page": 21}},
		{"filter injection", "typesense_search_documents", map[string]any{"filter_by": "$authors(name:*)"}},
		{"URL injection", "typesense_search_documents", map[string]any{"base_url": creds["base_url"]}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := map[string]any{}
			if test.tool == "typesense_search_documents" {
				args = map[string]any{"collection": "books", "q": "hello", "query_by": "title"}
			}
			for key, value := range test.args {
				args[key] = value
			}
			result := execute(t, adapter, test.tool, args)
			require.True(t, result.IsError)
			if test.name == "URL injection" {
				require.Equal(t, "typesense: unsupported or null argument", result.Data)
			}
		})
	}
	require.Zero(t, requests.Load())
}

func TestLiteralQueryBoundary(t *testing.T) {
	for _, test := range []struct {
		name, query string
		wantError   bool
	}{
		{"ordinary words", "apple banana", false},
		{"Unicode words", "café 日本語", false},
		{"maximum characters", strings.Repeat("界", 256), false},
		{"apostrophe", "reader's guide", false},
		{"URL parameter characters", "apple & query_by=other + banana", false},
		{"exclusion", "apple -banana", true},
		{"leading exclusion", "-banana", true},
		{"Unicode space exclusion", "apple\u00a0-banana", true},
		{"hyphenated text", "apple-banana", true},
		{"phrase", `"apple banana"`, true},
		{"embedded phrase", `apple "banana pear"`, true},
		{"unmatched quote", `apple "banana`, true},
		{"wildcard", "*", true},
		{"mixed wildcard", "apple *", true},
		{"attached wildcard", "apple*", true},
		{"escaped exclusion", `apple \-banana`, true},
		{"escaped phrase", `\"apple banana\"`, true},
		{"blank", "  ", true},
		{"too many characters", strings.Repeat("界", 257), true},
		{"control character", "apple\nbanana", true},
		{"invalid UTF-8", "apple\xff", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			adapter, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "/collections/books/documents/search", r.URL.Path)
				assert.Equal(t, test.query, r.URL.Query().Get("q"))
				assert.Equal(t, "title", r.URL.Query().Get("query_by"))
				assert.Len(t, r.URL.Query(), 8)
				_, _ = io.WriteString(w, searchFixture)
			})
			result := execute(t, adapter, "typesense_search_documents", map[string]any{"collection": "books", "q": test.query, "query_by": "title"})
			require.Equal(t, test.wantError, result.IsError, result.Data)
			if test.wantError {
				require.Contains(t, result.Data, "literal keyword text")
				require.Zero(t, requests.Load(), "invalid queries must not contact Typesense")
			} else {
				require.Equal(t, int32(1), requests.Load())
				require.Contains(t, result.Data, `"document_id":"book-1"`)
			}
		})
	}
}

func TestQueryByFieldCountBoundary(t *testing.T) {
	const permittedFields = "title,subtitle,author,summary,category,tags"
	for _, test := range []struct {
		name, fields string
		wantError    bool
	}{
		{"title allowed", "title", false},
		{"subtitle allowed", "subtitle", false},
		{"author allowed", "author", false},
		{"summary allowed", "summary", false},
		{"category allowed", "category", false},
		{"tags allowed", "tags", false},
		{"five allowed fields", "title,subtitle,author,summary,category", false},
		{"six allowed fields", permittedFields, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			adapter, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "/collections/books/documents/search", r.URL.Path)
				assert.Equal(t, test.fields, r.URL.Query().Get("query_by"))
				_, _ = io.WriteString(w, searchFixture)
			})
			fields := make(map[string]bool)
			for _, field := range strings.Split(permittedFields, ",") {
				fields[field] = true
			}
			adapter.state.schemas["books"] = keywordSchema{fields: fields, expires: time.Now().Add(time.Minute)}
			args := map[string]any{"collection": "books", "q": "hello", "query_by": test.fields}
			result := execute(t, adapter, "typesense_search_documents", args)
			require.Equal(t, test.wantError, result.IsError, result.Data)
			if test.wantError {
				require.Contains(t, result.Data, "query_by requires 1..5 simple field identifiers")
				require.Zero(t, requests.Load())
			} else {
				require.Equal(t, int32(1), requests.Load())
				require.Contains(t, result.Data, `"document_id":"book-1"`)
			}
		})
	}
}

func TestResponseBoundary(t *testing.T) {
	for _, test := range []struct {
		name string
		tool mcp.ToolName
		body string
	}{
		{"null list", "typesense_list_collections", `null`},
		{"missing count", "typesense_list_collections", `[{"name":"books"}]`},
		{"mismatched collection", "typesense_get_collection", `{"name":"articles","num_documents":0,"fields":[]}`},
		{"missing schema", "typesense_get_collection", `{"name":"books","num_documents":0}`},
		{"missing field type", "typesense_get_collection", `{"name":"books","num_documents":0,"fields":[{"name":"title"}]}`},
		{"missing found", "typesense_search_documents", `{"page":1,"hits":[]}`},
		{"missing hits", "typesense_search_documents", `{"found":0,"page":1}`},
		{"wrong page", "typesense_search_documents", `{"found":0,"page":2,"hits":[]}`},
		{"negative count", "typesense_search_documents", `{"found":-1,"page":1,"hits":[]}`},
		{"oversize ID", "typesense_search_documents", `{"found":1,"page":1,"hits":[{"document":{"id":"` + strings.Repeat("x", 513) + `"}}]}`},
		{"trailing JSON", "typesense_list_collections", `[] {}`},
		{"non JSON", "typesense_list_collections", `SECRET_SENTINEL`},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, test.body) })
			result := execute(t, adapter, test.tool, anyForTool(test.tool))
			require.True(t, result.IsError, result.Data)
			require.NotContains(t, result.Data, "SECRET_SENTINEL")
		})
	}
}

func anyForTool(tool mcp.ToolName) map[string]any {
	switch tool {
	case "typesense_get_collection":
		return map[string]any{"collection": "books"}
	case "typesense_search_documents":
		return map[string]any{"collection": "books", "q": "hello", "query_by": "title"}
	default:
		return nil
	}
}

func TestHTTPFailures(t *testing.T) {
	for _, status := range []int{204, 400, 401, 403, 404, 422, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var requests atomic.Int32
			adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.Header().Set("Retry-After", "12")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `[{"name":"books","num_documents":2,"metadata":"SECRET_SENTINEL"}]`)
			})
			result := execute(t, adapter, "typesense_list_collections", nil)
			require.True(t, result.IsError, result.Data)
			require.Contains(t, result.Data, fmt.Sprintf("typesense: HTTP %d,", status))
			require.NotContains(t, result.Data, "SECRET_SENTINEL")
			require.Equal(t, int32(1), requests.Load())
			if status == 429 {
				require.Contains(t, result.Data, "12")
			}
		})
	}
}

func TestRedirectPolicy(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			for _, follow := range []bool{false, true} {
				t.Run(fmt.Sprintf("follow=%t", follow), func(t *testing.T) {
					var sourceRequests, destinationRequests atomic.Int32
					destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						destinationRequests.Add(1)
						assert.Equal(t, "fixture-key", r.Header.Get("X-TYPESENSE-API-KEY"))
						_, _ = io.WriteString(w, `[]`)
					}))
					t.Cleanup(destination.Close)
					adapter, creds := fixture(t, func(w http.ResponseWriter, r *http.Request) {
						sourceRequests.Add(1)
						http.Redirect(w, r, destination.URL+"/SECRET_SENTINEL", status)
					})
					creds["ca_cert"] += string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: destination.Certificate().Raw}))
					require.NoError(t, adapter.Configure(t.Context(), creds))
					if follow {
						adapter.state.client.CheckRedirect = nil
					}
					result := execute(t, adapter, "typesense_list_collections", nil)
					require.Equal(t, int32(1), sourceRequests.Load())
					if follow {
						require.Equal(t, int32(1), destinationRequests.Load())
						require.False(t, result.IsError, result.Data)
					} else {
						require.Zero(t, destinationRequests.Load())
						require.True(t, result.IsError, result.Data)
						require.Contains(t, result.Data, fmt.Sprintf("HTTP %d", status))
					}
					require.NotContains(t, result.Data, "SECRET_SENTINEL")
				})
			}
		})
	}
}

func TestRetryAfterGuidance(t *testing.T) {
	for _, test := range []struct {
		name, header string
		seconds      int64
		dateOffset   time.Duration
	}{
		{name: "numeric", header: "12", seconds: 12},
		{name: "long numeric", header: "600", seconds: 600},
		{name: "large numeric", header: "9223372036854775807", seconds: 9223372036854775807},
		{name: "future date", dateOffset: 10 * time.Minute},
		{name: "distant date", header: "Fri, 31 Dec 9999 23:59:59 GMT"},
		{name: "past date", dateOffset: -time.Minute},
		{name: "invalid", header: "SECRET_SENTINEL"},
		{name: "negative", header: "-1"},
		{name: "overflow", header: "18446744073709551616"},
		{name: "missing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			headers := make(chan string, 1)
			adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				header := test.header
				if test.dateOffset != 0 {
					header = time.Now().Add(test.dateOffset).UTC().Format(http.TimeFormat)
				}
				select {
				case headers <- header:
				default:
				}
				w.Header().Set("Retry-After", header)
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"message":"SECRET_SENTINEL"}`)
			})
			started := time.Now().Unix()
			result := execute(t, adapter, "typesense_list_collections", nil)
			finished := time.Now().Unix()
			require.True(t, result.IsError, result.Data)
			require.Equal(t, int32(1), requests.Load())
			var seconds int64
			_, err := fmt.Sscanf(result.Data, "typesense: HTTP 429, rate limited; retry after %d seconds (no automatic retry)", &seconds)
			require.NoError(t, err)
			repeated := execute(t, adapter, "typesense_list_collections", nil)
			require.True(t, repeated.IsError, repeated.Data)
			require.Contains(t, repeated.Data, "HTTP 429, rate limited")
			require.Equal(t, int32(2), requests.Load())
			if date, err := http.ParseTime(<-headers); err == nil {
				require.GreaterOrEqual(t, seconds, max(date.Unix()-finished, 0))
				require.LessOrEqual(t, seconds, max(date.Unix()-started, 0))
			} else {
				require.Equal(t, test.seconds, seconds)
			}
			require.NotContains(t, result.Data, "SECRET_SENTINEL")
		})
	}
}

func TestBoundsAndTLS(t *testing.T) {
	t.Run("decompressed response", func(t *testing.T) {
		adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			writer := gzip.NewWriter(w)
			_, _ = io.WriteString(writer, `[{"name":"books","num_documents":1,"secret":"`+strings.Repeat("x", 2<<20)+`"}]`)
			assert.NoError(t, writer.Close())
		})
		require.Contains(t, execute(t, adapter, "typesense_list_collections", nil).Data, "too large")
	})
	t.Run("certificate verification", func(t *testing.T) {
		adapter, creds := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `[]`) })
		creds["ca_cert"] = ""
		require.NoError(t, adapter.Configure(t.Context(), creds))
		require.False(t, adapter.Healthy(t.Context()))
	})
	t.Run("caller cancellation", func(t *testing.T) {
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			started <- struct{}{}
			<-release
			_, _ = io.WriteString(w, `[]`)
		})
		ctx, cancel := context.WithCancel(t.Context())
		type outcome struct {
			result *mcp.ToolResult
			err    error
		}
		outcomes := make(chan outcome, 1)
		done := make(chan struct{})
		t.Cleanup(func() {
			cancel()
			close(release)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Execute did not finish after releasing the upstream handler")
			}
		})
		go func() {
			defer close(done)
			result, err := adapter.Execute(ctx, "typesense_list_collections", nil)
			outcomes <- outcome{result, err}
		}()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("Execute never reached the upstream server")
		}
		require.NoError(t, ctx.Err())
		require.Empty(t, outcomes)
		guard := time.NewTimer(2 * time.Second)
		defer guard.Stop()
		cancel()
		select {
		case outcome := <-outcomes:
			require.NoError(t, outcome.err)
			require.NotNil(t, outcome.result)
			require.True(t, outcome.result.IsError)
			require.Contains(t, outcome.result.Data, "request failed")
		case <-guard.C:
			t.Fatal("Execute ignored caller cancellation and waited for the adapter timeout")
		}
	})
}

func TestSchemaTruncationAndOutputCap(t *testing.T) {
	for _, test := range []struct {
		name      string
		fields    int
		fieldName string
		wantError bool
	}{
		{"below schema limit", 199, "title", false},
		{"at schema limit", 200, "title", false},
		{"bounded schema", 201, "title", false},
		{"invalid field length", 200, strings.Repeat("x", 513), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fields := make([]map[string]any, test.fields)
			for index := range fields {
				name := test.fieldName
				if !test.wantError {
					name = fmt.Sprintf("%s_%03d", name, index)
				}
				fields[index] = map[string]any{"name": name, "type": "string", "facet": false, "sort": false, "optional": false, "index": true}
			}
			body, err := json.Marshal(map[string]any{"name": "books", "num_documents": 2, "fields": fields})
			require.NoError(t, err)
			adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
			result := execute(t, adapter, "typesense_get_collection", anyForTool("typesense_get_collection"))
			require.Equal(t, test.wantError, result.IsError, result.Data)
			if !test.wantError {
				var output struct {
					Fields          []map[string]any `json:"fields"`
					TotalFields     int              `json:"total_fields"`
					SchemaTruncated bool             `json:"schema_truncated"`
				}
				require.NoError(t, json.Unmarshal([]byte(result.Data), &output))
				require.Len(t, output.Fields, min(test.fields, 200))
				require.Equal(t, fields[:min(test.fields, 200)], output.Fields)
				require.Equal(t, test.fields, output.TotalFields)
				require.Equal(t, test.fields > 200, output.SchemaTruncated)
			}
		})
	}
}

func TestSchemaEncodedByteBudget(t *testing.T) {
	for _, test := range []struct {
		name, prefix, fieldType, sortingField string
		fields                                int
	}{
		{"empty schema", "title", "string", "", 0},
		{"small schema", "title", "string", "", 2},
		{"permitted identifiers", strings.Repeat("x", 124), "string", "year", 200},
		{"long Unicode names", strings.Repeat("界", 508), "string", strings.Repeat("界", 512), 201},
		{"JSON escaped names", strings.Repeat("<", 508), "string", strings.Repeat("&", 512), 200},
		{"JSON quoted names", strings.Repeat(`"\`, 254), "string", "year", 200},
		{"JSON line separators", strings.Repeat("\u2028\u2029", 254), "string", "year", 200},
		{"JSON escaped types", "title", strings.Repeat(">", 512), "year", 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			fields := make([]schemaField, test.fields)
			indexed := true
			for index := range fields {
				fields[index] = schemaField{Name: fmt.Sprintf("%s_%03d", test.prefix, index), Type: test.fieldType, Index: &indexed, Facet: &indexed}
				if index%2 == 0 {
					fields[index].Facet = new(bool)
				}
				if index%3 == 0 {
					fields[index].Facet = nil
				}
			}
			count := int64(2)
			schema := collectionSchema{Name: "books", NumDocuments: &count, DefaultSortingField: &test.sortingField, Fields: fields, TotalFields: test.fields}
			body, err := json.Marshal(schema)
			require.NoError(t, err)
			var requests atomic.Int32
			adapter, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "/collections/books", r.URL.Path)
				_, _ = w.Write(body)
			})
			result := execute(t, adapter, "typesense_get_collection", map[string]any{"collection": "books"})
			require.False(t, result.IsError, result.Data)
			require.Equal(t, int32(1), requests.Load())
			require.LessOrEqual(t, len(result.Data), outputLimit)
			var output collectionSchema
			require.NoError(t, json.Unmarshal([]byte(result.Data), &output))
			retained := len(output.Fields)
			require.LessOrEqual(t, retained, min(test.fields, 200))
			require.Equal(t, fields[:retained], output.Fields)
			require.Equal(t, test.fields, output.TotalFields)
			require.Equal(t, retained < test.fields, output.SchemaTruncated)
			require.Equal(t, schema.Name, output.Name)
			require.Equal(t, schema.NumDocuments, output.NumDocuments)
			require.Equal(t, schema.DefaultSortingField, output.DefaultSortingField)
			if retained < min(test.fields, 200) {
				next := output
				next.Fields = fields[:retained+1]
				next.SchemaTruncated = retained+1 < test.fields
				encoded, err := json.Marshal(next)
				require.NoError(t, err)
				require.Greater(t, len(encoded), outputLimit, "retain every complete field that fits")
			} else {
				require.Len(t, output.Fields, min(test.fields, 200))
			}
			spec, ok := adapter.CompactSpec("typesense_get_collection")
			require.True(t, ok)
			compacted, err := mcp.CompactJSON([]byte(result.Data), spec)
			require.NoError(t, err)
			var compactedSchema collectionSchema
			require.NoError(t, json.Unmarshal(compacted, &compactedSchema))
			require.Equal(t, output.Fields, compactedSchema.Fields)
			require.Equal(t, output.TotalFields, compactedSchema.TotalFields)
			require.Equal(t, output.SchemaTruncated, compactedSchema.SchemaTruncated)
			for index, field := range fields {
				if !fieldName.MatchString(field.Name) || field.Type != "string" {
					continue
				}
				require.Equal(t, index < retained, adapter.state.schemas["books"].fields[field.Name], "approve only emitted fields")
			}
		})
	}
}

func TestSchemaExactOutputBoundary(t *testing.T) {
	for _, target := range []int{outputLimit - 1, outputLimit, outputLimit + 1} {
		t.Run(fmt.Sprint(target), func(t *testing.T) {
			count := int64(2)
			schema := collectionSchema{Name: "books", NumDocuments: &count, Fields: make([]schemaField, 200), TotalFields: 200}
			for index := range schema.Fields {
				schema.Fields[index] = schemaField{Name: fmt.Sprintf("title_%03d", index), Type: "string"}
			}
			initial, err := json.Marshal(schema)
			require.NoError(t, err)
			remaining := target - len(initial)
			require.Positive(t, remaining)
			for index := range schema.Fields {
				padding := min(remaining, 512-len(schema.Fields[index].Type))
				schema.Fields[index].Type += strings.Repeat("x", padding)
				remaining -= padding
			}
			require.Zero(t, remaining)
			body, err := json.Marshal(schema)
			require.NoError(t, err)
			require.Len(t, body, target)
			adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
			result := execute(t, adapter, "typesense_get_collection", map[string]any{"collection": "books"})
			require.False(t, result.IsError, result.Data)
			require.LessOrEqual(t, len(result.Data), outputLimit)
			var output collectionSchema
			require.NoError(t, json.Unmarshal([]byte(result.Data), &output))
			require.Equal(t, 200, output.TotalFields)
			require.Equal(t, target > outputLimit, output.SchemaTruncated)
			if target <= outputLimit {
				require.Len(t, result.Data, target)
				require.Equal(t, schema.Fields, output.Fields)
			} else {
				require.Len(t, output.Fields, 199)
				require.Equal(t, schema.Fields[:199], output.Fields)
			}
		})
	}
}

func TestCompactionPreservesEmptyResults(t *testing.T) {
	for _, test := range []struct {
		tool                  mcp.ToolName
		body, expected, array string
	}{
		{"typesense_list_collections", `[]`, `"next_offset":-1`, "collections"},
		{"typesense_search_documents", `{"found":0,"page":1,"hits":[]}`, `"hits":[]`, "hits"},
		{"typesense_get_collection", `{"name":"books","num_documents":0,"fields":[]}`, `"fields":[]`, "fields"},
	} {
		t.Run(string(test.tool), func(t *testing.T) {
			adapter, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, test.body) })
			result := execute(t, adapter, test.tool, anyForTool(test.tool))
			require.False(t, result.IsError, result.Data)
			fields, ok := adapter.CompactSpec(test.tool)
			require.True(t, ok)
			compacted, err := mcp.CompactJSON([]byte(result.Data), fields)
			require.NoError(t, err)
			require.Contains(t, string(compacted), test.expected)
			var output map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(compacted, &output))
			require.Contains(t, output, test.array)
			require.JSONEq(t, `[]`, string(output[test.array]))
		})
	}
}

func TestKeywordOnlySchemaBoundary(t *testing.T) {
	var searches atomic.Int32
	adapter, creds := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/documents/search") {
			searches.Add(1)
			_, _ = io.WriteString(w, searchFixture)
			return
		}
		_, _ = io.WriteString(w, `{"name":"books","num_documents":1,"fields":[{"name":"title","type":"string","index":true},{"name":"embedding","type":"float[]","index":true,"embed":{"api_key":"SECRET_SENTINEL"}},{"name":"author","type":"object","index":true},{"name":"hidden","type":"string","index":false}]}`)
	})
	require.NoError(t, adapter.Configure(t.Context(), creds))
	require.True(t, execute(t, adapter, "typesense_search_documents", anyForTool("typesense_search_documents")).IsError)
	require.Zero(t, searches.Load())
	require.False(t, execute(t, adapter, "typesense_get_collection", anyForTool("typesense_get_collection")).IsError)
	for _, field := range []string{"embedding", "author", "hidden", "absent"} {
		t.Run(field, func(t *testing.T) {
			args := anyForTool("typesense_search_documents")
			args["query_by"] = field
			require.True(t, execute(t, adapter, "typesense_search_documents", args).IsError)
		})
	}
	require.Zero(t, searches.Load())
	require.False(t, execute(t, adapter, "typesense_search_documents", anyForTool("typesense_search_documents")).IsError)
	require.Equal(t, int32(1), searches.Load())
	adapter.state.schemaMu.Lock()
	schema := adapter.state.schemas["books"]
	schema.expires = time.Now().Add(-time.Second)
	adapter.state.schemas["books"] = schema
	adapter.state.schemaMu.Unlock()
	require.True(t, execute(t, adapter, "typesense_search_documents", anyForTool("typesense_search_documents")).IsError)
	require.Equal(t, int32(1), searches.Load())
}

func TestConcurrentReconfiguration(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var first sync.Once
	adapter, creds := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		first.Do(func() { close(started) })
		select {
		case <-release:
			_, _ = io.WriteString(w, `[]`)
		case <-r.Context().Done():
		}
	})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	ctx, cancel := context.WithTimeout(t.Context(), operationTimeout)
	defer cancel()
	type outcome struct {
		result *mcp.ToolResult
		err    error
	}
	outcomes := make(chan outcome, 80)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for range 10 {
				result, err := adapter.Execute(ctx, "typesense_list_collections", nil)
				outcomes <- outcome{result, err}
			}
		})
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("Execute never reached the upstream server")
	}
	require.Empty(t, outcomes)
	for range 5 {
		require.NoError(t, adapter.Close())
		require.NoError(t, adapter.Configure(t.Context(), creds))
	}
	unblock()
	workers.Wait()
	close(outcomes)
	var successful int
	for outcome := range outcomes {
		require.NoError(t, outcome.err)
		require.NotNil(t, outcome.result)
		if !outcome.result.IsError {
			successful++
		}
	}
	require.Positive(t, successful)
}

func TestFieldCompactionSpecs_NoOrphanSpecs(t *testing.T) {
	for name := range fieldCompactionSpecs {
		require.Contains(t, dispatch, name)
	}
	for name := range dispatch {
		fields, ok := New().(*typesense).CompactSpec(name)
		require.True(t, ok)
		require.NotEmpty(t, fields)
	}
}

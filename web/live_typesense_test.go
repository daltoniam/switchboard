package web

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/integrations/typesense"
	"github.com/stretchr/testify/require"
)

const liveTypesenseImage = "typesense/typesense:30.2@sha256:610f2d34b1f93d00762869da2c67736775e5798d19a2c8b91b014b8a0cc1e110"

func init() {
	registerLiveSpec(liveSpec{
		Integration: "typesense", Tier: liveContainer, Adapter: typesense.New(), Provision: liveTypesenseProvision,
		Cases: []liveCase{
			{Tool: "typesense_list_collections", Expect: []string{"books", "num_documents", "scanned_this_page", "next_offset"}, Absent: []string{"SECRET_SENTINEL", "private"}},
			{Tool: "typesense_list_collections", Args: map[string]any{"limit": 1}, Expect: []string{"continuation_possible", "next_offset"}, Absent: []string{"SECRET_SENTINEL", "private"}},
			{Tool: "typesense_get_collection", Args: map[string]any{"collection": "books"}, Expect: []string{"books", "title", "string", "year", "int32", "false", "total_fields", "schema_truncated"}, Absent: []string{"SECRET_SENTINEL", "metadata"}},
			{Tool: "typesense_search_documents", Args: map[string]any{"collection": "books", "q": "Switchboard", "query_by": "title"}, Expect: []string{"book-1", "text_match", "found", "per_page"}, Absent: []string{"SECRET_SENTINEL", "highlights"}},
		},
	})
}

func TestLiveTypesenseAssertionsUseCallerT(t *testing.T) {
	source, err := parser.ParseFile(token.NewFileSet(), "live_typesense_test.go", nil, parser.SkipObjectResolution)
	require.NoError(t, err)
	var helperFound bool
	var calls int
	ast.Inspect(source, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			if len(node.Lhs) != 1 || len(node.Rhs) != 1 {
				break
			}
			name, ok := node.Lhs[0].(*ast.Ident)
			if !ok || name.Name != "checked" {
				break
			}
			helper, ok := node.Rhs[0].(*ast.FuncLit)
			require.True(t, ok)
			helperFound = true
			parameter := helper.Type.Params.List[0]
			require.Len(t, parameter.Names, 1)
			require.Equal(t, "t", parameter.Names[0].Name)
			pointer, ok := parameter.Type.(*ast.StarExpr)
			require.True(t, ok)
			typeName, ok := pointer.X.(*ast.SelectorExpr)
			require.True(t, ok)
			require.Equal(t, "T", typeName.Sel.Name)
			packageName, ok := typeName.X.(*ast.Ident)
			require.True(t, ok)
			require.Equal(t, "testing", packageName.Name)
		case *ast.CallExpr:
			name, ok := node.Fun.(*ast.Ident)
			if !ok || name.Name != "checked" {
				break
			}
			calls++
			require.NotEmpty(t, node.Args)
			caller, ok := node.Args[0].(*ast.Ident)
			require.True(t, ok)
			require.Equal(t, "t", caller.Name)
		}
		return true
	})
	require.True(t, helperFound)
	require.Positive(t, calls)
}

func TestLiveTypesenseKeyExpiry(t *testing.T) {
	const requestTimeout = 10 * time.Second
	for _, delay := range []time.Duration{0, 5 * time.Second, 9 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(750 * time.Millisecond)
				var expiry time.Time
				var statuses []int
				liveTypesenseCheckKeyExpiry(t, requestTimeout, func(expiresAt int64) string {
					expiry = time.Unix(expiresAt, 0)
					require.Greater(t, time.Until(expiry), 2*requestTimeout, "allow both issuance and initial verification to finish")
					time.Sleep(delay)
					require.True(t, time.Now().Before(expiry), "key must not expire during issuance")
					return "expiring-key"
				}, func(key string, want int) {
					require.Equal(t, "expiring-key", key)
					time.Sleep(delay)
					status := http.StatusOK
					if !time.Now().Before(expiry) {
						status = http.StatusUnauthorized
					}
					require.Equal(t, want, status)
					statuses = append(statuses, status)
				})
				require.Equal(t, []int{http.StatusOK, http.StatusUnauthorized}, statuses)
			})
		})
	}
}

func liveTypesenseCheckKeyExpiry(t *testing.T, requestTimeout time.Duration, createKey func(int64) string, checkKey func(string, int)) {
	t.Helper()
	expiry := time.Unix(time.Now().Add(3*requestTimeout).Unix(), 0)
	expiring := createKey(expiry.Unix())
	checkKey(expiring, http.StatusOK)
	time.Sleep(time.Until(expiry.Add(time.Second)))
	checkKey(expiring, http.StatusUnauthorized)
}

func liveTypesenseProvision(t *testing.T) liveProvision {
	const bootstrap = "disposable-typesense-bootstrap-key"
	container := liveStartContainer(t, liveDockerOptions{
		Image: liveTypesenseImage, Ports: []string{"8108/tcp"},
		Cmd: []string{"--data-dir=/tmp", "--api-key=" + bootstrap, "--listen-port=8108"},
	})
	host, port := container.Address(t, "8108/tcp")
	base := fmt.Sprintf("http://%s:%s", host, port)
	client := &http.Client{Timeout: 10 * time.Second}
	call := func(method, path, key string, body any) (int, []byte, error) {
		var data []byte
		if body != nil {
			var err error
			data, err = json.Marshal(body)
			if err != nil {
				return 0, nil, err
			}
		}
		request, err := http.NewRequestWithContext(t.Context(), method, base+path, bytes.NewReader(data))
		if err != nil {
			return 0, nil, err
		}
		request.Header.Set("X-TYPESENSE-API-KEY", key)
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			return 0, nil, err
		}
		defer func() { _ = response.Body.Close() }()
		payload, err := io.ReadAll(response.Body)
		return response.StatusCode, payload, err
	}
	liveEventually(t, time.Minute, func() error {
		status, _, err := call(http.MethodGet, "/health", bootstrap, nil)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return fmt.Errorf("typesense readiness HTTP %d", status)
		}
		return nil
	})
	checked := func(t *testing.T, method, path, key string, body any, want int) []byte {
		t.Helper()
		status, data, err := call(method, path, key, body)
		require.NoError(t, err)
		require.Equal(t, want, status, "%s %s: %s", method, path, data)
		return data
	}
	for _, name := range []string{"books", "private"} {
		checked(t, http.MethodPost, "/collections", bootstrap, map[string]any{
			"name": name, "default_sorting_field": "year", "metadata": map[string]any{"secret": "SECRET_SENTINEL"},
			"fields": []map[string]any{{"name": "title", "type": "string"}, {"name": "year", "type": "int32"}},
		}, http.StatusCreated)
		checked(t, http.MethodPost, "/collections/"+name+"/documents", bootstrap, map[string]any{"id": "book-1", "title": "Switchboard keyword guide", "year": 2026, "secret": "SECRET_SENTINEL"}, http.StatusCreated)
	}
	createKey := func(actions []string, expiry int64) (string, int) {
		t.Helper()
		data := checked(t, http.MethodPost, "/keys", bootstrap, map[string]any{"description": "Switchboard disposable least-privilege acceptance", "actions": actions, "collections": []string{"books"}, "expires_at": expiry}, http.StatusCreated)
		var key struct {
			Value string `json:"value"`
			ID    int    `json:"id"`
		}
		require.NoError(t, json.Unmarshal(data, &key))
		require.NotEmpty(t, key.Value)
		return key.Value, key.ID
	}
	reader, _ := createKey([]string{"collections:list", "collections:get", "documents:search"}, time.Now().Add(time.Hour).Unix())
	searchOnly, _ := createKey([]string{"documents:search"}, time.Now().Add(time.Hour).Unix())
	for _, path := range []string{"/collections", "/collections/books"} {
		checked(t, http.MethodGet, path, searchOnly, nil, http.StatusUnauthorized)
	}
	checked(t, http.MethodGet, "/collections/books/documents/search?q=Switchboard&query_by=title", searchOnly, nil, http.StatusOK)
	for _, denial := range []struct {
		name, method, path, key string
		body                    any
	}{
		{"invalid key", http.MethodGet, "/collections", "invalid-key", nil},
		{"outside get", http.MethodGet, "/collections/private", reader, nil},
		{"outside search", http.MethodGet, "/collections/private/documents/search?q=Switchboard&query_by=title", reader, nil},
		{"document get", http.MethodGet, "/collections/books/documents/book-1", reader, nil},
		{"document export", http.MethodGet, "/collections/books/documents/export", reader, nil},
		{"document create", http.MethodPost, "/collections/books/documents", reader, map[string]any{"id": "forbidden", "title": "forbidden", "year": 2026}},
		{"document update", http.MethodPatch, "/collections/books/documents/book-1", reader, map[string]any{"title": "forbidden"}},
		{"document delete", http.MethodDelete, "/collections/books/documents/book-1", reader, nil},
		{"collection create", http.MethodPost, "/collections", reader, map[string]any{"name": "forbidden", "fields": []map[string]any{{"name": "title", "type": "string"}}}},
		{"collection delete", http.MethodDelete, "/collections/books", reader, nil},
		{"keys list", http.MethodGet, "/keys", reader, nil},
		{"keys create", http.MethodPost, "/keys", reader, map[string]any{"actions": []string{"*"}, "collections": []string{"*"}, "description": "denied"}},
	} {
		t.Run(denial.name, func(t *testing.T) {
			checked(t, denial.method, denial.path, denial.key, denial.body, http.StatusUnauthorized)
		})
	}
	checked(t, http.MethodGet, "/collections", reader, nil, http.StatusOK)
	checked(t, http.MethodGet, "/collections/books", reader, nil, http.StatusOK)
	checked(t, http.MethodGet, "/collections/books/documents/search?q=Switchboard&query_by=title", reader, nil, http.StatusOK)
	checked(t, http.MethodGet, "/collections/books/documents/search?q=Switchboard&query_by=year", reader, nil, http.StatusBadRequest)
	revoked, keyID := createKey([]string{"collections:list", "collections:get", "documents:search"}, time.Now().Add(time.Hour).Unix())
	checked(t, http.MethodDelete, fmt.Sprintf("/keys/%d", keyID), bootstrap, nil, http.StatusOK)
	checked(t, http.MethodGet, "/collections", revoked, nil, http.StatusUnauthorized)
	liveTypesenseCheckKeyExpiry(t, client.Timeout, func(expiry int64) string {
		expiring, _ := createKey([]string{"collections:list"}, expiry)
		return expiring
	}, func(key string, want int) {
		checked(t, http.MethodGet, "/collections", key, nil, want)
	})
	target, err := url.Parse(base)
	require.NoError(t, err)
	var proxyRequests atomic.Uint64
	reverseProxy := httputil.NewSingleHostReverseProxy(target)
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyRequests.Add(1)
		reverseProxy.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: proxy.Certificate().Raw})
	creds := map[string]string{"base_url": proxy.URL, "api_key": reader, "collections": "books", "ca_cert": strings.ReplaceAll(string(certificate), "\n", `\n`)}
	adapter := typesense.New()
	t.Cleanup(func() { require.NoError(t, adapter.(io.Closer).Close()) })
	require.NoError(t, adapter.Configure(t.Context(), creds))
	require.True(t, adapter.Healthy(t.Context()))
	for _, tool := range adapter.Tools() {
		args := map[string]any{}
		if tool.Name == "typesense_get_collection" {
			args["collection"] = "books"
		}
		if tool.Name == "typesense_search_documents" {
			args = map[string]any{"collection": "books", "q": "Switchboard", "query_by": "title"}
		}
		result, err := adapter.Execute(t.Context(), tool.Name, args)
		require.NoError(t, err)
		require.False(t, result.IsError, result.Data)
		for _, forbidden := range []string{"SECRET_SENTINEL", "private", reader, bootstrap, "Switchboard keyword guide"} {
			require.NotContains(t, result.Data, forbidden)
		}
	}
	for _, test := range []struct {
		name string
		tool mcp.ToolName
		args map[string]any
		want string
	}{
		{"non-string field", "typesense_search_documents", map[string]any{"collection": "books", "q": "Switchboard", "query_by": "year"}, "typesense: query_by must select indexed string fields from typesense_get_collection; vectors, objects and unknown fields are not allowed"},
		{"query exclusion", "typesense_search_documents", map[string]any{"collection": "books", "q": "Switchboard -guide", "query_by": "title"}, "typesense: q must be nonblank literal keyword text up to 256 characters; hyphens, double quotes and asterisks are not supported"},
		{"query phrase", "typesense_search_documents", map[string]any{"collection": "books", "q": `"Switchboard keyword"`, "query_by": "title"}, "typesense: q must be nonblank literal keyword text up to 256 characters; hyphens, double quotes and asterisks are not supported"},
		{"query wildcard", "typesense_search_documents", map[string]any{"collection": "books", "q": "Switchboard *", "query_by": "title"}, "typesense: q must be nonblank literal keyword text up to 256 characters; hyphens, double quotes and asterisks are not supported"},
		{"unapproved get", "typesense_get_collection", map[string]any{"collection": "private"}, "typesense: collection must be an exact configured approved name"},
		{"unapproved search", "typesense_search_documents", map[string]any{"collection": "private", "q": "Switchboard", "query_by": "title"}, "typesense: collection must be an exact configured approved name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := proxyRequests.Load()
			result, err := adapter.Execute(t.Context(), test.tool, test.args)
			require.NoError(t, err)
			require.True(t, result.IsError, result.Data)
			require.Equal(t, before, proxyRequests.Load(), "local validation must not contact Typesense")
			require.Equal(t, test.want, result.Data)
		})
	}
	empty, err := adapter.Execute(t.Context(), "typesense_search_documents", map[string]any{"collection": "books", "q": "unfindablewordzzzz", "query_by": "title", "page": 1, "per_page": 1})
	require.NoError(t, err)
	require.False(t, empty.IsError, empty.Data)
	fields, ok := adapter.(mcp.FieldCompactionIntegration).CompactSpec("typesense_search_documents")
	require.True(t, ok)
	compacted, err := mcp.CompactJSON([]byte(empty.Data), fields)
	require.NoError(t, err)
	for _, data := range []string{empty.Data, string(compacted)} {
		require.Contains(t, data, `"found":0`)
		require.Contains(t, data, `"hits":[]`)
		require.Contains(t, data, `"page":1`)
		require.NotContains(t, data, "book-1")
		require.NotContains(t, data, "SECRET_SENTINEL")
	}
	return liveProvision{Credentials: creds}
}

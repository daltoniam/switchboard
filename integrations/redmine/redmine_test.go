package redmine

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/require"
)

const fixtureIssue = `{"id":42,"subject":"Release readiness","project":{"id":7,"name":"Release"},"tracker":{"id":1,"name":"Bug"},"status":{"id":1,"name":"New","is_closed":false},"priority":{"id":2,"name":"Normal"},"created_on":"2026-10-01T10:00:00Z","updated_on":"2026-10-18T12:00:00Z","closed_on":null,"description":"Review **release** as inert text.","author":{"name":"SECRET_SENTINEL"},"custom_fields":[{"value":"SECRET_SENTINEL"}],"journals":[{"notes":"SECRET_SENTINEL"}],"attachments":[{"content_url":"https://SECRET_SENTINEL.invalid"}],"unknown":"SECRET_SENTINEL"}`

func configured(t *testing.T, handler http.HandlerFunc) *redmine {
	t.Helper()
	provider := httptest.NewTLSServer(handler)
	t.Cleanup(provider.Close)
	adapter := New().(*redmine)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})
	require.NoError(t, adapter.Configure(t.Context(), mcp.Credentials{"base_url": provider.URL + "/redmine", "api_key": "test-secret-key", "project_id": "7", "ca_cert": string(cert)}))
	t.Cleanup(func() { require.NoError(t, adapter.Close()) })
	return adapter
}

func executeOK(t *testing.T, adapter mcp.Integration, tool mcp.ToolName, args map[string]any) map[string]any {
	t.Helper()
	result, err := adapter.Execute(t.Context(), tool, args)
	require.NoError(t, err)
	require.False(t, result.IsError, result.Data)
	require.NotContains(t, result.Data, "SECRET_SENTINEL")
	require.NotContains(t, result.Data, "test-secret-key")
	var data map[string]any
	require.NoError(t, json.Unmarshal([]byte(result.Data), &data))
	return data
}

func TestConfigure(t *testing.T) {
	base := mcp.Credentials{"base_url": "https://redmine.example.com/redmine/", "api_key": "key", "project_id": "7"}
	for _, test := range []struct{ key, value string }{
		{"base_url", ""}, {"base_url", "http://redmine.example.com"}, {"base_url", "https://user:secret@redmine.example.com"},
		{"base_url", "https://redmine.example.com/?key=secret"}, {"base_url", "https://redmine.example.com/#fragment"},
		{"base_url", "https://redmine.example.com/%2e%2e"}, {"base_url", "https://redmine.example.com/a/../b"},
		{"base_url", "https://redmine.example.com:0"}, {"base_url", "https://redmine.example.com:65536"},
		{"base_url", "https://redmine.example.com//prefix"}, {"base_url", "https://bad host/"},
		{"base_url", "https://::1/redmine"}, {"base_url", "https://[redmine.example.com]/"},
		{"api_key", ""}, {"api_key", "key\r\nX-Header: secret"}, {"api_key", "key secret"},
		{"project_id", ""}, {"project_id", "0"}, {"project_id", "-7"}, {"project_id", "7/../8"}, {"project_id", "7.1"},
		{"project_id", "9223372036854775808"}, {"ca_cert", "invalid certificate"}, {"ca_cert", strings.Repeat("x", 128*1024+1)},
	} {
		t.Run(test.key+"/"+test.value[:min(len(test.value), 60)], func(t *testing.T) {
			creds := make(mcp.Credentials)
			for key, value := range base {
				creds[key] = value
			}
			creds[test.key] = test.value
			adapter := New()
			require.Error(t, adapter.Configure(t.Context(), creds))
			require.False(t, adapter.Healthy(t.Context()))
		})
	}
	adapter := New().(*redmine)
	require.Equal(t, "redmine", adapter.Name())
	require.False(t, adapter.Healthy(t.Context()))
	require.NoError(t, adapter.Configure(t.Context(), base))
	require.NoError(t, adapter.Close())
	require.NoError(t, adapter.Close())
	require.NoError(t, adapter.Configure(t.Context(), base))
	require.Error(t, adapter.Configure(t.Context(), nil))
	require.False(t, adapter.Healthy(t.Context()))
	require.ElementsMatch(t, []string{"base_url", "project_id", "ca_cert"}, adapter.PlainTextKeys())
	require.Equal(t, []string{"ca_cert"}, adapter.OptionalKeys())
	require.Len(t, adapter.Placeholders(), 4)
}

func TestDispatchMap_AllToolsCovered(t *testing.T) {
	seen := map[mcp.ToolName]bool{}
	for _, tool := range New().Tools() {
		require.NotEmpty(t, tool.Description)
		require.True(t, strings.HasPrefix(string(tool.Name), "redmine_"))
		require.Equal(t, mcp.AccessRead, tool.Access)
		require.False(t, seen[tool.Name])
		seen[tool.Name] = true
		require.Contains(t, dispatch, tool.Name)
	}
	require.Len(t, seen, 2)
	require.Contains(t, New().Tools()[0].Description, "Start here")
	result, err := New().Execute(t.Context(), "redmine_unknown", nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Contains(t, result.Data, "unknown tool")
}

func TestDispatchMap_NoOrphanHandlers(t *testing.T) {
	for name := range dispatch {
		found := false
		for _, tool := range New().Tools() {
			found = found || tool.Name == name
		}
		require.True(t, found, "%s", name)
	}
}

func TestListIssues(t *testing.T) {
	for _, test := range []struct{ status, operator, subject string }{
		{"", "o", ""}, {"open", "o", "release | hotfix & + % café"}, {"closed", "c", ""}, {"all", "*", "release"},
	} {
		t.Run(test.status+test.subject, func(t *testing.T) {
			var calls atomic.Int32
			adapter := configured(t, func(w http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				require.Equal(t, http.MethodGet, request.Method)
				require.Equal(t, "/redmine/issues.json", request.URL.Path)
				require.Equal(t, "test-secret-key", request.Header.Get("X-Redmine-API-Key"))
				require.Empty(t, request.Header.Get("Authorization"))
				require.Empty(t, request.Header.Get("X-Redmine-Switch-User"))
				require.Equal(t, "application/json", request.Header.Get("Accept"))
				want := url.Values{"project_id": {"7"}, "sort": {"updated_on:desc,id:desc"}, "limit": {"2"}, "offset": {"2"}, "f[]": {"status_id", "subproject_id"}, "op[status_id]": {test.operator}, "op[subproject_id]": {"!*"}}
				if test.subject != "" {
					want.Add("f[]", "subject")
					want.Set("op[subject]", "~")
					want.Add("v[subject][]", test.subject)
				}
				require.Equal(t, want, request.URL.Query())
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				_, _ = fmt.Fprint(w, `{"issues":[`+fixtureIssue+`],"total_count":4,"offset":2,"limit":2}`)
			})
			args := map[string]any{"limit": 2, "offset": 2}
			if test.status != "" {
				args["status"] = test.status
			}
			if test.subject != "" {
				args["subject_contains"] = test.subject
			}
			data := executeOK(t, adapter, "redmine_list_issues", args)
			require.Equal(t, float64(3), data["next_offset"])
			require.Equal(t, float64(4), data["total_count"])
			issues := data["issues"].([]any)
			require.Len(t, issues, 1)
			require.NotContains(t, issues[0], "description")
			require.Equal(t, false, issues[0].(map[string]any)["status"].(map[string]any)["is_closed"])
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestGetIssue(t *testing.T) {
	adapter := configured(t, func(w http.ResponseWriter, request *http.Request) {
		require.Equal(t, "/redmine/issues/42.json", request.URL.Path)
		require.Empty(t, request.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"issue":`+fixtureIssue+`}`)
	})
	data := executeOK(t, adapter, "redmine_get_issue", map[string]any{"id": "42"})
	require.Equal(t, "Review **release** as inert text.", data["description"])
	require.Nil(t, data["closed_on"])
	require.Equal(t, false, data["description_truncated"])
}

func TestRejectArgumentsBeforeRequest(t *testing.T) {
	var calls atomic.Int32
	adapter := configured(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	for _, test := range []struct {
		tool mcp.ToolName
		args map[string]any
	}{
		{"redmine_list_issues", map[string]any{"limit": 0}}, {"redmine_list_issues", map[string]any{"limit": 101}},
		{"redmine_list_issues", map[string]any{"limit": 1.5}}, {"redmine_list_issues", map[string]any{"offset": -1}},
		{"redmine_list_issues", map[string]any{"offset": 10001}}, {"redmine_list_issues", map[string]any{"status": "*"}},
		{"redmine_list_issues", map[string]any{"subject_contains": strings.Repeat("界", 257)}},
		{"redmine_list_issues", map[string]any{"subject_contains": true}}, {"redmine_list_issues", map[string]any{"project_id": 8}},
		{"redmine_list_issues", map[string]any{"limit": nil}}, {"redmine_get_issue", nil},
		{"redmine_get_issue", map[string]any{"id": "../42"}}, {"redmine_get_issue", map[string]any{"id": 0}},
		{"redmine_get_issue", map[string]any{"id": 1.2}}, {"redmine_get_issue", map[string]any{"id": true}},
		{"redmine_get_issue", map[string]any{"id": float64(9007199254740992)}},
		{"redmine_get_issue", map[string]any{"id": 42, "include": "journals"}},
	} {
		t.Run(fmt.Sprint(test.tool, test.args), func(t *testing.T) {
			result, err := adapter.Execute(t.Context(), test.tool, test.args)
			require.NoError(t, err)
			require.True(t, result.IsError, result.Data)
		})
	}
	require.Zero(t, calls.Load())
}

func TestInvalidResponses(t *testing.T) {
	for _, test := range []struct {
		name, body string
		tool       mcp.ToolName
	}{
		{"cross_project_get", `{"issue":` + strings.Replace(fixtureIssue, `"id":7`, `"id":8`, 1) + `}`, "redmine_get_issue"},
		{"wrong_id", `{"issue":` + strings.Replace(fixtureIssue, `"id":42`, `"id":43`, 1) + `}`, "redmine_get_issue"},
		{"missing_project", `{"issue":` + strings.Replace(fixtureIssue, `"project":{"id":7,"name":"Release"},`, "", 1) + `}`, "redmine_get_issue"},
		{"cross_project_list", `{"issues":[` + strings.Replace(fixtureIssue, `"id":7`, `"id":8`, 1) + `],"total_count":1,"offset":0,"limit":20}`, "redmine_list_issues"},
		{"missing_paging", `{"issues":[]}`, "redmine_list_issues"},
		{"null_list", `{"issues":null,"total_count":0,"offset":0,"limit":20}`, "redmine_list_issues"},
		{"bad_paging", `{"issues":[],"total_count":-1,"offset":0,"limit":20}`, "redmine_list_issues"},
		{"empty_incomplete_page", `{"issues":[],"total_count":1,"offset":0,"limit":20}`, "redmine_list_issues"},
		{"missing_status", `{"issue":` + strings.Replace(fixtureIssue, `"status":`, `"omitted_status":`, 1) + `}`, "redmine_get_issue"},
		{"trailing_json", `{"issue":` + fixtureIssue + `} {}`, "redmine_get_issue"},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, test.body)
			})
			args := map[string]any{}
			if test.tool == "redmine_get_issue" {
				args["id"] = 42
			}
			result, err := adapter.Execute(t.Context(), test.tool, args)
			require.NoError(t, err)
			require.True(t, result.IsError, result.Data)
			require.NotContains(t, result.Data, "Release readiness")
		})
	}
}

func TestEmptyAndFinalPages(t *testing.T) {
	for _, test := range []struct{ name, body string }{
		{"empty", `{"issues":[],"total_count":0,"offset":0,"limit":20}`},
		{"last", `{"issues":[` + fixtureIssue + `],"total_count":1,"offset":0,"limit":20}`},
		{"past_end", `{"issues":[],"total_count":1,"offset":2,"limit":20}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, test.body)
			})
			args := map[string]any{}
			if test.name == "past_end" {
				args["offset"] = 2
			}
			data := executeOK(t, adapter, "redmine_list_issues", args)
			require.Nil(t, data["next_offset"])
		})
	}
}

func TestHTTPFailuresAndBounds(t *testing.T) {
	for _, status := range []int{204, 301, 302, 401, 403, 404, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, "SECRET_SENTINEL test-secret-key")
			})
			result, err := adapter.Execute(t.Context(), "redmine_list_issues", nil)
			require.NoError(t, err)
			require.True(t, result.IsError)
			require.Contains(t, result.Data, fmt.Sprint(status))
			require.NotContains(t, result.Data, "SECRET_SENTINEL")
			require.NotContains(t, result.Data, "test-secret-key")
		})
	}
	for _, test := range []struct {
		name      string
		handler   http.HandlerFunc
		wantError string
	}{
		{"html", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `{"issues":[`+fixtureIssue+`],"total_count":1,"offset":0,"limit":100}`)
		}, "expected JSON response"},
		{"gzip_overflow", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			writer := gzip.NewWriter(w)
			_, _ = io.WriteString(writer, `{"issues":[`+fixtureIssue+`],"total_count":1,"offset":0,"limit":100,"ignored":"`+strings.Repeat("x", 2*1024*1024)+`"}`)
			require.NoError(t, writer.Close())
		}, "exceeds 2 MiB decoded limit"},
		{"output_overflow", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			items := make([]string, 100)
			for index := range items {
				items[index] = strings.Replace(fixtureIssue, "Release readiness", strings.Repeat("界", 512), 1)
			}
			_, _ = io.WriteString(w, `{"issues":[`+strings.Join(items, ",")+`],"total_count":100,"offset":0,"limit":100}`)
		}, "exceeds 40 KiB limit"},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter := configured(t, test.handler)
			result, err := adapter.Execute(t.Context(), "redmine_list_issues", map[string]any{"limit": 100})
			require.NoError(t, err)
			require.True(t, result.IsError)
			require.Contains(t, result.Data, test.wantError)
			require.NotContains(t, result.Data, "SECRET_SENTINEL")
		})
	}
}

func TestRetryAndCancellation(t *testing.T) {
	var calls atomic.Int32
	adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"issues":[],"total_count":0,"offset":0,"limit":1}`)
	})
	require.True(t, adapter.Healthy(t.Context()))
	require.EqualValues(t, 2, calls.Load())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := adapter.Execute(ctx, "redmine_list_issues", nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.EqualValues(t, 2, calls.Load())
}

func TestTLSAndRedirect(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Add(1) }))
	defer target.Close()
	adapter := configured(t, func(w http.ResponseWriter, request *http.Request) {
		http.Redirect(w, request, target.URL, http.StatusFound)
	})
	require.False(t, adapter.Healthy(t.Context()))
	require.Zero(t, leaked.Load())
}

func TestTLSCertificateVerification(t *testing.T) {
	var calls atomic.Int32
	adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"issues":[],"total_count":0,"offset":0,"limit":1}`)
	})
	require.True(t, adapter.Healthy(t.Context()))
	require.EqualValues(t, 1, calls.Load())
	trustedTransport := adapter.client.Transport
	require.NoError(t, adapter.Configure(t.Context(), mcp.Credentials{"base_url": adapter.baseURL, "api_key": adapter.apiKey, "project_id": "7"}))
	require.NotSame(t, trustedTransport, adapter.client.Transport)
	require.False(t, adapter.Healthy(t.Context()))
	require.EqualValues(t, 1, calls.Load())
}

func TestTextBounds(t *testing.T) {
	adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		issue := strings.Replace(fixtureIssue, "Review **release** as inert text.", strings.Repeat("界", 8192)+"TAIL_SENTINEL", 1)
		issue = strings.Replace(issue, "Release readiness", strings.Repeat("界", 513), 1)
		_, _ = io.WriteString(w, `{"issue":`+issue+`}`)
	})
	data := executeOK(t, adapter, "redmine_get_issue", map[string]any{"id": 42})
	description := data["description"].(string)
	require.LessOrEqual(t, len(description), 8192)
	require.True(t, utf8.ValidString(description))
	require.Equal(t, 512, utf8.RuneCountInString(data["subject"].(string)))
	require.Equal(t, true, data["description_truncated"])
	require.Equal(t, true, data["truncated"])
}

func TestDeadline(t *testing.T) {
	adapter := configured(t, func(w http.ResponseWriter, request *http.Request) { <-request.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	started := time.Now()
	result, err := adapter.Execute(ctx, "redmine_list_issues", nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Less(t, time.Since(started), time.Second)
}

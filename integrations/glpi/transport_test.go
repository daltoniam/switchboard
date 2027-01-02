package glpi

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/daltoniam/switchboard/compact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionReauthenticationIsBounded(t *testing.T) {
	for _, test := range []struct {
		name                string
		status              int
		body                string
		wantInitializations int32
		wantCalls           int32
		success             bool
	}{
		{"expired once", 401, `["ERROR_SESSION_TOKEN_INVALID","SECRET_SENTINEL"]`, 2, 2, true},
		{"expired repeatedly", 401, `["ERROR_SESSION_TOKEN_INVALID","SECRET_SENTINEL"]`, 2, 2, false},
		{"permission denied", 403, `["ERROR_RIGHT_MISSING","SECRET_SENTINEL"]`, 1, 1, false},
		{"generic unauthorized", 401, `["ERROR_GLPI_LOGIN_USER_TOKEN","SECRET_SENTINEL"]`, 1, 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			adapter, _, initialized := fixture(t, nil, func(w http.ResponseWriter, _ *http.Request) {
				attempt := calls.Add(1)
				if test.success && attempt == 2 {
					_, _ = io.WriteString(w, computerFixture)
					return
				}
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			})
			result := execute(t, adapter, "glpi_get_computer", map[string]any{"computer_id": 3})
			require.Equal(t, !test.success, result.IsError, result.Data)
			require.Equal(t, test.wantInitializations, initialized.Load())
			require.Equal(t, test.wantCalls, calls.Load())
			require.NotContains(t, result.Data, "SENTINEL")
		})
	}
}

func TestHTTPFailuresDoNotLeakOrRetry(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"unauthorized", 401, `["ERROR_LOGIN","SECRET_SENTINEL"]`},
		{"forbidden", 403, `["ERROR_RIGHT_MISSING","SECRET_SENTINEL"]`},
		{"hidden", 404, `["ERROR_ITEM_NOT_FOUND","SECRET_SENTINEL"]`},
		{"range error", 416, `["ERROR_RANGE_EXCEED_TOTAL","SECRET_SENTINEL"]`},
		{"rate limited", 429, `<html>SECRET_SENTINEL</html>`},
		{"upstream", 502, `<html>SECRET_SENTINEL</html>`},
		{"empty content", 204, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			})
			result := execute(t, adapter, "glpi_list_computers", nil)
			require.True(t, result.IsError, result.Data)
			require.NotContains(t, result.Data, "SENTINEL")
			require.Equal(t, int32(1), calls.Load())
		})
	}
}

func TestRedirectAndDecompressedCap(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { leaked.Add(1); _, _ = io.WriteString(w, computerFixture) }))
	defer target.Close()
	for _, test := range []struct {
		name       string
		compressed bool
	}{
		{"redirect", false},
		{"compressed oversized", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if !test.compressed {
					http.Redirect(w, r, target.URL, http.StatusFound)
					return
				}
				w.Header().Set("Content-Encoding", "gzip")
				writer := gzip.NewWriter(w)
				body := strings.Replace(computerFixture, "Approved Computer", strings.Repeat("x", 2*1024*1024), 1)
				_, err := io.WriteString(writer, body)
				assert.NoError(t, err)
				assert.NoError(t, writer.Close())
			})
			result := execute(t, adapter, "glpi_get_computer", map[string]any{"computer_id": 3})
			require.True(t, result.IsError, result.Data)
			if test.compressed {
				require.Contains(t, result.Data, "decoded response exceeds 2 MiB")
			}
		})
	}
	require.Zero(t, leaked.Load())
}

func TestPaginationHonesty(t *testing.T) {
	for _, test := range []struct {
		name, header, body string
		known              bool
		more               *bool
	}{
		{"terminal", "0-0/1", "[" + computerFixture + "]", true, boolPointer(false)},
		{"missing header", "", "[" + computerFixture + "]", false, nil},
		{"invalid header", "0-3/2", "[" + computerFixture + "]", false, nil},
		{"mismatched offset", "1-1/2", "[" + computerFixture + "]", false, nil},
		{"empty unknown", "", "[]", false, nil},
		{"unknown total", "0-0/*", "[" + computerFixture + "]", false, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Range", test.header)
				_, _ = io.WriteString(w, test.body)
			})
			result := execute(t, adapter, "glpi_list_computers", map[string]any{"limit": 1})
			require.False(t, result.IsError, result.Data)
			var page computerPage
			require.NoError(t, json.Unmarshal([]byte(result.Data), &page))
			require.Equal(t, test.known, page.PaginationKnown)
			require.Equal(t, test.more, page.HasMore)
		})
	}
}

func boolPointer(value bool) *bool { return &value }

func TestCompactionSpecs_Parity(t *testing.T) {
	loaded, err := compact.Load(compactYAML, compact.Options{Strict: true})
	require.NoError(t, err)
	require.Len(t, loaded.Specs, len(tools))
	for _, tool := range tools {
		require.Contains(t, loaded.Specs, tool.Name)
	}
}

func TestProjectedTextTruncationAndOutputCap(t *testing.T) {
	adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, r *http.Request) {
		body := strings.Replace(computerFixture, `"Approved Computer"`, `"`+strings.Repeat("界", 300)+`"`, 1)
		if strings.HasSuffix(r.URL.Path, "/Computer") {
			body = strings.ReplaceAll(body, "SN-3", strings.Repeat("界", 256))
			body = strings.ReplaceAll(body, "INV-3", strings.Repeat("界", 256))
			_, _ = io.WriteString(w, "["+strings.TrimSuffix(strings.Repeat(body+",", 50), ",")+"]")
		} else {
			_, _ = io.WriteString(w, body)
		}
	})
	result := execute(t, adapter, "glpi_get_computer", map[string]any{"computer_id": 3})
	require.False(t, result.IsError, result.Data)
	var value computer
	require.NoError(t, json.Unmarshal([]byte(result.Data), &value))
	require.Len(t, []rune(value.Name), 256)
	require.True(t, value.Truncated)
	result = execute(t, adapter, "glpi_list_computers", map[string]any{"limit": 50})
	require.True(t, result.IsError)
	require.Contains(t, result.Data, "40 KiB")
}

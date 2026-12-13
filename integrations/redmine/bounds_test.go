package redmine

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDecodedResponseBoundary(t *testing.T) {
	const maximum = 2 * 1024 * 1024
	for _, compressed := range []bool{false, true} {
		for _, size := range []int{maximum - 1, maximum, maximum + 1} {
			t.Run(fmt.Sprintf("gzip=%t/bytes=%d", compressed, size), func(t *testing.T) {
				prefix := `{"issues":[` + fixtureIssue + `],"total_count":1,"offset":0,"limit":20,"ignored":"`
				suffix := `"}`
				body := prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
				require.Len(t, body, size)
				require.True(t, json.Valid([]byte(body)))
				adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if compressed {
						w.Header().Set("Content-Encoding", "gzip")
						writer := gzip.NewWriter(w)
						_, _ = io.WriteString(writer, body)
						require.NoError(t, writer.Close())
						return
					}
					_, _ = io.WriteString(w, body)
				})
				result, err := adapter.Execute(t.Context(), "redmine_list_issues", nil)
				require.NoError(t, err)
				require.Equal(t, size > maximum, result.IsError, result.Data)
				if size > maximum {
					require.Contains(t, result.Data, "exceeds 2 MiB decoded limit")
				} else {
					require.Contains(t, result.Data, "Release readiness")
					require.NotContains(t, result.Data, "SECRET_SENTINEL")
				}
			})
		}
	}
}

func TestExactDescriptionBounds(t *testing.T) {
	for _, description := range []string{"", "Full description: **untrusted**\n```\nhttps://untrusted.invalid/", strings.Repeat("a", 8192), strings.Repeat("a", 8193), "Long description " + strings.Repeat("界", 9000)} {
		t.Run(fmt.Sprintf("bytes=%d", len(description)), func(t *testing.T) {
			var source map[string]any
			require.NoError(t, json.Unmarshal([]byte(fixtureIssue), &source))
			source["description"] = description
			payload, err := json.Marshal(map[string]any{"issue": source})
			require.NoError(t, err)
			adapter := configured(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(payload)
			})
			data := executeOK(t, adapter, "redmine_get_issue", map[string]any{"id": 42})
			want := description
			if len(want) > 8192 {
				want = ""
				for _, character := range description {
					if len(want)+len(string(character)) > 8192 {
						break
					}
					want += string(character)
				}
			}
			require.Equal(t, want, data["description"])
			require.Equal(t, len(description) > 8192, data["description_truncated"])
			require.Equal(t, len(description) > 8192, data["truncated"])
		})
	}
}

func TestRetryAfterTiming(t *testing.T) {
	for _, test := range []struct {
		name    string
		header  func() string
		elapsed time.Duration
		failed  bool
	}{
		{"zero", func() string { return "0" }, 0, false},
		{"numeric", func() string { return "1" }, time.Second, false},
		{"date", func() string { return time.Now().Add(time.Second).UTC().Format(http.TimeFormat) }, time.Second, false},
		{"past_date", func() string { return time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat) }, 0, false},
		{"fallback", func() string { return "untrusted-invalid-header" }, 100 * time.Millisecond, false},
		{"over_budget", func() string { return "3" }, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				err := waitRetry(t.Context(), test.header())
				require.Equal(t, test.failed, err != nil)
				require.Equal(t, test.elapsed, time.Since(started))
			})
		})
	}
}

func TestRetryCancellationAndDeadline(t *testing.T) {
	for _, test := range []struct {
		name                 string
		timeout, cancelAfter time.Duration
		header               string
		elapsed              time.Duration
	}{
		{"cancel_accepted_wait", 5 * time.Second, 100 * time.Millisecond, "1", 100 * time.Millisecond},
		{"reject_wait_beyond_deadline", 500 * time.Millisecond, 0, "1", 0},
		{"reject_wait_at_deadline", time.Second, 0, "1", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), test.timeout)
				defer cancel()
				if test.cancelAfter > 0 {
					go func() { time.Sleep(test.cancelAfter); cancel() }()
				}
				started := time.Now()
				require.Error(t, waitRetry(ctx, test.header))
				require.Equal(t, test.elapsed, time.Since(started))
			})
		})
	}
}

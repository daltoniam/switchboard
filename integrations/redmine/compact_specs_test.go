package redmine

import (
	"encoding/json"
	"strings"
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/require"
)

func TestFieldCompactionSpecs_NoOrphanSpecs(t *testing.T) {
	require.Len(t, fieldCompactionSpecs, len(dispatch))
	for name := range fieldCompactionSpecs {
		require.Contains(t, dispatch, name)
	}
	for name := range dispatch {
		require.Contains(t, fieldCompactionSpecs, name)
	}
}

func TestFieldCompactionSpecs_Shape(t *testing.T) {
	adapter := New().(*redmine)
	for _, test := range []struct {
		name  mcp.ToolName
		input string
	}{
		{"redmine_list_issues", `{"issues":[` + fixtureIssue + `],"total_count":2,"offset":0,"limit":1,"next_offset":1}`},
		{"redmine_get_issue", fixtureIssue},
	} {
		t.Run(string(test.name), func(t *testing.T) {
			fields, ok := adapter.CompactSpec(test.name)
			require.True(t, ok)
			input := []byte(test.input)
			if test.name == "redmine_list_issues" {
				var item upstreamIssue
				require.NoError(t, json.Unmarshal([]byte(fixtureIssue), &item))
				adapter.projectID = 7
				summary, err := adapter.summarize(item)
				require.NoError(t, err)
				input, err = json.Marshal(issuePage{Issues: []issueSummary{summary}, TotalCount: 10050, Offset: 10000, Limit: 1, Truncated: true})
				require.NoError(t, err)
			}
			data, err := mcp.CompactJSON(input, fields)
			require.NoError(t, err)
			require.NotContains(t, string(data), "SECRET_SENTINEL")
			require.Contains(t, string(data), "Release readiness")
			require.Contains(t, string(data), `"is_closed":false`)
			var projected map[string]any
			require.NoError(t, json.Unmarshal(data, &projected))
			if test.name == "redmine_list_issues" {
				require.Equal(t, true, projected["truncated"])
				require.Nil(t, projected["next_offset"])
				item := projected["issues"].([]any)[0].(map[string]any)
				require.Equal(t, float64(42), item["id"])
				require.Equal(t, map[string]any{"id": float64(7), "name": "Release"}, item["project"])
				require.Equal(t, map[string]any{"id": float64(1), "name": "New", "is_closed": false}, item["status"])
			}
		})
	}
	_, ok := adapter.CompactSpec("redmine_unknown")
	require.False(t, ok)
}

func TestRenderMarkdown_ToolsCovered(t *testing.T) {
	adapter := New().(*redmine)
	var issue upstreamIssue
	require.NoError(t, json.Unmarshal([]byte(fixtureIssue), &issue))
	issue.Truncated = true
	payload, err := json.Marshal(issueDetail{issueSummary: issue.issueSummary, Description: "```\n<script>do not render</script>\nhttps://untrusted.invalid/", DescriptionTruncated: true})
	require.NoError(t, err)
	for _, tool := range adapter.Tools() {
		text, ok := adapter.RenderMarkdown(tool.Name, payload)
		require.Equal(t, tool.Name == "redmine_get_issue", ok)
		if ok {
			require.Contains(t, text, "# Redmine issue")
			require.Contains(t, text, "````text")
			require.Contains(t, text, "Untrusted description text:")
			require.Contains(t, text, "Content truncated")
			require.NotContains(t, text, "SECRET_SENTINEL")
		}
	}
	for _, input := range []string{"invalid", "{}", `{"id":42}`} {
		_, ok := adapter.RenderMarkdown("redmine_get_issue", []byte(input))
		require.False(t, ok)
	}
}

func TestRenderMarkdown_OutputBounds(t *testing.T) {
	adapter := New().(*redmine)
	var detail issueDetail
	require.NoError(t, json.Unmarshal([]byte(fixtureIssue), &detail))
	detail.Description = ""
	payload, err := json.Marshal(detail)
	require.NoError(t, err)
	baseline, ok := adapter.RenderMarkdown("redmine_get_issue", payload)
	require.True(t, ok)
	for _, test := range []struct {
		name string
		size int
		want bool
	}{
		{"below_limit", 40*1024 - 1, true},
		{"at_limit", 40 * 1024, true},
		{"above_limit", 40*1024 + 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			detail.Description = strings.Repeat("x", test.size-len(baseline))
			payload, err := json.Marshal(detail)
			require.NoError(t, err)
			text, ok := adapter.RenderMarkdown("redmine_get_issue", payload)
			require.Equal(t, test.want, ok)
			if test.want {
				require.Len(t, text, test.size)
			} else {
				require.Empty(t, text)
			}
		})
	}
}

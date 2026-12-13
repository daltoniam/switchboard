package redmine

import (
	"encoding/json"
	"fmt"
	"strings"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/markdown"
)

var _ mcp.MarkdownIntegration = (*redmine)(nil)

func (r *redmine) RenderMarkdown(name mcp.ToolName, data []byte) (mcp.Markdown, bool) {
	if name != "redmine_get_issue" {
		return "", false
	}
	var detail issueDetail
	if json.Unmarshal(data, &detail) != nil || detail.ID < 1 || detail.Project.ID < 1 || detail.Subject == nil || detail.Status.Name == nil || detail.Tracker.Name == nil || detail.Priority.Name == nil || detail.CreatedOn == nil || detail.UpdatedOn == nil {
		return "", false
	}
	builder := markdown.NewBuilder()
	builder.Heading(1, "Redmine issue")
	builder.Raw(fmt.Sprintf("Issue ID: %d\nProject ID: %d\n\n", detail.ID, detail.Project.ID))
	var content strings.Builder
	fmt.Fprintf(&content, "Subject: %s\nStatus: %s\nTracker: %s\nPriority: %s\nCreated: %s\nUpdated: %s\n", *detail.Subject, *detail.Status.Name, *detail.Tracker.Name, *detail.Priority.Name, *detail.CreatedOn, *detail.UpdatedOn)
	if detail.ClosedOn != nil {
		fmt.Fprintf(&content, "Closed: %s\n", *detail.ClosedOn)
	}
	content.WriteString("\nUntrusted description text:\n")
	content.WriteString(detail.Description)
	text := content.String()
	longest, run := 0, 0
	for _, character := range text {
		if character != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", max(3, longest+1))
	builder.Raw(fence + "text\n" + text + "\n" + fence + "\n")
	if detail.Truncated || detail.DescriptionTruncated {
		builder.Raw("\nContent truncated by the configured output bounds.\n")
	}
	result := builder.Build()
	if len(result) > 40*1024 {
		return "", false
	}
	return result, true
}

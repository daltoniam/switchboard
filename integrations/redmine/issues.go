package redmine

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"unicode/utf8"

	mcp "github.com/daltoniam/switchboard"
)

type namedResource struct {
	ID   int64   `json:"id"`
	Name *string `json:"name"`
}

type issueStatus struct {
	namedResource
	IsClosed *bool `json:"is_closed"`
}

type issueSummary struct {
	ID        int64         `json:"id"`
	Subject   *string       `json:"subject"`
	Project   namedResource `json:"project"`
	Tracker   namedResource `json:"tracker"`
	Status    issueStatus   `json:"status"`
	Priority  namedResource `json:"priority"`
	CreatedOn *string       `json:"created_on"`
	UpdatedOn *string       `json:"updated_on"`
	ClosedOn  *string       `json:"closed_on"`
	Truncated bool          `json:"truncated"`
}

type upstreamIssue struct {
	issueSummary
	Description *string `json:"description"`
}

type issueDetail struct {
	issueSummary
	Description          string `json:"description"`
	DescriptionTruncated bool   `json:"description_truncated"`
}

type issuePage struct {
	Issues     []issueSummary `json:"issues"`
	TotalCount int64          `json:"total_count"`
	Offset     int64          `json:"offset"`
	Limit      int64          `json:"limit"`
	NextOffset *int64         `json:"next_offset"`
	Truncated  bool           `json:"truncated"`
}

func (r *redmine) summarize(item upstreamIssue) (issueSummary, error) {
	if item.ID < 1 || item.Project.ID != r.projectID {
		return issueSummary{}, fmt.Errorf("redmine: issue not found in the configured project")
	}
	result := item.issueSummary
	if result.Subject == nil || result.CreatedOn == nil || result.UpdatedOn == nil || result.Status.IsClosed == nil {
		return issueSummary{}, fmt.Errorf("redmine: issue is missing required summary metadata")
	}
	for _, resource := range []namedResource{result.Project, result.Tracker, result.Status.namedResource, result.Priority} {
		if resource.ID < 1 || resource.Name == nil {
			return issueSummary{}, fmt.Errorf("redmine: issue is missing required resource metadata")
		}
	}
	result.Truncated = false
	for _, field := range []struct {
		text    **string
		maximum int
	}{
		{&result.Subject, 512}, {&result.Project.Name, 256}, {&result.Tracker.Name, 256}, {&result.Status.Name, 256}, {&result.Priority.Name, 256},
		{&result.CreatedOn, 64}, {&result.UpdatedOn, 64}, {&result.ClosedOn, 64},
	} {
		if *field.text == nil {
			continue
		}
		value := **field.text
		if utf8.RuneCountInString(value) > field.maximum {
			value = string([]rune(value)[:field.maximum])
			result.Truncated = true
		}
		*field.text = &value
	}
	return result, nil
}

func listIssues(ctx context.Context, r *redmine, args map[string]any) (*mcp.ToolResult, error) {
	reader := mcp.NewArgs(args)
	limit := reader.OptInt("limit", 20)
	offset := reader.Int64("offset")
	status := reader.Str("status")
	subject := reader.Str("subject_contains")
	if err := reader.Err(); err != nil {
		return mcp.ErrResult(fmt.Errorf("redmine: invalid list arguments"))
	}
	if limit < 1 || limit > 100 || offset < 0 || offset > 10000 {
		return mcp.ErrResult(fmt.Errorf("redmine: limit must be 1..100 and offset 0..10000"))
	}
	if !utf8.ValidString(subject) || utf8.RuneCountInString(subject) > 256 {
		return mcp.ErrResult(fmt.Errorf("redmine: subject_contains must be at most 256 valid characters"))
	}
	operator := "o"
	switch status {
	case "", "open":
	case "closed":
		operator = "c"
	case "all":
		operator = "*"
	default:
		return mcp.ErrResult(fmt.Errorf("redmine: status must be open, closed or all"))
	}
	query := url.Values{
		"project_id": {strconv.FormatInt(r.projectID, 10)}, "sort": {"updated_on:desc,id:desc"},
		"limit": {strconv.Itoa(limit)}, "offset": {strconv.FormatInt(offset, 10)},
		"f[]": {"status_id", "subproject_id"}, "op[status_id]": {operator}, "op[subproject_id]": {"!*"},
	}
	if subject != "" {
		query.Add("f[]", "subject")
		query.Set("op[subject]", "~")
		query.Add("v[subject][]", subject)
	}
	var response struct {
		Issues     []upstreamIssue `json:"issues"`
		TotalCount *int64          `json:"total_count"`
		Offset     *int64          `json:"offset"`
		Limit      *int64          `json:"limit"`
	}
	if err := r.get(ctx, "/issues.json", query, &response); err != nil {
		return mcp.ErrResult(err)
	}
	count := int64(len(response.Issues))
	if response.Issues == nil || response.TotalCount == nil || response.Offset == nil || response.Limit == nil || *response.TotalCount < 0 || *response.Offset != offset || *response.Limit < 1 || *response.Limit > int64(limit) || count > *response.Limit || count > *response.TotalCount || count > max(int64(0), *response.TotalCount-offset) || count == 0 && offset < *response.TotalCount {
		return mcp.ErrResult(fmt.Errorf("redmine: invalid or incomplete upstream page metadata"))
	}
	result := issuePage{Issues: make([]issueSummary, 0, count), TotalCount: *response.TotalCount, Offset: offset, Limit: *response.Limit}
	for _, item := range response.Issues {
		summary, err := r.summarize(item)
		if err != nil {
			return mcp.ErrResult(err)
		}
		result.Issues = append(result.Issues, summary)
	}
	if offset+count < result.TotalCount {
		next := offset + count
		if next <= 10000 {
			result.NextOffset = &next
		} else {
			result.Truncated = true
		}
	}
	return boundedResult(result)
}

func getIssue(ctx context.Context, r *redmine, args map[string]any) (*mcp.ToolResult, error) {
	id, err := mcp.ArgInt64(args, "id")
	if err != nil || id < 1 {
		return mcp.ErrResult(fmt.Errorf("redmine: id is required as a positive numeric integer"))
	}
	var response struct {
		Issue *upstreamIssue `json:"issue"`
	}
	if err := r.get(ctx, "/issues/"+strconv.FormatInt(id, 10)+".json", nil, &response); err != nil {
		return mcp.ErrResult(err)
	}
	if response.Issue == nil || response.Issue.ID != id {
		return mcp.ErrResult(fmt.Errorf("redmine: issue identity does not match the requested issue"))
	}
	summary, err := r.summarize(*response.Issue)
	if err != nil {
		return mcp.ErrResult(err)
	}
	if response.Issue.Description == nil {
		return mcp.ErrResult(fmt.Errorf("redmine: issue is missing description metadata"))
	}
	description := *response.Issue.Description
	truncated := len(description) > 8192
	if truncated {
		end := 8192
		for !utf8.RuneStart(description[end]) {
			end--
		}
		description = description[:end]
	}
	summary.Truncated = summary.Truncated || truncated
	return boundedResult(issueDetail{issueSummary: summary, Description: description, DescriptionTruncated: truncated})
}

func boundedResult(value any) (*mcp.ToolResult, error) {
	result, err := mcp.JSONResult(value)
	if err != nil || result.IsError {
		return result, err
	}
	if len(result.Data) > 40*1024 {
		return mcp.ErrResult(fmt.Errorf("redmine: incomplete output exceeds 40 KiB limit; reduce page size"))
	}
	return result, nil
}

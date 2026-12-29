package glpi

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	mcp "github.com/daltoniam/switchboard"
)

type computer struct {
	ID          *int   `json:"id"`
	Name        string `json:"name"`
	Serial      string `json:"serial"`
	OtherSerial string `json:"otherserial"`
	StateID     *int   `json:"states_id"`
	LocationID  *int   `json:"locations_id"`
	ModelID     *int   `json:"computermodels_id"`
	EntityID    *int   `json:"entities_id"`
	Modified    string `json:"date_mod"`
	Truncated   bool   `json:"truncated"`
}

type computerPage struct {
	Computers         []computer `json:"computers"`
	Offset            int        `json:"offset"`
	ReturnedCount     int        `json:"returned_count"`
	Total             *int       `json:"total"`
	NextOffset        *int       `json:"next_offset"`
	HasMore           *bool      `json:"has_more"`
	PaginationKnown   bool       `json:"pagination_known"`
	PaginationLimited bool       `json:"pagination_limited"`
}

func (g *glpi) project(value *computer) error {
	if value.ID == nil || *value.ID < 1 || value.EntityID == nil || *value.EntityID != g.entityID {
		return fmt.Errorf("glpi: computer identity or entity boundary mismatch")
	}
	for _, id := range []*int{value.StateID, value.LocationID, value.ModelID} {
		if id == nil || *id < 0 {
			return fmt.Errorf("glpi: malformed computer reference ID")
		}
	}
	for _, field := range []*string{&value.Name, &value.Serial, &value.OtherSerial, &value.Modified} {
		if !utf8.ValidString(*field) {
			return fmt.Errorf("glpi: malformed computer text")
		}
		if utf8.RuneCountInString(*field) > 256 {
			*field = string([]rune(*field)[:256])
			value.Truncated = true
		}
	}
	return nil
}

func listComputers(ctx context.Context, g *glpi, args map[string]any) (any, error) {
	r := mcp.NewArgs(args)
	limitText := r.Str("limit")
	offsetText := r.Str("offset")
	search := r.Str("name_search")
	if r.Err() != nil {
		return nil, fmt.Errorf("glpi: invalid list arguments")
	}
	limit, offset := 20, 0
	if _, present := args["limit"]; present {
		parsed, err := configID(limitText, false)
		if err != nil {
			return nil, fmt.Errorf("glpi: limit must be an integer in 1-50")
		}
		limit = parsed
	}
	if _, present := args["offset"]; present {
		parsed, err := configID(offsetText, true)
		if err != nil {
			return nil, fmt.Errorf("glpi: offset must be an integer in 0-10000")
		}
		offset = parsed
	}
	if value, present := args["name_search"]; present {
		if _, ok := value.(string); !ok {
			return nil, fmt.Errorf("glpi: name_search must be text")
		}
	}
	if limit < 1 || limit > 50 || offset < 0 || offset > 10000 || utf8.RuneCountInString(search) > 128 || strings.ContainsFunc(search, unicode.IsControl) {
		return nil, fmt.Errorf("glpi: limit must be 1-50, offset 0-10000 and name_search at most 128 characters")
	}
	query := url.Values{"sort": {"id"}, "order": {"ASC"}, "is_deleted": {"false"}, "expand_dropdowns": {"false"}, "get_hateoas": {"false"}, "range": {fmt.Sprintf("%d-%d", offset, offset+limit-1)}}
	if search != "" {
		query.Set("searchText[name]", search)
	}
	values := []computer{}
	headers, err := g.get(ctx, "Computer", query, &values)
	if err != nil {
		return nil, err
	}
	if values == nil || len(values) > limit {
		return nil, fmt.Errorf("glpi: malformed or oversized computer page")
	}
	for i := range values {
		if err := g.project(&values[i]); err != nil {
			return nil, err
		}
	}
	page := computerPage{Computers: values, Offset: offset, ReturnedCount: len(values)}
	if contentRange := headers.Get("Content-Range"); contentRange != "" {
		start, end, total, ok := parseRange(contentRange)
		if ok && start == offset && end-start+1 == len(values) && end < total {
			more := end+1 < total
			page.Total, page.HasMore, page.PaginationKnown = &total, &more, true
			if more {
				next := end + 1
				page.NextOffset = &next
			}
		}
	}
	if !page.PaginationKnown && len(values) == limit {
		next := offset + len(values)
		page.NextOffset = &next
	}
	if page.NextOffset != nil && *page.NextOffset > 10000 {
		page.NextOffset = nil
		page.PaginationLimited = true
	}
	return page, nil
}

func parseRange(value string) (int, int, int, bool) {
	rangePart, totalPart, ok := strings.Cut(value, "/")
	if !ok {
		return 0, 0, 0, false
	}
	startPart, endPart, ok := strings.Cut(rangePart, "-")
	if !ok {
		return 0, 0, 0, false
	}
	start, e1 := strconv.Atoi(startPart)
	end, e2 := strconv.Atoi(endPart)
	total, e3 := strconv.Atoi(totalPart)
	return start, end, total, e1 == nil && e2 == nil && e3 == nil && start >= 0 && end >= start && total > 0
}

func getComputer(ctx context.Context, g *glpi, args map[string]any) (any, error) {
	r := mcp.NewArgs(args)
	raw := r.Str("computer_id")
	if r.Err() != nil {
		return nil, fmt.Errorf("glpi: computer_id must be a positive decimal ID")
	}
	id, err := configID(raw, false)
	if err != nil {
		return nil, fmt.Errorf("glpi: computer_id must be a positive decimal ID")
	}
	var value computer
	if _, err := g.get(ctx, "Computer/"+strconv.Itoa(id), url.Values{"get_hateoas": {"false"}, "expand_dropdowns": {"false"}}, &value); err != nil {
		return nil, err
	}
	if err := g.project(&value); err != nil {
		return nil, err
	}
	if *value.ID != id {
		return nil, fmt.Errorf("glpi: returned computer ID mismatch")
	}
	return value, nil
}

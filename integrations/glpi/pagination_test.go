package glpi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/require"
)

func TestPaginationOffsetLimit(t *testing.T) {
	for _, test := range []struct {
		name, header         string
		offset, limit, count int
		next                 int
		known, limited       bool
		more                 *bool
	}{
		{"last accepted cursor", "9999-9999/10002", 9999, 1, 1, 10000, true, false, boolPointer(true)},
		{"known cap", "10000-10000/10002", 10000, 1, 1, -1, true, true, boolPointer(true)},
		{"known full page cap", "10000-10019/10040", 10000, 20, 20, -1, true, true, boolPointer(true)},
		{"unknown full page cap", "", 10000, 20, 20, -1, false, true, nil},
		{"unknown cap", "", 10000, 1, 1, -1, false, true, nil},
		{"invalid metadata cap", "invalid", 10000, 1, 1, -1, false, true, nil},
		{"page crosses cap", "9999-10000/10002", 9999, 2, 2, -1, true, true, boolPointer(true)},
		{"unknown page crosses cap", "", 9999, 2, 2, -1, false, true, nil},
		{"terminal at cap", "10000-10000/10001", 10000, 1, 1, -1, true, false, boolPointer(false)},
		{"unknown accepted cursor", "", 9999, 1, 1, 10000, false, false, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Range", test.header)
				_, _ = io.WriteString(w, "["+strings.TrimSuffix(strings.Repeat(computerFixture+",", test.count), ",")+"]")
			})
			result := execute(t, adapter, "glpi_list_computers", map[string]any{"offset": test.offset, "limit": test.limit})
			require.False(t, result.IsError, result.Data)
			var page computerPage
			require.NoError(t, json.Unmarshal([]byte(result.Data), &page))
			require.Equal(t, test.known, page.PaginationKnown)
			require.Equal(t, test.more, page.HasMore)
			require.Equal(t, test.limited, page.PaginationLimited)
			fields, ok := adapter.CompactSpec("glpi_list_computers")
			require.True(t, ok)
			var raw any
			require.NoError(t, json.Unmarshal([]byte(result.Data), &raw))
			compacted, ok := mcp.CompactAny(raw, fields).(map[string]any)
			require.True(t, ok)
			require.Equal(t, test.limited, compacted["pagination_limited"])
			if test.next < 0 {
				require.Nil(t, page.NextOffset, "must not emit an unusable continuation")
			} else {
				require.NotNil(t, page.NextOffset)
				require.Equal(t, test.next, *page.NextOffset)
			}
		})
	}
}

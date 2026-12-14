package server

import (
	"testing"

	"github.com/daltoniam/switchboard/integrations/typesense"
	"github.com/stretchr/testify/require"
)

func TestTypesenseSearchDiscoverability(t *testing.T) {
	raw := collectAllTools()
	tools := make([]toolWithIntegration, 0, len(raw)+3)
	for _, entry := range raw {
		tools = append(tools, toolWithIntegration{Integration: entry.Integration, Tool: entry.Tool})
	}
	for _, tool := range typesense.New().Tools() {
		tools = append(tools, toolWithIntegration{Integration: "typesense", Tool: tool})
	}
	idf := computeIDF(tools)
	synonyms := buildSynonymMap(synonymGroups)
	for _, test := range []struct{ query, want string }{
		{"typesense list search collections document counts", "typesense_list_collections"},
		{"typesense inspect searchable field schema types", "typesense_get_collection"},
		{"typesense keyword search ranked document IDs", "typesense_search_documents"},
	} {
		t.Run(test.query, func(t *testing.T) {
			results := scoreTools(test.query, tools, idf, synonyms)
			names := make([]string, 0, 5)
			for _, result := range results[:min(len(results), 5)] {
				names = append(names, string(result.Tool.Name))
			}
			require.Contains(t, names, test.want)
			t.Logf("query=%q top5=%v", test.query, names)
		})
	}
}

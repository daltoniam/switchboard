package server

import (
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/integrations/glpi"
	"github.com/stretchr/testify/require"
)

func TestHandleSearch_GLPIDiscovery(t *testing.T) {
	registry := newMockRegistry()
	require.NoError(t, registry.Register(glpi.New()))
	server := New(&mcp.Services{Registry: registry, Config: newMockConfigService(map[string]*mcp.IntegrationConfig{"glpi": {Enabled: true, Credentials: mcp.Credentials{"user_token": "catalog-only"}}})})
	for _, test := range []struct{ query, want string }{
		{"GLPI computer inventory serial asset identity", "glpi_list_computers"},
		{"GLPI find computers inventory tag status", "glpi_list_computers"},
		{"GLPI get computer by numeric ID", "glpi_get_computer"},
	} {
		t.Run(test.query, func(t *testing.T) {
			result, err := server.handleSearch(t.Context(), searchRequest(map[string]any{"query": test.query, "limit": 3}))
			require.NoError(t, err)
			require.False(t, result.IsError)
			names := searchToolNames(t, parseSearchResponse(t, result))
			require.Contains(t, names, test.want)
			t.Logf("%q top 3: %v", test.query, names)
		})
	}
	config, ok := server.services.Config.GetIntegration("glpi")
	require.True(t, ok)
	config.Enabled = false
	require.NoError(t, server.services.Config.SetIntegration("glpi", config))
	server.RefreshSearchIndex()
	result, err := server.handleSearch(t.Context(), searchRequest(map[string]any{"integration": "glpi", "limit": 10}))
	require.NoError(t, err)
	require.Zero(t, parseSearchResponse(t, result).Total)
}

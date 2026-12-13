package config

import (
	"os"
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMetabaseDefaults(t *testing.T) {
	manager, _ := newTestManager(t)
	require.NoError(t, manager.Load())
	ic, ok := manager.GetIntegration("metabase")
	require.True(t, ok)
	assert.False(t, ic.Enabled)
	assert.Equal(t, mcp.Credentials{"api_key": "", "url": "", "mcp_access_token": "", mcp.CredKeyTokenSource: ""}, ic.Credentials)
}

func TestMetabaseExistingAPIKeyConfigLoadsUnchanged(t *testing.T) {
	manager, path := newTestManager(t)
	require.NoError(t, os.WriteFile(path, []byte(`{"integrations":{"metabase":{"enabled":true,"credentials":{"api_key":"mb_key","url":"https://metabase.example.com"}}}}`), 0600))
	require.NoError(t, manager.Load())
	ic, ok := manager.GetIntegration("metabase")
	require.True(t, ok)
	assert.True(t, ic.Enabled)
	assert.Equal(t, "mb_key", ic.Credentials["api_key"])
	assert.Equal(t, "https://metabase.example.com", ic.Credentials["url"])
	assert.Empty(t, ic.Credentials["mcp_access_token"])
}

func TestMetabaseEnvironment(t *testing.T) {
	manager, _ := newTestManager(t)
	manager.envLookup = func(key string) string {
		return map[string]string{
			"METABASE_URL":              "https://metabase.example.com",
			"METABASE_MCP_ACCESS_TOKEN": "metabase-oauth-token",
		}[key]
	}
	require.NoError(t, manager.Load())
	ic, ok := manager.GetIntegration("metabase")
	require.True(t, ok)
	assert.Equal(t, "https://metabase.example.com", ic.Credentials["url"])
	assert.Equal(t, "metabase-oauth-token", ic.Credentials["mcp_access_token"])
	assert.Empty(t, manager.persisted.Integrations["metabase"].Credentials["mcp_access_token"], "env secrets are never persisted")
}

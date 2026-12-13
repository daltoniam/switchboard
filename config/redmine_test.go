package config

import (
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/require"
)

func TestRedmineDefaultsAndEnvironment(t *testing.T) {
	cfg := defaultConfig().Integrations["redmine"]
	require.NotNil(t, cfg)
	require.False(t, cfg.Enabled)
	require.Equal(t, mcp.Credentials{"base_url": "", "api_key": "", "project_id": "", "ca_cert": ""}, cfg.Credentials)
	require.Equal(t, map[string]string{"base_url": "REDMINE_BASE_URL", "api_key": "REDMINE_API_KEY", "project_id": "REDMINE_PROJECT_ID", "ca_cert": "REDMINE_CA_CERT"}, envMapping["redmine"])
	manager, _ := newTestManager(t)
	manager.envLookup = func(variable string) string {
		for key, name := range envMapping["redmine"] {
			if name == variable {
				return "redmine-" + key
			}
		}
		return ""
	}
	require.NoError(t, manager.Load())
	integration, ok := manager.GetIntegration("redmine")
	require.True(t, ok)
	for key := range cfg.Credentials {
		require.Equal(t, "redmine-"+key, integration.Credentials[key])
	}
}

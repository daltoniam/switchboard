package config

import (
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/require"
)

func TestGLPIDefaults(t *testing.T) {
	integration, ok := defaultConfig().Integrations["glpi"]
	require.True(t, ok)
	require.False(t, integration.Enabled)
	require.Equal(t, mcp.Credentials{"base_url": "", "user_token": "", "app_token": "", "profile_id": "", "entity_id": "", "ca_cert": ""}, integration.Credentials)
	require.Equal(t, map[string]string{"base_url": "GLPI_BASE_URL", "user_token": "GLPI_USER_TOKEN", "app_token": "GLPI_APP_TOKEN", "profile_id": "GLPI_PROFILE_ID", "entity_id": "GLPI_ENTITY_ID", "ca_cert": "GLPI_CA_CERT"}, envMapping["glpi"])
}

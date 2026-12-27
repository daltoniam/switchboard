package config

import (
	"testing"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/require"
)

func TestTypesenseDefaults(t *testing.T) {
	integration, ok := defaultConfig().Integrations["typesense"]
	require.True(t, ok)
	require.False(t, integration.Enabled)
	require.Equal(t, mcp.Credentials{"base_url": "", "api_key": "", "collections": "", "ca_cert": ""}, integration.Credentials)
	require.Equal(t, map[string]string{"base_url": "TYPESENSE_BASE_URL", "api_key": "TYPESENSE_API_KEY", "collections": "TYPESENSE_COLLECTIONS", "ca_cert": "TYPESENSE_CA_CERT"}, envMapping["typesense"])
}

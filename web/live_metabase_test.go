package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/integrations/metabase"
	"github.com/stretchr/testify/require"
)

// The live spec drives API key mode against a Metabase the runner points it
// at with METABASE_LIVE_URL and METABASE_LIVE_API_KEY (an admin-created key
// whose group can view at least one database with a table). Sign in with
// Metabase cannot run here: the harness configures integrations by filling
// credential fields, and Metabase's MCP server accepts only a per-user OAuth
// token from a browser consent screen. TestUIMetabase covers sign-in against
// a fixture built from a real v1.65.6 instance's discovery documents and 401
// challenge. Provision only reads, to learn record ids for the cases.
func init() {
	adapter := metabase.New()
	cases := []liveCase{
		{Tool: "metabase_list_databases", Args: map[string]any{}, Expect: []string{"${database_name}"}},
		{Tool: "metabase_get_database", Args: map[string]any{"database_id": "${database_id}"}, Expect: []string{"${database_name}"}},
		{Tool: "metabase_list_tables", Args: map[string]any{"database_id": "${database_id}"}, Expect: []string{"${table_name}"}},
		{Tool: "metabase_get_table", Args: map[string]any{"table_id": "${table_id}"}, Expect: []string{"${table_name}"}},
		{Tool: "metabase_get_table_fields", Args: map[string]any{"table_id": "${table_id}"}, Expect: []string{"${table_name}"}},
		{Tool: "metabase_get_collection", Args: map[string]any{"collection_id": "root"}, Expect: []string{"root"}},
		{Tool: "metabase_search", Args: map[string]any{"query": "${table_name}", "models": "table"}, Expect: []string{"${table_name}"}},
	}
	covered := map[mcp.ToolName]bool{}
	for _, c := range cases {
		covered[c.Tool] = true
	}
	const (
		writeReason = "write tool; sandbox specs run read tools only"
		dataReason  = "depends on saved questions, dashboards, or collections that a given Metabase instance may not have, so the live compaction check would flag missing data rather than code; unit fixtures cover the request and response shape"
	)
	skips := map[mcp.ToolName]string{}
	for _, tool := range adapter.Tools() {
		switch {
		case covered[tool.Name]:
		case tool.Access != mcp.AccessRead:
			skips[tool.Name] = writeReason
		default:
			skips[tool.Name] = dataReason
		}
	}
	registerLiveSpec(liveSpec{
		Integration: "metabase",
		Tier:        liveSandbox,
		Adapter:     adapter,
		Provision:   provisionMetabaseLive,
		Cases:       cases,
		Skips:       skips,
	})
}

func provisionMetabaseLive(t *testing.T) liveProvision {
	instance := strings.TrimSpace(os.Getenv("METABASE_LIVE_URL"))
	key := os.Getenv("METABASE_LIVE_API_KEY")
	if instance == "" || key == "" {
		t.Skip("METABASE_LIVE_URL and METABASE_LIVE_API_KEY are not set: create an API key under Admin > Settings > Authentication > API keys in a group that can view at least one database with a table, and export it with the Metabase URL to run the Metabase live read cases. Sign in with Metabase is not run live because it needs a browser consent screen; TestUIMetabase covers it against a fixture.")
	}
	base, err := metabase.NormalizeInstanceURL(instance)
	require.NoError(t, err)
	get := func(path string, out any) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		require.NoError(t, err)
		req.Header.Set("x-api-key", key)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, "%s returned HTTP %d; check the URL and the key's group permissions", path, resp.StatusCode)
		require.NoError(t, json.Unmarshal(data, out), "%s did not return JSON", path)
	}
	var databases struct {
		Data []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	get("/api/database", &databases)
	for _, database := range databases.Data {
		var metadata struct {
			Tables []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
			} `json:"tables"`
		}
		get("/api/database/"+strconv.Itoa(database.ID)+"/metadata", &metadata)
		if len(metadata.Tables) == 0 {
			continue
		}
		return liveProvision{
			Credentials: map[string]string{"url": base, "api_key": key},
			Values: map[string]string{
				"database_id":   strconv.Itoa(database.ID),
				"database_name": database.Name,
				"table_id":      strconv.Itoa(metadata.Tables[0].ID),
				"table_name":    metadata.Tables[0].Name,
			},
		}
	}
	t.Fatal("the API key's group can view no database with a table")
	return liveProvision{}
}

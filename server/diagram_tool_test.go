package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/diagram"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubDiagramRenderer struct{}

func (stubDiagramRenderer) Render(_ context.Context, source string, theme diagram.Theme) (*diagram.Rendered, error) {
	if source == "nonsense" {
		return nil, &diagram.ValidationError{Message: "No diagram type detected", Line: 1}
	}
	return &diagram.Rendered{PNG: []byte("\x89PNG-" + string(theme)), Width: 100, Height: 50}, nil
}

type recordingOpener struct{ paths []string }

func (o *recordingOpener) Open(_ context.Context, path, _ string) error {
	o.paths = append(o.paths, path)
	return nil
}

func newDiagramTestClient(t *testing.T, opts ...Option) (*mcpsdk.ClientSession, *recordingOpener) {
	t.Helper()
	opener := &recordingOpener{}
	svc := diagram.NewService(diagram.NewStore(t.TempDir()), stubDiagramRenderer{}, nil,
		diagram.WithOpener(opener),
		diagram.WithAppearance(func(context.Context) diagram.Theme { return diagram.ThemeDark }),
		diagram.WithBaseURL("http://127.0.0.1:3847"),
	)
	services := &mcp.Services{
		Config:   newMockConfigService(map[string]*mcp.IntegrationConfig{}),
		Registry: newMockRegistry(),
	}
	s := New(services, append([]Option{WithDiagrams(svc)}, opts...)...)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()
	ss, err := s.mcpServer.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs, opener
}

func callDisplayMermaid(t *testing.T, cs *mcpsdk.ClientSession, args map[string]any) *mcpsdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: displayMermaidToolName, Arguments: args})
	require.NoError(t, err)
	return res
}

func decodeDisplayResponse(t *testing.T, res *mcpsdk.CallToolResult) displayMermaidResponse {
	t.Helper()
	require.False(t, res.IsError, "unexpected error: %v", res.Content)
	var resp displayMermaidResponse
	require.NoError(t, json.Unmarshal([]byte(res.Content[0].(*mcpsdk.TextContent).Text), &resp))
	return resp
}

func TestDisplayMermaid_ListedOnlyWhenEnabled(t *testing.T) {
	cs, _ := newDiagramTestClient(t)
	tools, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	var found *mcpsdk.Tool
	for _, tool := range tools.Tools {
		if tool.Name == displayMermaidToolName {
			found = tool
		}
	}
	require.NotNil(t, found)
	schema, err := json.Marshal(found.InputSchema)
	require.NoError(t, err)
	assert.Contains(t, string(schema), `"required":["mermaid"]`)
	assert.Contains(t, cs.InitializeResult().Instructions, "display_mermaid")

	plain := setupTestServer()
	for _, tool := range listServerTools(t, plain) {
		assert.NotEqual(t, displayMermaidToolName, tool.Name)
	}
}

func listServerTools(t *testing.T, s *Server) []*mcpsdk.Tool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()
	ss, err := s.mcpServer.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	defer ss.Close() //nolint:errcheck
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	defer cs.Close() //nolint:errcheck
	tools, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	return tools.Tools
}

func TestDisplayMermaid_Outputs(t *testing.T) {
	cs, opener := newDiagramTestClient(t)

	t.Run("open by default", func(t *testing.T) {
		resp := decodeDisplayResponse(t, callDisplayMermaid(t, cs, map[string]any{"mermaid": "graph TD; A-->B"}))
		assert.Equal(t, diagram.OutputOpen, resp.Output)
		assert.Equal(t, diagram.ThemeDark, resp.Theme)
		assert.True(t, resp.Opened)
		require.Len(t, opener.paths, 1)
		assert.Equal(t, opener.paths[0], resp.Path)
		assert.Empty(t, resp.URL)
	})

	t.Run("inline returns PNG image content", func(t *testing.T) {
		previousOpens := len(opener.paths)
		res := callDisplayMermaid(t, cs, map[string]any{"mermaid": "graph TD; A-->B", "output": "inline", "theme": "light"})
		resp := decodeDisplayResponse(t, res)
		assert.Equal(t, diagram.ThemeLight, resp.Theme)
		require.Len(t, res.Content, 2)
		img := res.Content[1].(*mcpsdk.ImageContent)
		assert.Equal(t, "image/png", img.MIMEType)
		assert.Equal(t, []byte("\x89PNG-light"), img.Data)
		assert.Len(t, opener.paths, previousOpens, "inline must not open a viewer")
	})

	t.Run("url returns hosted link", func(t *testing.T) {
		resp := decodeDisplayResponse(t, callDisplayMermaid(t, cs, map[string]any{"mermaid": "graph TD; A-->B", "output": "url"}))
		assert.Equal(t, "http://127.0.0.1:3847/diagrams/"+resp.ID+"/image.png", resp.URL)
		assert.Empty(t, resp.Path)
	})
}

func TestDisplayMermaid_Errors(t *testing.T) {
	cs, opener := newDiagramTestClient(t)
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{name: "validation error", args: map[string]any{"mermaid": "nonsense"}, want: "invalid mermaid diagram (line 1): No diagram type detected"},
		{name: "missing text", args: map[string]any{"mermaid": ""}, want: "mermaid source is required"},
		{name: "bad output", args: map[string]any{"mermaid": "graph TD", "output": "fax"}, want: "output must be one of"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callDisplayMermaid(t, cs, tt.args)
			require.True(t, res.IsError)
			text := res.Content[0].(*mcpsdk.TextContent).Text
			assert.Contains(t, text, tt.want)
			assert.Contains(t, text, "call display_mermaid again")
		})
	}
	assert.Empty(t, opener.paths)
}

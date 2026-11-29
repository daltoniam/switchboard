package metabase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	mcp "github.com/daltoniam/switchboard"
)

// client calls Metabase's REST API with an admin-created API key.
type client struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

// maxResponseBytes bounds a REST response held in memory; query results
// beyond it fail with a clear error instead of exhausting memory.
var maxResponseBytes = 64 << 20

type handlerFunc func(ctx context.Context, m *client, args map[string]any) (*mcp.ToolResult, error)

func newClient(apiKey, baseURL string) *client {
	return &client{apiKey: apiKey, baseURL: baseURL, client: &http.Client{CheckRedirect: sameOriginRedirect}}
}

// sameOriginRedirect follows a redirect only within the origin, so the API
// key header is never sent to another host or over a downgraded scheme.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("metabase: stopped after 10 redirects")
	}
	first := via[0].URL
	if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return fmt.Errorf("metabase: refusing to follow a redirect from %s://%s to %s://%s with the API key; set the Metabase URL to the address Metabase redirects to", first.Scheme, first.Host, req.URL.Scheme, req.URL.Host)
	}
	return nil
}

func (m *client) healthy(ctx context.Context) bool {
	_, err := m.get(ctx, "/api/user/current")
	return err == nil
}

func (m *client) execute(ctx context.Context, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	fn, ok := dispatch[toolName]
	if !ok {
		return &mcp.ToolResult{Data: fmt.Sprintf("unknown tool: %s", toolName), IsError: true}, nil
	}
	return fn(ctx, m, args)
}

func (m *client) doRequest(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, m.baseURL+path, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", m.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxResponseBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("metabase API response for %s is larger than %d MiB; narrow the query or add a limit", path, maxResponseBytes>>20)
	}
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		re := &mcp.RetryableError{StatusCode: resp.StatusCode, Err: fmt.Errorf("metabase API error (%d): %s", resp.StatusCode, string(data))}
		re.RetryAfter = mcp.ParseRetryAfter(resp.Header.Get("Retry-After"))
		return nil, re
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("metabase API error (%d): %s", resp.StatusCode, string(data))
	}
	if resp.StatusCode == 204 || len(data) == 0 {
		return json.RawMessage(`{"status":"success"}`), nil
	}
	return json.RawMessage(data), nil
}

func (m *client) get(ctx context.Context, pathFmt string, args ...any) (json.RawMessage, error) {
	return m.doRequest(ctx, "GET", fmt.Sprintf(pathFmt, args...), nil)
}

func (m *client) post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return m.doRequest(ctx, "POST", path, body)
}

func (m *client) put(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return m.doRequest(ctx, "PUT", path, body)
}

func (m *client) del(ctx context.Context, pathFmt string, args ...any) (json.RawMessage, error) {
	return m.doRequest(ctx, "DELETE", fmt.Sprintf(pathFmt, args...), nil)
}

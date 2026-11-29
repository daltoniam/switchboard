package metabase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	probeTimeout   = 15 * time.Second
	probeBodyLimit = 4096
	snippetLimit   = 200
)

var (
	// ErrMCPDisabled means an admin turned off Metabase's MCP server.
	ErrMCPDisabled = errors.New("metabase: Metabase's MCP server is turned off. Ask a Metabase admin to turn it on under Admin > AI > MCP, or use the API key option")
	// ErrAIDisabled means AI features are off, which also turns off MCP.
	ErrAIDisabled = errors.New("metabase: AI features are turned off on this Metabase, which also turns off its MCP server. Ask a Metabase admin to turn on AI features under Admin > AI and the MCP server under Admin > AI > MCP, or use the API key option")
	// ErrSignInRejected means Metabase answered like Metabase but refused
	// the saved token.
	ErrSignInRejected = errors.New("metabase: Metabase rejected the saved sign-in (it may have expired or been revoked under Admin > AI > MCP > Authorizations). Sign in with Metabase again")
)

const initializeRequest = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"switchboard","version":"probe"}}}`

// Probe asks the instance's MCP endpoint to initialize, with token when one
// is given, and explains a failure in terms a user can act on. Without a
// token, Metabase's OAuth challenge (HTTP 401 naming its resource metadata)
// counts as success, because that is how sign-in starts.
func Probe(ctx context.Context, instanceURL, token string) error {
	origin, err := NormalizeInstanceURL(instanceURL)
	if err != nil {
		return err
	}
	return probe(ctx, &http.Client{Timeout: probeTimeout}, origin, token)
}

func probe(ctx context.Context, httpClient *http.Client, origin, token string) error {
	endpoint := origin + mcpPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte(initializeRequest)))
	if err != nil {
		return fmt.Errorf("metabase: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	probeClient := *httpClient
	// A redirect means something other than Metabase answered (an SSO or
	// access proxy, typically), so it is reported rather than followed.
	probeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := probeClient.Do(req)
	if err != nil {
		return fmt.Errorf("metabase: could not reach %s: %w. Check that this machine can reach your Metabase (for example over your VPN or Tailscale) and that the instance URL is right", origin, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, probeBodyLimit))
	return classify(origin, resp.StatusCode, resp.Header, body, token != "")
}

// classify maps the MCP endpoint's answer to nil (working, or the expected
// OAuth challenge before sign-in) or an actionable error.
func classify(origin string, status int, header http.Header, body []byte, withToken bool) error {
	text := string(body)
	challenge := strings.Contains(header.Get("WWW-Authenticate"), "resource_metadata")
	rpc := isJSONRPC(body)
	switch {
	case status >= 200 && status < 300 && (rpc || strings.HasPrefix(header.Get("Content-Type"), "text/event-stream")):
		return nil
	case status == http.StatusForbidden && strings.Contains(text, "MCP server is not enabled"):
		return ErrMCPDisabled
	case status == http.StatusForbidden && strings.Contains(text, "AI features are not enabled"):
		return ErrAIDisabled
	case status == http.StatusUnauthorized && (challenge || rpc):
		if withToken {
			return ErrSignInRejected
		}
		return nil
	case status == http.StatusForbidden && rpc:
		return fmt.Errorf("metabase: Metabase refused the MCP connection: %s", rpcMessage(body))
	case status == http.StatusNotFound && !challenge:
		return fmt.Errorf("metabase: %s%s was not found (HTTP 404). This Metabase may be too old to have the built-in MCP server, or the instance URL is wrong; upgrade Metabase or use the API key option", origin, mcpPath)
	}
	return notMetabase(origin, status, header, text)
}

func notMetabase(origin string, status int, header http.Header, text string) error {
	detail := snippet(text)
	if location := header.Get("Location"); status >= 300 && status < 400 && location != "" {
		detail = "redirected to " + snippet(location)
	}
	if detail == "" {
		detail = http.StatusText(status)
	}
	return fmt.Errorf("metabase: %s did not answer like Metabase (HTTP %d: %s). Something in front of it, such as a VPN, Tailscale, or an access proxy, may be rejecting this machine. Check that this machine can reach Metabase and that the instance URL is right, or ask your Metabase admin", origin, status, detail)
}

func isJSONRPC(body []byte) bool {
	var msg struct {
		JSONRPC string `json:"jsonrpc"`
	}
	return json.Unmarshal(body, &msg) == nil && msg.JSONRPC == "2.0"
}

func rpcMessage(body []byte) string {
	var msg struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &msg) == nil && msg.Error.Message != "" {
		return msg.Error.Message
	}
	return snippet(string(body))
}

func snippet(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > snippetLimit {
		text = string(runes[:snippetLimit]) + "..."
	}
	return text
}

package metabase

import (
	"bufio"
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
	probeTimeout = 15 * time.Second
	// probeBodyLimit is far above an initialize result or an error page;
	// a larger body is reported as truncated rather than parsed.
	probeBodyLimit = 1 << 20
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
	var body []byte
	var truncated bool
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		// The stream may stay open after the response, so it is read only
		// until the initialize response arrives.
		body, truncated, err = readSSEResponse(resp.Body)
	} else {
		body, err = io.ReadAll(io.LimitReader(resp.Body, probeBodyLimit+1))
		if truncated = len(body) > probeBodyLimit; truncated {
			body = body[:probeBodyLimit]
		}
	}
	if err != nil {
		return fmt.Errorf("metabase: reading the answer from %s%s failed: %w. Check that this machine can reach your Metabase (for example over your VPN or Tailscale)", origin, mcpPath, err)
	}
	return classify(origin, resp.StatusCode, resp.Header, body, truncated, token != "")
}

// classify maps the MCP endpoint's answer to nil (working, or the expected
// OAuth challenge before sign-in) or an actionable error.
// For an SSE answer, body is the initialize response found in the stream.
// truncated means probeBodyLimit bytes were read without a complete answer.
func classify(origin string, status int, header http.Header, body []byte, truncated, withToken bool) error {
	text := string(body)
	challenge := strings.Contains(header.Get("WWW-Authenticate"), "resource_metadata")
	rpc := parseJSONRPC(body)
	response, responseErr := initializeResponse(body)
	success := status >= 200 && status < 300
	switch {
	case success && truncated:
		return fmt.Errorf("metabase: %s%s answered with more than %d KiB, too much to check as an MCP initialize result", origin, mcpPath, probeBodyLimit>>10)
	case success && responseErr != "":
		return fmt.Errorf("metabase: Metabase refused to start an MCP session: %s", responseErr)
	case success && response:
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

// readSSEResponse reads SSE events until one carries the response to the
// probe's initialize request (id 1), skipping notifications and requests
// the server may send first. It returns that message, or nil and whether
// probeBodyLimit was reached without one, or the error reading the stream.
func readSSEResponse(stream io.Reader) ([]byte, bool, error) {
	limited := &io.LimitedReader{R: stream, N: probeBodyLimit}
	reader := bufio.NewReader(limited)
	var data []string
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
		if (line == "" || err != nil) && len(data) > 0 {
			message := []byte(strings.Join(data, "\n"))
			if found, refused := initializeResponse(message); found || refused != "" {
				return message, false, nil
			}
			data = nil
		}
		switch {
		case err == io.EOF:
			return nil, limited.N <= 0, nil
		case err != nil:
			return nil, false, err
		}
	}
}

// initializeResponse reports whether body is the JSON-RPC response to the
// probe's initialize request (id 1) and, when it is an error, its message.
func initializeResponse(body []byte) (bool, string) {
	var msg struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  *struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &msg) != nil || msg.JSONRPC != "2.0" || string(msg.ID) != "1" {
		return false, ""
	}
	if msg.Error != nil {
		return false, snippet(msg.Error.Message)
	}
	// An initialize result names the protocol version the server chose.
	return msg.Result != nil && msg.Result.ProtocolVersion != "", ""
}

// parseJSONRPC reports whether body is any JSON-RPC 2.0 message, such as
// the error of Metabase's 401 challenge.
func parseJSONRPC(body []byte) bool {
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

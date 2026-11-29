package metabase

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeInstanceURL(t *testing.T) {
	tests := []struct {
		raw, want, wantErr string
	}{
		{raw: "https://metabase.render.com", want: "https://metabase.render.com"},
		{raw: " metabase.render.com/ ", want: "https://metabase.render.com"},
		{raw: "https://Metabase.Example.com/api/metabase-mcp", want: "https://metabase.example.com"},
		{raw: "https://metabase.example.com/api/mcp/", want: "https://metabase.example.com"},
		{raw: "https://example.com/metabase/?x=1#y", want: "https://example.com/metabase"},
		{raw: "https://example.com/api/mcp/api/metabase-mcp", want: "https://example.com/api/mcp"},
		{raw: "http://metabase.internal:3000", want: "http://metabase.internal:3000"},
		{raw: "http://[fe80::1%25eth0]:3000/", want: "http://[fe80::1%25eth0]:3000"},
		{raw: "http://[FE80::1%25En0]:3000", want: "http://[fe80::1%25En0]:3000"},
		{raw: "https://example.com/my%20metabase/", want: "https://example.com/my%20metabase"},
		{raw: "", wantErr: "url is required"},
		{raw: "ftp://metabase.example.com", wantErr: "invalid url"},
		{raw: "https://user:pass@metabase.example.com", wantErr: "invalid url"},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := NormalizeInstanceURL(tt.raw)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSignInTarget(t *testing.T) {
	origin, resource, err := SignInTarget("metabase.render.com/api/metabase-mcp")
	require.NoError(t, err)
	assert.Equal(t, "https://metabase.render.com", origin)
	assert.Equal(t, "https://metabase.render.com/api/metabase-mcp", resource)

	_, _, err = SignInTarget("http://metabase.internal:3000")
	require.ErrorContains(t, err, "needs an https:// instance URL")

	_, _, err = SignInTarget("http://[fe80::1%25eth0]:3000")
	require.ErrorContains(t, err, "needs an https:// instance URL", "an IPv6 zone survives normalization without a panic")

	_, resource, err = SignInTarget("http://127.0.0.1:8080")
	require.NoError(t, err, "loopback fixtures may use HTTP")
	assert.Equal(t, "http://127.0.0.1:8080/api/metabase-mcp", resource)
}

func TestClassify(t *testing.T) {
	const origin = "https://metabase.render.com"
	challenge := http.Header{"Www-Authenticate": {challengeHeader(origin)}, "Content-Type": {"application/json"}}
	jsonHeader := http.Header{"Content-Type": {"application/json"}}
	tests := []struct {
		name      string
		status    int
		header    http.Header
		body      string
		withToken bool
		truncated bool
		want      error
		contains  []string
	}{
		{name: "OAuth challenge before sign-in", status: 401, header: challenge, body: challengeBody},
		{name: "challenge after sign-in", status: 401, header: challenge, body: challengeBody, withToken: true, want: ErrSignInRejected},
		{name: "initialized", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"Metabase MCP"}}}`, withToken: true},
		{name: "null result", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"result":null}`, withToken: true, contains: []string{"did not answer like Metabase"}},
		{name: "result without protocol version", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`, withToken: true, contains: []string{"did not answer like Metabase"}},
		{name: "notification is not the initialize response", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","method":"notifications/message","params":{}}`, withToken: true, contains: []string{"did not answer like Metabase"}},
		{name: "MCP server off", status: 403, header: http.Header{}, body: "MCP server is not enabled.", want: ErrMCPDisabled},
		{name: "AI features off", status: 403, header: jsonHeader, body: `{"message":"AI features are not enabled."}`, want: ErrAIDisabled},
		{name: "account without MCP access", status: 403, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"MCP access is not enabled for your account. Ask an administrator to enable it under Admin > AI > Usage controls > MCP tools access."}}`, withToken: true,
			contains: []string{"Metabase refused the MCP connection", "Usage controls > MCP tools access"}},
		{name: "proxy outside the tailnet", status: 401, header: jsonHeader, body: `{"error":"missing x-api-key"}`,
			contains: []string{"https://metabase.render.com did not answer like Metabase", `HTTP 401: {"error":"missing x-api-key"}`, "VPN, Tailscale", "ask your Metabase admin"}},
		{name: "SSO redirect", status: 302, header: http.Header{"Location": {"https://sso.example.com/login"}}, contains: []string{"redirected to https://sso.example.com/login"}},
		{name: "HTML page", status: 200, header: http.Header{"Content-Type": {"text/html"}}, body: "<html>login</html>", contains: []string{"did not answer like Metabase", "HTTP 200"}},
		{name: "old Metabase", status: 404, header: http.Header{}, body: "Not found.", contains: []string{"/api/metabase-mcp was not found", "API key option"}},
		{name: "initialize refused with HTTP 200", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"Unsupported protocol version"}}`, withToken: true, contains: []string{"refused to start an MCP session: Unsupported protocol version"}},
		{name: "response too large to check", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"error":{"message":"`, truncated: true, withToken: true, contains: []string{"too much to check"}},
		{name: "empty error", status: 502, header: http.Header{}, contains: []string{"HTTP 502: Bad Gateway"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := classify(origin, tt.status, tt.header, []byte(tt.body), tt.truncated, tt.withToken)
			switch {
			case tt.want != nil:
				assert.ErrorIs(t, err, tt.want)
			case len(tt.contains) > 0:
				require.Error(t, err)
				for _, want := range tt.contains {
					assert.Contains(t, err.Error(), want)
				}
			default:
				assert.NoError(t, err)
			}
		})
	}
}

func TestProbe(t *testing.T) {
	f := newMCPFixture(t)
	assert.NoError(t, Probe(context.Background(), f.server.URL, ""), "the OAuth challenge is how sign-in starts")
	assert.NoError(t, Probe(context.Background(), f.server.URL, fixtureToken))
	assert.ErrorIs(t, Probe(context.Background(), f.server.URL, "revoked"), ErrSignInRejected)

	f.refuse(plainRefusal(http.StatusForbidden, "MCP server is not enabled."))
	assert.ErrorIs(t, Probe(context.Background(), f.server.URL, ""), ErrMCPDisabled)
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial tcp 100.64.0.7:443: connect: no route to host")
}

func TestProbe_Unreachable(t *testing.T) {
	err := probe(context.Background(), &http.Client{Transport: failingTransport{}}, "https://metabase.render.com", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not reach https://metabase.render.com")
	assert.Contains(t, err.Error(), "no route to host")
	assert.Contains(t, err.Error(), "Tailscale")
}

func TestProbe_SSE(t *testing.T) {
	const (
		notification = "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{}}\n\n"
		result       = "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-03-26\"}}\n\n"
		refusal      = "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32600,\"message\":\"MCP access is not enabled for your account\"}}\n\n"
	)
	tests := []struct {
		name   string
		events string
		want   string
	}{
		{name: "result after a notification, stream left open", events: notification + result},
		{name: "error after a notification", events: notification + refusal, want: "refused to start an MCP session: MCP access is not enabled"},
		{name: "stream ends without a response", events: ": keepalive\n\n" + notification, want: "did not answer like Metabase"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			done := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tt.events)
				w.(http.Flusher).Flush()
				if tt.want == "" {
					// Keep the stream open, as a server may after replying.
					select {
					case <-done:
					case <-r.Context().Done():
					}
				}
			}))
			t.Cleanup(server.Close)
			t.Cleanup(func() { close(done) })
			err := probe(context.Background(), &http.Client{Timeout: 5 * time.Second}, server.URL, "token")
			if tt.want == "" {
				require.NoError(t, err, "a probe waiting for the open stream to end would hit the client timeout")
				return
			}
			require.ErrorContains(t, err, tt.want)
		})
	}
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, errors.New("connection reset by peer") }

func (brokenBody) Close() error { return nil }

type brokenBodyTransport struct{ contentType string }

func (b brokenBodyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {b.contentType}}, Body: brokenBody{}}, nil
}

func TestProbe_ReadErrorIsKept(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		t.Run(contentType, func(t *testing.T) {
			err := probe(context.Background(), &http.Client{Transport: brokenBodyTransport{contentType: contentType}}, "https://metabase.render.com", "token")
			require.ErrorContains(t, err, "reading the answer from https://metabase.render.com/api/metabase-mcp failed: connection reset by peer")
			assert.NotContains(t, err.Error(), "did not answer like Metabase")
		})
	}
}

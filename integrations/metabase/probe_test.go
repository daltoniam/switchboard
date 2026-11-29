package metabase

import (
	"context"
	"net"
	"net/http"
	"testing"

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
		{raw: "http://metabase.internal:3000", want: "http://metabase.internal:3000"},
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
		{name: "initialized", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"result":{}}`, withToken: true},
		{name: "initialized over SSE", status: 200, header: http.Header{"Content-Type": {"text/event-stream"}}, body: "event: message\n", withToken: true},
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
		{name: "initialize result too large to parse", status: 200, header: jsonHeader, body: `{"jsonrpc":"2.0","id":1,"result":{"instructions":"`, truncated: true, withToken: true},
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

func TestProbe_Unreachable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())

	err = Probe(context.Background(), "http://"+address, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not reach http://"+address)
	assert.Contains(t, err.Error(), "Tailscale")
}

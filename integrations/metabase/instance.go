package metabase

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// mcpPath is Metabase's built-in MCP endpoint. Metabase also serves the
// older /api/mcp alias; the canonical path is what its OAuth metadata names
// as the protected resource.
const mcpPath = "/api/metabase-mcp"

var mcpPathAliases = []string{mcpPath, "/api/mcp"}

// NormalizeInstanceURL validates the Metabase URL both modes use and returns
// its canonical form: scheme, host, and any path Metabase is served under,
// without a trailing slash, query, fragment, or MCP endpoint path. A bare
// host gets https://. HTTP is accepted because API key mode has always
// worked against plain HTTP instances; sign-in checks for HTTPS itself.
func NormalizeInstanceURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("metabase: url is required (the address you open Metabase at, such as https://metabase.example.com)")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("metabase: invalid url %q: use the address you open Metabase at, such as https://metabase.example.com", raw)
	}
	path := strings.TrimRight(parsed.EscapedPath(), "/")
	for _, alias := range mcpPathAliases {
		if trimmed, ok := strings.CutSuffix(path, alias); ok {
			path = trimmed
			break
		}
	}
	path = strings.TrimRight(path, "/")
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return "", fmt.Errorf("metabase: invalid url %q: %w", raw, err)
	}
	// url.URL re-escapes the host (such as an IPv6 zone) and the path.
	normalized := url.URL{Scheme: strings.ToLower(parsed.Scheme), Host: lowerHost(parsed.Host), Path: decoded, RawPath: path}
	return normalized.String(), nil
}

// lowerHost lowercases a host[:port] except an IPv6 zone, since interface
// names can be case-sensitive.
func lowerHost(host string) string {
	if before, zone, ok := strings.Cut(host, "%"); ok {
		return strings.ToLower(before) + "%" + zone
	}
	return strings.ToLower(host)
}

// SignInTarget returns the origin used for OAuth discovery and the MCP
// resource the login is bound to. Sign-in needs HTTPS (loopback hosts
// excepted, for local fixtures), because OAuth discovery refuses plain HTTP.
func SignInTarget(instanceURL string) (origin, resource string, err error) {
	origin, err = NormalizeInstanceURL(instanceURL)
	if err != nil {
		return "", "", err
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return "", "", fmt.Errorf("metabase: invalid url %q: %w", origin, err)
	}
	if parsed.Scheme != "https" && !isLoopback(parsed.Hostname()) {
		return "", "", fmt.Errorf("metabase: Sign in with Metabase needs an https:// instance URL; %s uses plain HTTP, so use the API key option or serve Metabase over HTTPS", origin)
	}
	return origin, origin + mcpPath, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

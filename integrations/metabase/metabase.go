// Package metabase connects to Metabase for BI and analytics: databases,
// tables, saved questions, dashboards, collections, search, and queries. It
// has two modes, and exactly one is active; both use the instance URL a user
// configures.
//
// Sign in with Metabase proxies Metabase's built-in MCP server at
// <instance>/api/metabase-mcp. Each user signs in through Metabase's own
// OAuth server (dynamic client registration, PKCE, loopback redirect) and the
// token carries that user's permissions and the scopes ticked on Metabase's
// consent screen, so no admin-created API key is needed. Tools come from the
// server and are classified from their MCP annotations.
//
// API key mode calls Metabase's REST API with an API key, which only admins
// can create. An api_key credential selects this mode.
package metabase

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/compact"
	"github.com/daltoniam/switchboard/remotemcp"
)

const (
	integrationName = "metabase"
	// hostedEntryTool gets the "Start here" hint in sign-in mode.
	hostedEntryTool = mcp.ToolName("metabase_search")
)

// firstListWait bounds how long Tools waits for the first signed-in tool
// list. Search indexes tools when the configuration changes, so returning
// before the list arrives would leave a signed-in Metabase unsearchable
// until the next change; a slow server still cannot stall search for long.
var firstListWait = 10 * time.Second

//go:embed compact.yaml
var compactYAML []byte

var compactResult = compact.MustLoadWithOverlay(integrationName, compactYAML, compact.Options{Strict: false})
var fieldCompactionSpecs = compactResult.Specs
var maxBytesByTool = compactResult.MaxBytes

var (
	_ mcp.Integration                = (*metabase)(nil)
	_ mcp.FieldCompactionIntegration = (*metabase)(nil)
	_ mcp.PlainTextCredentials       = (*metabase)(nil)
	_ mcp.PlaceholderHints           = (*metabase)(nil)
	_ mcp.OptionalCredentials        = (*metabase)(nil)
	_ mcp.ToolMaxBytesIntegration    = (*metabase)(nil)
	_ io.Closer                      = (*metabase)(nil)
)

var errNoCredential = errors.New("metabase: api_key is required, or sign in with Metabase on the setup page")

type metabase struct {
	mu sync.RWMutex
	// native is set in API key mode; hosted is nil then.
	native *client
	hosted *remotemcp.ToolSession
	// creds are the sign-in credentials the hosted session was built from.
	creds   mcp.Credentials
	renewal remotemcp.TokenRenewal
	// configGen changes on every Configure and Close, so a renewal that
	// started from older credentials does not overwrite newer ones or
	// reopen a closed adapter.
	configGen uint64
	// newRemote builds the MCP client; tests replace it.
	newRemote func(origin string) mcp.Integration
	// toolsChanged is told when a tool list arrives after Tools already
	// returned without it, so search can reindex.
	toolsChanged func()
	// healthErr explains the last failed sign-in health check.
	healthErr error
}

// New returns the Metabase integration.
func New() mcp.Integration {
	return &metabase{}
}

func (m *metabase) Name() string { return integrationName }

func (m *metabase) PlainTextKeys() []string { return []string{"url"} }

func (m *metabase) OptionalKeys() []string {
	return []string{"api_key", remotemcp.CredKeyAccessToken}
}

func (m *metabase) Placeholders() map[string]string {
	return map[string]string{"url": "https://your-metabase-instance.com"}
}

// SetConfigService lets the integration renew its OAuth login before the
// access token expires and save the rotated tokens.
func SetConfigService(i mcp.Integration, svc mcp.ConfigService) {
	if m, ok := i.(*metabase); ok {
		m.renewal.SetConfigService(svc)
	}
}

// SetToolsChangedHook registers fn to run when a signed-in tool list
// arrives after Tools returned without it, so search can reindex.
func SetToolsChangedHook(i mcp.Integration, fn func()) {
	if m, ok := i.(*metabase); ok {
		m.mu.Lock()
		m.toolsChanged = fn
		m.mu.Unlock()
	}
}

// HealthError explains why the last sign-in health check failed, such as
// Metabase's MCP server being turned off, or nil.
func HealthError(i mcp.Integration) error {
	m, ok := i.(*metabase)
	if !ok {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.healthErr
}

func (m *metabase) notifyToolsChanged() {
	m.mu.RLock()
	fn := m.toolsChanged
	m.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// Configure selects API key mode when api_key is set and Sign in with
// Metabase otherwise. The setup page clears the other mode's credential on
// save, so both are present only when METABASE_API_KEY overrides a saved
// sign-in.
func (m *metabase) Configure(ctx context.Context, creds mcp.Credentials) error {
	if key := creds["api_key"]; key != "" {
		baseURL := strings.TrimRight(strings.TrimSpace(creds["url"]), "/")
		if baseURL == "" {
			return fmt.Errorf("metabase: url is required")
		}
		native := newClient(key, baseURL)
		m.mu.Lock()
		retired := m.detachHostedLocked()
		m.native = native
		m.mu.Unlock()
		// Ending the old session is best effort; it is abandoned either way.
		_ = retired.End()
		return nil
	}
	token := strings.TrimSpace(creds[remotemcp.CredKeyAccessToken])
	if token == "" {
		return errNoCredential
	}
	origin, _, err := SignInTarget(creds["url"])
	if err != nil {
		return err
	}
	m.mu.Lock()
	retired, err := m.configureHostedLocked(ctx, creds, token, origin)
	if err == nil {
		// A working API key stays active until the sign-in is configured.
		m.native = nil
	}
	m.mu.Unlock()
	return errors.Join(err, retired.End())
}

// configureHostedLocked points the hosted session at origin with token and
// returns any session it replaced, for the caller to end after unlocking.
func (m *metabase) configureHostedLocked(ctx context.Context, creds mcp.Credentials, token, origin string) (*remotemcp.ToolSession, error) {
	m.configGen++
	m.healthErr = nil
	credentials := mcp.Credentials{"access_token": token}
	if m.hosted != nil && m.hosted.Origin() == origin {
		if err := m.hosted.Remote().Configure(ctx, credentials); err != nil {
			return nil, err
		}
		if m.creds[remotemcp.CredKeyAccessToken] != token {
			// A new login may carry different consent, so the tool list is
			// read again.
			m.hosted.ResetTools()
		}
		m.creds = maps.Clone(creds)
		return nil, nil
	}
	remote := m.buildRemote(origin)
	if err := remote.Configure(ctx, credentials); err != nil {
		return nil, fmt.Errorf("metabase: configure MCP client: %w", errors.Join(err, remotemcp.CloseIntegration(remote)))
	}
	previous := m.hosted
	m.hosted = remotemcp.NewToolSession(remote, origin, m.notifyToolsChanged)
	m.creds = maps.Clone(creds)
	return previous, nil
}

func (m *metabase) buildRemote(origin string) mcp.Integration {
	if m.newRemote != nil {
		return m.newRemote(origin)
	}
	return remotemcp.NewWithOptions(integrationName, origin, remotemcp.Options{EndpointPath: mcpPath, Structured: true})
}

// renewIfDue renews the login when its access token has less than
// remotemcp.RenewalLead left. If renewal fails while the token still works,
// the failure is logged and the token is used until it expires.
func (m *metabase) renewIfDue(ctx context.Context) error {
	m.mu.RLock()
	creds, generation, hosted := m.creds, m.configGen, m.hosted
	m.mu.RUnlock()
	if hosted == nil {
		return nil
	}
	target := remotemcp.RenewalTarget{Integration: integrationName, ServerURL: hosted.Origin(), Resource: hosted.Origin() + mcpPath}
	fresh, renewed, err := m.renewal.Fresh(ctx, target, creds)
	if err != nil {
		if remotemcp.TokenExpired(creds, time.Now()) {
			return err
		}
		log.Printf("WARN: %v", err)
		return nil
	}
	if !renewed {
		return nil
	}
	token := strings.TrimSpace(fresh[remotemcp.CredKeyAccessToken])
	if token == "" {
		return fmt.Errorf("metabase: renewed login has no access token")
	}
	m.mu.Lock()
	if m.configGen != generation {
		m.mu.Unlock()
		return nil
	}
	retired, err := m.configureHostedLocked(ctx, fresh, token, hosted.Origin())
	m.mu.Unlock()
	return errors.Join(err, retired.End())
}

func (m *metabase) active() (*client, *remotemcp.ToolSession) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.native, m.hosted
}

// diagnose probes the MCP endpoint with the saved token to explain a
// failure, such as an admin turning the MCP server off. It returns nil when
// the endpoint answers normally, so the original failure stands.
// The token is read only while hosted is still the current session, so a
// session replaced by a new instance is never probed with the new token.
func (m *metabase) diagnose(ctx context.Context, hosted *remotemcp.ToolSession) error {
	m.mu.RLock()
	current := m.hosted == hosted
	token := m.creds[remotemcp.CredKeyAccessToken]
	m.mu.RUnlock()
	if !current {
		return nil
	}
	return probe(ctx, &http.Client{Timeout: probeTimeout}, hosted.Origin(), token)
}

// Healthy makes a real authenticated call in sign-in mode: it initializes
// an MCP session and lists tools. HealthError explains a failure.
func (m *metabase) Healthy(ctx context.Context) bool {
	native, hosted := m.active()
	if native != nil {
		return native.healthy(ctx)
	}
	if hosted == nil {
		return false
	}
	if err := m.renewIfDue(ctx); err != nil {
		m.recordHealth(hosted, err)
		return false
	}
	if _, hosted = m.active(); hosted == nil {
		return false
	}
	if !hosted.Remote().Healthy(ctx) {
		cause := m.diagnose(ctx, hosted)
		if cause == nil {
			cause = fmt.Errorf("metabase: the MCP server at %s%s did not answer an authenticated tool listing", hosted.Origin(), mcpPath)
		}
		m.recordHealth(hosted, cause)
		return false
	}
	m.recordHealth(hosted, nil)
	_ = hosted.Await(ctx)
	return true
}

// recordHealth stores err unless the session was replaced meanwhile.
func (m *metabase) recordHealth(hosted *remotemcp.ToolSession, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hosted == hosted {
		m.healthErr = err
	}
}

// Tools returns the native catalog in API key mode and before any
// configuration, so search can find Metabase tools. Signed in, it returns
// the tools Metabase's MCP server offers, waiting at most firstListWait for
// the first list; the fetch runs in the background and is shared by every
// caller.
func (m *metabase) Tools() []mcp.ToolDefinition {
	native, hosted := m.active()
	if native != nil || hosted == nil {
		return cloneTools(nativeTools)
	}
	tools, known := hosted.Cached()
	if !known {
		ctx, cancel := context.WithTimeout(context.Background(), firstListWait)
		defer cancel()
		// An expired login would fail the listing although its refresh
		// token still works.
		if err := m.renewIfDue(ctx); err != nil {
			log.Printf("WARN: %v", err)
		}
		if _, hosted = m.active(); hosted == nil {
			return cloneTools(nativeTools)
		}
		_ = hosted.Await(ctx)
		tools = hosted.ToolsOrMarkMissing()
	}
	return decorateHosted(tools)
}

// decorateHosted adds wayfinding to Metabase's own descriptions.
func decorateHosted(tools []mcp.ToolDefinition) []mcp.ToolDefinition {
	out := cloneTools(tools)
	for i := range out {
		if out[i].Name == hostedEntryTool && !strings.Contains(out[i].Description, "Start here") {
			out[i].Description += " Start here for Metabase BI, dashboards, saved questions, and analytics queries."
		}
		if out[i].Parameters == nil {
			out[i].Parameters = map[string]string{}
		}
	}
	return out
}

func cloneTools(tools []mcp.ToolDefinition) []mcp.ToolDefinition {
	out := make([]mcp.ToolDefinition, len(tools))
	for i, tool := range tools {
		tool.Parameters = maps.Clone(tool.Parameters)
		tool.Required = append([]string(nil), tool.Required...)
		out[i] = tool
	}
	return out
}

// Execute routes by the active mode, so a name both modes share (such as
// metabase_search or metabase_execute_query) reaches the active backend.
func (m *metabase) Execute(ctx context.Context, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	native, hosted := m.active()
	if native != nil {
		return native.execute(ctx, toolName, args)
	}
	if hosted == nil {
		return mcp.ErrResult(mcp.ErrNotConfigured)
	}
	if err := m.renewIfDue(ctx); err != nil {
		return mcp.ErrResult(err)
	}
	if _, hosted = m.active(); hosted == nil {
		return mcp.ErrResult(mcp.ErrNotConfigured)
	}
	return m.executeHosted(ctx, hosted, toolName, args)
}

// executeHosted forwards a call only for a tool Metabase's server listed,
// and explains transport failures such as a disabled MCP server.
func (m *metabase) executeHosted(ctx context.Context, hosted *remotemcp.ToolSession, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	if err := hosted.Await(ctx); err != nil {
		if cause := m.diagnose(ctx, hosted); cause != nil {
			return mcp.ErrResult(cause)
		}
		return mcp.ErrResult(fmt.Errorf("metabase: list MCP tools: %w", err))
	}
	if !hosted.Lists(toolName) {
		return mcp.ErrResult(fmt.Errorf("unknown tool: %s (signed in to Metabase's MCP server, which offers a different tool set from API key mode; search again to see its tools)", toolName))
	}
	// remotemcp strips its own "metabase_" prefix to recover the upstream name.
	result, err := hosted.Remote().Execute(ctx, toolName, args)
	if err == nil && result != nil && result.IsError && transportRefusal(result.Data) {
		if cause := m.diagnose(ctx, hosted); cause != nil {
			return mcp.ErrResult(cause)
		}
	}
	return result, err
}

// transportRefusal reports whether a failed call's text is an HTTP refusal
// from the MCP client rather than a tool's own error message.
func transportRefusal(text string) bool {
	return strings.HasSuffix(text, http.StatusText(http.StatusForbidden)) ||
		strings.HasSuffix(text, http.StatusText(http.StatusUnauthorized)) ||
		strings.HasPrefix(text, "connect to ")
}

// CompactSpec serves the REST specs except in sign-in mode. MCP responses
// are shaped by Metabase's server, so a native spec must never project them
// even where a tool name is shared.
func (m *metabase) CompactSpec(toolName mcp.ToolName) ([]mcp.CompactField, bool) {
	if m.signedIn() {
		return nil, false
	}
	fields, ok := fieldCompactionSpecs[toolName]
	return fields, ok
}

func (m *metabase) MaxBytes(toolName mcp.ToolName) (int, bool) {
	if m.signedIn() {
		return 0, false
	}
	n, ok := maxBytesByTool[toolName]
	return n, ok
}

func (m *metabase) signedIn() bool {
	native, hosted := m.active()
	return native == nil && hosted != nil
}

// Close ends the MCP session and any tool fetch. It is safe to call more
// than once; a later Configure starts fresh.
func (m *metabase) Close() error {
	m.mu.Lock()
	retired := m.detachHostedLocked()
	m.native = nil
	m.mu.Unlock()
	return retired.End()
}

// detachHostedLocked unhooks the hosted session so it can be ended after
// the lock is released; callers hold m.mu.
func (m *metabase) detachHostedLocked() *remotemcp.ToolSession {
	m.configGen++
	retired := m.hosted
	m.hosted = nil
	m.creds = nil
	m.healthErr = nil
	return retired
}

// Package panther connects to Panther, the cloud SIEM, for security alerts,
// detections, data lake log search, log sources, schemas, and users. It has
// two modes, and exactly one is active; both use the instance URL a user
// configures.
//
// Sign in with Panther proxies Panther Remote MCP (beta, Panther 1.124+) at
// https://api.<instance>/mcp. Each user signs in with OAuth (dynamic client
// registration, PKCE, loopback redirect) and grants a subset of their own
// role's permissions on Panther's consent screen. Panther does not publish the
// tool list, which depends on that consent, so tools come from the server and
// are classified from their MCP annotations.
//
// API token mode calls Panther's REST API, and its GraphQL API where REST has
// no coverage (data lake, log sources, schemas, metrics), with an API token.
// It works on any Panther version and needs no api. subdomain for Remote MCP.
// An api_token credential selects this mode.
package panther

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"strings"
	"sync"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/compact"
	"github.com/daltoniam/switchboard/remotemcp"
)

const (
	integrationName = "panther"

	// hostedEntryTool gets the "Start here" hint in sign-in mode when
	// Panther's server offers it.
	hostedEntryTool = mcp.ToolName("panther_list_alerts")
)

// firstListWait bounds how long Tools waits for the first Remote MCP tool
// list. Search indexes tools when the configuration changes, so returning
// before the list arrives would leave a signed-in Panther unsearchable until
// the next change; a slow server still cannot stall search for long.
var firstListWait = 10 * time.Second

var (
	_ mcp.Integration                = (*panther)(nil)
	_ mcp.PlainTextCredentials       = (*panther)(nil)
	_ mcp.OptionalCredentials        = (*panther)(nil)
	_ mcp.FieldCompactionIntegration = (*panther)(nil)
	_ mcp.ToolMaxBytesIntegration    = (*panther)(nil)
	_ io.Closer                      = (*panther)(nil)
)

//go:embed compact.yaml
var compactYAML []byte

var compactResult = compact.MustLoadWithOverlay(integrationName, compactYAML, compact.Options{Strict: false})
var fieldCompactionSpecs = compactResult.Specs
var maxBytesByTool = compactResult.MaxBytes

type panther struct {
	mu sync.RWMutex
	// native is set in API token mode; hosted is nil then.
	native *client
	hosted *remotemcp.ToolSession
	// creds are the sign-in credentials the hosted session was built from.
	creds   mcp.Credentials
	renewal remotemcp.TokenRenewal
	// configGen changes on every Configure and Close, so a renewal that
	// started from older credentials does not overwrite newer ones or
	// reopen a closed adapter.
	configGen uint64
	// newRemote builds the Remote MCP client; tests replace it.
	newRemote func(origin string) mcp.Integration
	// toolsChanged is told when a tool list arrives after Tools already
	// returned without it, so search can reindex.
	toolsChanged func()
}

// SetToolsChangedHook registers fn to run when a signed-in tool list
// arrives after Tools returned without it (the first fetch outlasted
// firstListWait or failed and later succeeded). Search indexes tools only
// when the configuration changes, so without it a slow first listing would
// leave Panther unsearchable until the next change.
func SetToolsChangedHook(i mcp.Integration, fn func()) {
	if p, ok := i.(*panther); ok {
		p.mu.Lock()
		p.toolsChanged = fn
		p.mu.Unlock()
	}
}

func (p *panther) notifyToolsChanged() {
	p.mu.RLock()
	fn := p.toolsChanged
	p.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// SetConfigService lets the integration renew its OAuth login before the
// access token expires and save the rotated tokens.
func SetConfigService(i mcp.Integration, svc mcp.ConfigService) {
	if p, ok := i.(*panther); ok {
		p.renewal.SetConfigService(svc)
	}
}

// New returns the Panther integration.
func New() mcp.Integration {
	return &panther{}
}

func (p *panther) Name() string { return integrationName }

func (p *panther) PlainTextKeys() []string { return []string{"instance_url"} }

func (p *panther) OptionalKeys() []string { return []string{"api_token", "mcp_access_token"} }

// Configure selects API token mode when api_token is set and Sign in with
// Panther otherwise. The setup page clears the other mode's credential on
// save, so both are present only when PANTHER_API_TOKEN overrides a saved
// sign-in.
func (p *panther) Configure(ctx context.Context, creds mcp.Credentials) error {
	inst, err := resolveInstance(creds["instance_url"])
	if err != nil {
		return err
	}
	if token := strings.TrimSpace(creds["api_token"]); token != "" {
		native := newClient(token, inst)
		p.mu.Lock()
		retired := p.detachHostedLocked()
		p.native = native
		p.mu.Unlock()
		// Ending the old session is best effort; it is abandoned either way.
		_ = retired.End()
		return nil
	}
	token := strings.TrimSpace(creds[remotemcp.CredKeyAccessToken])
	if token == "" {
		return errNoCredential
	}
	p.mu.Lock()
	retired, err := p.configureHostedLocked(ctx, creds, token, inst.mcpOrigin)
	if err == nil {
		// A working API token stays active until the sign-in is configured.
		p.native = nil
	}
	p.mu.Unlock()
	return errors.Join(err, retired.End())
}

// configureHostedLocked points the hosted session at origin with token and
// returns any session it replaced, for the caller to end after unlocking.
func (p *panther) configureHostedLocked(ctx context.Context, creds mcp.Credentials, token, origin string) (*remotemcp.ToolSession, error) {
	p.configGen++
	credentials := mcp.Credentials{"access_token": token}
	if p.hosted != nil && p.hosted.Origin() == origin {
		if err := p.hosted.Remote().Configure(ctx, credentials); err != nil {
			return nil, err
		}
		if p.creds[remotemcp.CredKeyAccessToken] != token {
			// A new login may carry different consent, so the tool list is
			// read again.
			p.hosted.ResetTools()
		}
		p.creds = maps.Clone(creds)
		return nil, nil
	}
	remote := p.buildRemote(origin)
	if err := remote.Configure(ctx, credentials); err != nil {
		return nil, fmt.Errorf("panther: configure Remote MCP: %w", errors.Join(err, remotemcp.CloseIntegration(remote)))
	}
	previous := p.hosted
	p.hosted = remotemcp.NewToolSession(remote, origin, p.notifyToolsChanged)
	p.creds = maps.Clone(creds)
	return previous, nil
}

func (p *panther) buildRemote(origin string) mcp.Integration {
	if p.newRemote != nil {
		return p.newRemote(origin)
	}
	return remotemcp.NewWithOptions(integrationName, origin, remotemcp.Options{Structured: true})
}

// renewIfDue renews the login when its access token has less than
// remotemcp.RenewalLead left. If renewal fails while the token still works,
// the failure is logged and the token is used until it expires.
func (p *panther) renewIfDue(ctx context.Context) error {
	p.mu.RLock()
	creds, generation, hosted := p.creds, p.configGen, p.hosted
	p.mu.RUnlock()
	if hosted == nil {
		return nil
	}
	target := remotemcp.RenewalTarget{Integration: integrationName, ServerURL: hosted.Origin(), Resource: hosted.Origin() + mcpPath}
	fresh, renewed, err := p.renewal.Fresh(ctx, target, creds)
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
		return fmt.Errorf("panther: renewed login has no access token")
	}
	p.mu.Lock()
	if p.configGen != generation {
		p.mu.Unlock()
		return nil
	}
	retired, err := p.configureHostedLocked(ctx, fresh, token, hosted.Origin())
	p.mu.Unlock()
	return errors.Join(err, retired.End())
}

func (p *panther) active() (*client, *remotemcp.ToolSession) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.native, p.hosted
}

func (p *panther) Healthy(ctx context.Context) bool {
	native, hosted := p.active()
	if native != nil {
		return native.healthy(ctx)
	}
	if hosted == nil || p.renewIfDue(ctx) != nil {
		return false
	}
	_, hosted = p.active()
	if hosted == nil || !hosted.Remote().Healthy(ctx) {
		return false
	}
	_ = hosted.Await(ctx)
	return true
}

// Tools returns the native catalog in API token mode and before any
// configuration, so search can find Panther tools. Signed in, it returns the
// tools Panther's server offers, waiting at most firstListWait for the first
// list; the fetch runs in the background and is shared by every caller.
func (p *panther) Tools() []mcp.ToolDefinition {
	native, hosted := p.active()
	if native != nil || hosted == nil {
		return cloneTools(nativeTools)
	}
	tools, known := hosted.Cached()
	if !known {
		ctx, cancel := context.WithTimeout(context.Background(), firstListWait)
		defer cancel()
		// An expired login would fail the listing although its refresh
		// token still works.
		if err := p.renewIfDue(ctx); err != nil {
			log.Printf("WARN: %v", err)
		}
		if _, hosted = p.active(); hosted == nil {
			return cloneTools(nativeTools)
		}
		_ = hosted.Await(ctx)
		tools = hosted.ToolsOrMarkMissing()
	}
	return decorateHosted(tools)
}

// decorateHosted adds wayfinding to Panther's own descriptions.
func decorateHosted(tools []mcp.ToolDefinition) []mcp.ToolDefinition {
	out := cloneTools(tools)
	for i := range out {
		if out[i].Name == hostedEntryTool && !strings.Contains(out[i].Description, "Start here") {
			out[i].Description += " Start here for Panther SIEM security alert triage and incident investigation."
		}
		if out[i].Parameters == nil {
			out[i].Parameters = map[string]string{}
		}
	}
	return out
}

func (p *panther) Execute(ctx context.Context, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	native, hosted := p.active()
	if native != nil {
		return native.execute(ctx, toolName, args)
	}
	if hosted == nil {
		return mcp.ErrResult(mcp.ErrNotConfigured)
	}
	if err := p.renewIfDue(ctx); err != nil {
		return mcp.ErrResult(err)
	}
	_, hosted = p.active()
	if hosted == nil {
		return mcp.ErrResult(mcp.ErrNotConfigured)
	}
	return executeHosted(ctx, hosted, toolName, args)
}

// CompactSpec serves the REST and GraphQL specs in API token mode only.
// Remote MCP responses are shaped by Panther's server, so a native spec must
// never project them even where a tool name is shared.
func (p *panther) CompactSpec(toolName mcp.ToolName) ([]mcp.CompactField, bool) {
	if native, _ := p.active(); native == nil {
		return nil, false
	}
	fields, ok := fieldCompactionSpecs[toolName]
	return fields, ok
}

func (p *panther) MaxBytes(toolName mcp.ToolName) (int, bool) {
	if native, _ := p.active(); native == nil {
		return 0, false
	}
	n, ok := maxBytesByTool[toolName]
	return n, ok
}

// Close ends the Remote MCP session and any tool fetch. It is safe to call
// more than once; a later Configure starts fresh.
func (p *panther) Close() error {
	p.mu.Lock()
	retired := p.detachHostedLocked()
	p.native = nil
	p.mu.Unlock()
	return retired.End()
}

// detachHostedLocked unhooks the hosted session so it can be ended after
// the lock is released; callers hold p.mu.
func (p *panther) detachHostedLocked() *remotemcp.ToolSession {
	p.configGen++
	retired := p.hosted
	p.hosted = nil
	p.creds = nil
	return retired
}

// executeHosted forwards a call only for a tool Panther's server listed, so
// a name the consent screen did not grant fails here with a clear error.
func executeHosted(ctx context.Context, hosted *remotemcp.ToolSession, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	if err := hosted.Await(ctx); err != nil {
		return mcp.ErrResult(fmt.Errorf("panther: list Remote MCP tools: %w", err))
	}
	if !hosted.Lists(toolName) {
		return mcp.ErrResult(fmt.Errorf("unknown tool: %s (signed in to Panther Remote MCP, which offers only the tools your consent granted; search again or sign in again to grant more)", toolName))
	}
	// remotemcp strips its own "panther_" prefix to recover the upstream name.
	return hosted.Remote().Execute(ctx, toolName, args)
}

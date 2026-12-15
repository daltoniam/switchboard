package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/awm"
	"github.com/daltoniam/switchboard/compact"
	"github.com/daltoniam/switchboard/script"
	"github.com/daltoniam/switchboard/version"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type alternateViewHints struct {
	Views map[string]string `json:"views"`
}

type viewErrorResponse struct {
	Error   string       `json:"error"`
	Message string       `json:"message"`
	Tool    mcp.ToolName `json:"tool"`
}

type responseTooLarge struct {
	Error string       `json:"error"`
	Hint  string       `json:"hint"`
	Limit int          `json:"limit"`
	Size  int          `json:"size"`
	Tool  mcp.ToolName `json:"tool"`
}

const defaultSearchLimit = 20
const defaultMaxResponseBytes = 50 * 1024 // 50KB

// responseLimitFor returns the effective response byte cap for an integration
// and tool. Tools whose integration implements PerToolMaxResponseBytesIntegration
// and returns a value above the default take priority; otherwise the
// integration-wide MaxResponseBytesIntegration override applies; otherwise the
// server default. Values at or below the default are always ignored so the
// safety net cannot be lowered by an integration.
func responseLimitFor(integration mcp.Integration, toolName mcp.ToolName) int {
	if pti, ok := integration.(mcp.PerToolMaxResponseBytesIntegration); ok {
		if v, ok := pti.MaxResponseBytesForTool(toolName); ok && v > defaultMaxResponseBytes {
			return v
		}
	}
	if mri, ok := integration.(mcp.MaxResponseBytesIntegration); ok {
		if v := mri.MaxResponseBytes(); v > defaultMaxResponseBytes {
			return v
		}
	}
	return defaultMaxResponseBytes
}

// searchToolInfo represents a tool in search results.
type searchToolInfo struct {
	Integration string            `json:"integration"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Parameters  map[string]string `json:"parameters"`
	Required    []string          `json:"required,omitempty"`
	Configured  *bool             `json:"configured,omitempty"` // nil = omitted (configured); false = not yet configured
}

// searchableIntegration pairs an integration with its name for iteration.
type searchableIntegration struct {
	name        string
	integration mcp.Integration
}

const (
	defaultBreakerThreshold = 5
	defaultBreakerCooldown  = 30 * time.Second
)

// Server wraps the MCP SDK server and exposes search/execute tools.
type Server struct {
	mcpServer         *mcpsdk.Server
	services          *mcp.Services
	scriptEngine      *script.Engine
	sessionStore      SessionStore
	retryBackoff      time.Duration
	breakers          map[string]*breaker
	breakerThreshold  int
	breakerCooldown   time.Duration
	searchMu          sync.RWMutex
	idf               map[string]float64
	synMap            map[string][]string
	allTools          []toolWithIntegration // pre-indexed tools with token sets
	catalogBytes      int64                 // byte size of full tool catalog (for savings accounting)
	discoverAll       bool
	extraInstructions string // appended to the base MCP instructions
	features          []func(*mcpsdk.Server)
	projectCatalog    *ProjectCatalogServer
	projectWorkStore  *awm.Store
	projectWorkWrites bool
	diagrams          DiagramDisplayer
}

// baseInstructions is the default guidance sent to clients in the MCP
// initialize response. Deployments can append deployment-specific guidance
// (e.g. "this org has private tunnels") via WithExtraInstructions.
const baseInstructions = "Switchboard aggregates tools from multiple integrations " +
	"behind two meta-tools: search and execute. " +
	"Always search before calling execute — do not guess tool names. " +
	"Search uses synonym matching, so short keyword queries work best " +
	"(e.g., {\"query\": \"get page\"} finds notion_retrieve_page). " +
	"Use the session tool to set context (e.g., owner/repo) once — " +
	"subsequent execute calls auto-inject those values as defaults. " +
	"Use the history tool to review prior calls after context compression. " +
	"Every execute result is auto-pinned ($1, $2, ...) — use pin to retrieve or " +
	"pass handles like $1.field in execute arguments to reference previous results."

// Option configures optional Server behavior.
type Option func(*Server)

// WithDiscoverAll makes search return tools from all registered
// integrations, not just enabled ones. Unconfigured tools are marked
// with configured=false so LLMs know they can't be executed yet.
func WithDiscoverAll(v bool) Option {
	return func(s *Server) { s.discoverAll = v }
}

// WithSessionTTL configures how long idle sessions are kept before eviction.
// A zero or negative value uses DefaultSessionTTL (1h).
func WithSessionTTL(ttl time.Duration) Option {
	return func(s *Server) { s.sessionStore = NewMemorySessionStore(ttl) }
}

// WithSessionStore replaces the default in-memory session store with a custom
// implementation. Use this to plug in durable storage (Postgres, file-backed, etc.).
func WithSessionStore(store SessionStore) Option {
	return func(s *Server) { s.sessionStore = store }
}

// WithExtraInstructions appends deployment-specific guidance to the base MCP
// instructions returned in the initialize response. Hosted deployments use
// this to tell clients about capabilities that only exist for some orgs — for
// example that an org has private-resource tunnels and how to target them.
// The text is appended after the base instructions, separated by a space.
func WithExtraInstructions(text string) Option {
	return func(s *Server) { s.extraInstructions = strings.TrimSpace(text) }
}

// WithMCPFeatures registers additional MCP prompts or resources on the
// underlying SDK server after the built-in tools are in place. Hosted
// deployments use this to expose org-scoped skills as prompts/resources
// without changing Switchboard's search/execute tool surface.
func WithMCPFeatures(register func(*mcpsdk.Server)) Option {
	return func(s *Server) {
		if register != nil {
			s.features = append(s.features, register)
		}
	}
}

// WithProjectCatalog attaches Project Catalog tools and resources to the main
// /mcp server. When nil, catalog surface is omitted.
func WithProjectCatalog(cat *ProjectCatalogServer) Option {
	return func(s *Server) { s.projectCatalog = cat }
}

// WithProjectWorkModel attaches project_work_profile / project_work_session /
// project_agent_profile / project_resource / project_resource_binding tools
// backed by a filesystem store under the Switchboard config root.
// writesEnabled should match project_catalog.writes_enabled so work-model mutations
// share the same safety switch as catalog create/update/delete.
func WithProjectWorkModel(store *awm.Store, writesEnabled bool) Option {
	return func(s *Server) {
		s.projectWorkStore = store
		s.projectWorkWrites = writesEnabled
	}
}

// staticMCPCapabilities advertises a stable tool/prompt/resource list.
// Crush 0.89 / MCP SDK 1.7 opens a long-lived subscriptions/listen stream
// whenever any *.listChanged flag is true. Switchboard serves MCP from
// request-scoped servers (especially hosted mcpd StatelessHandler), so that
// stream has nowhere to live and the client tears down tools/list with it.
// Prompts and resources must be pinned too: hosted skills register them via
// WithMCPFeatures, and a nil Prompts/Resources field lets the SDK infer
// listChanged=true. Project catalog can still override Resources after this
// default when subscriptions are actually supported.
func staticMCPCapabilities() *mcpsdk.ServerCapabilities {
	// Non-nil Capabilities overrides the SDK default {"logging":{}}. Logging
	// is deprecated in 2026-07-28 and must not be advertised on modern
	// server/discover. listChanged stays false so clients do not open a
	// long-lived subscriptions/listen stream for a static list.
	return &mcpsdk.ServerCapabilities{
		Tools:     &mcpsdk.ToolCapabilities{ListChanged: false},
		Prompts:   &mcpsdk.PromptCapabilities{ListChanged: false},
		Resources: &mcpsdk.ResourceCapabilities{ListChanged: false},
	}
}

// New creates a Server that exposes two MCP tools — search and execute —
// following the Cloudflare "code mode" pattern for progressive discovery
// and efficient tool execution.
func New(services *mcp.Services, opts ...Option) *Server {
	s := &Server{
		services:         services,
		sessionStore:     NewMemorySessionStore(DefaultSessionTTL),
		retryBackoff:     500 * time.Millisecond,
		breakers:         make(map[string]*breaker),
		breakerThreshold: defaultBreakerThreshold,
		breakerCooldown:  defaultBreakerCooldown,
	}
	for _, opt := range opts {
		opt(s)
	}

	instructions := baseInstructions
	if s.diagrams != nil {
		instructions += " Call display_mermaid directly (not through execute) to show the user a Mermaid diagram."
	}
	if s.extraInstructions != "" {
		instructions += " " + s.extraInstructions
	}
	caps := staticMCPCapabilities()
	serverOpts := &mcpsdk.ServerOptions{
		Instructions: instructions,
		Capabilities: caps,
	}
	if s.projectCatalog != nil {
		caps.Resources = &mcpsdk.ResourceCapabilities{ListChanged: true, Subscribe: true}
		serverOpts.SubscribeHandler = func(context.Context, *mcpsdk.SubscribeRequest) error { return nil }
		serverOpts.UnsubscribeHandler = func(context.Context, *mcpsdk.UnsubscribeRequest) error { return nil }
	}
	s.mcpServer = mcpsdk.NewServer(
		&mcpsdk.Implementation{
			Name:    "switchboard",
			Version: version.String(),
		},
		serverOpts,
	)

	s.scriptEngine = script.New(&toolExecutor{server: s})

	s.registerTools()
	for _, register := range s.features {
		register(s.mcpServer)
	}
	if s.projectCatalog != nil {
		s.projectCatalog.AttachTo(s.mcpServer)
	}
	if s.projectWorkStore != nil {
		AttachProjectWorkModel(s.mcpServer, s.projectWorkStore, s.projectWorkWrites)
	}
	return s
}

func (s *Server) registerTools() {
	s.configureIntegrations()
	s.buildSearchIndex()

	searchTool := &mcpsdk.Tool{
		Name: "search",
		Description: `Search available tools across all integrations (GitHub, Datadog, Linear, Sentry, Slack, etc.).

IMPORTANT: Always search before calling execute. Do NOT guess tool names.

Query format — use 1-2 keywords, not full sentences. Fewer words = better results:
- {"query": "create ticket"} — synonym matching finds linear_create_issue
- {"query": "slack send"} — integration name + verb is ideal
- {"integration": "sentry", "query": "errors"} — or use the integration filter
Avoid 4+ word queries — they return fewer results. Search twice with short queries instead of once with a long query.`,
		InputSchema: objectSchema(map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Search query to filter tools. Leave empty to list all available tools. Matches against tool names, descriptions, and integration names.",
			},
			"integration": map[string]any{
				"type":        "string",
				"description": "Filter by integration name (e.g., \"github\", \"slack\", \"linear\"). When set, only returns tools from that integration.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of tools to return. Defaults to 20. Set to 0 to return only the total count.",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Number of results to skip for pagination. Defaults to 0.",
			},
		}, nil),
	}

	executeTool := &mcpsdk.Tool{
		Name: "execute",
		Description: `Execute a tool or run a JavaScript script that chains multiple tool calls.

PREFER scripts when a task requires 2+ tool calls or crosses integrations — intermediate
results stay server-side and never enter the conversation, saving tokens dramatically.

Mode 1 — Script (provide script):
  Write ES5 JavaScript (var, function(){}, string + concatenation). No let/const, arrow functions, template literals, or destructuring.
  Call api.call(toolName, args) to invoke tools. Chain multiple calls, filter results, and return only what you need.

  {"script": "var issues = api.call('linear_search_issues', {query: 'BUG-1234'}); var email = issues[0].assignee.email; var user = api.call('postgres_execute_query', {query: 'SELECT * FROM users WHERE email = $1', params: [email]}); ({issue: issues[0], dbUser: user[0]});"}

Mode 2 — Single tool (provide tool_name + arguments):
  Use for one-off calls where scripting adds no benefit.

  {"tool_name": "github_list_issues", "arguments": {"owner": "golang", "repo": "go"}}

Script API:
  api.call(toolName, args[, opts]) — returns parsed JSON object. Use for data you need to read fields from (issues, PRs, metrics).
    Optional opts: {fields: ["id", "title", "user.login"]} for server-side field projection. Dot-notation and brackets supported.
    Throws on error (kills script). For partial-failure resilience, use tryCall.
  api.tryCall(toolName, args[, opts]) — non-throwing call. Returns {ok: true, data: ...} or {ok: false, error: "..."}.
    Also supports field projection. Prefer for cross-integration scripts where partial results are useful.
  api.callRendered(toolName, args) — returns LLM-readable STRING (markdown or compacted JSON) instead of a JSON object.
    The return value is a STRING, not an object — use string concatenation (+), not .field access.
    Use for document content you need as readable text (pages, emails, issues). Do NOT use when you need field access.
    No field projection. Throws on error.
  api.tryCallRendered(toolName, args) — non-throwing callRendered. Returns {ok: true, data: "rendered string"} or {ok: false, error: "..."}.
    The data value is a STRING. Do not JSON.parse() it — it is already the final readable text.
  console.log(...) — debug logging (included in output on error)

When to use call vs callRendered:
  Need .field access (data.id, result.items[0])? → api.call()
  Need readable text to pass to another tool or return to user? → api.callRendered()

Scripts can call integration tools — chain GitHub, Linear, Sentry, Datadog, Slack, etc. in one script.
Scripts CANNOT call the search or execute meta-tools. Use search before writing a script to discover tool names.

List and search responses are automatically compacted to essential fields.
Use single-item get tools (e.g., github_get_issue) for full detail.
Responses over 50KB return an error — use filters, lower limit/per_page, or fetch individual items.
Script output is also capped at 50KB — return only the fields you need, not entire API responses.

Script examples:

Fetch a GitHub PR with field projection (only title, state, and branch refs returned):
  {"script": "var pr = api.call('github_get_pull', {owner: 'o', repo: 'r', pull_number: 42}, {fields: ['title', 'state', 'body', 'base.ref', 'head.ref']}); var diff = api.call('github_get_pull_diff', {owner: 'o', repo: 'r', pull_number: 42}); ({pr: pr, diff: diff});"}

Create a Linear issue then open a GitHub PR referencing it:
  {"script": "var issue = api.call('linear_create_issue', {team_id: 'TEAM-ID', title: 'Fix auth bug', description: 'Details...'}); var pr = api.call('github_create_pull', {owner: 'o', repo: 'r', title: issue.identifier + ': ' + issue.title, head: 'fix-auth', base: 'main', body: 'Resolves ' + issue.url}); ({issue: issue.identifier, pr_url: pr.html_url});"}

Look up a Sentry error, find the responsible deploy, and notify Slack:
  {"script": "var issue = api.call('sentry_get_issue', {issue_id: '12345'}); var deploys = api.call('sentry_list_deploys', {organization_slug: 'org', version: issue.firstRelease.version}); api.call('slack_post_message', {channel: '#alerts', text: 'Sentry issue ' + issue.title + ' introduced in deploy ' + deploys[0].environment}); ({sentry: issue.shortId, deploy: deploys[0].environment});"}

Cross-integration correlation with tryCall and field projection:
  {"script": "var pr = api.call('github_get_pull', {owner: 'o', repo: 'r', pull_number: 42}, {fields: ['title', 'state']}); var linear = api.tryCall('linear_search_issues', {query: pr.title}, {fields: ['issues.nodes[].identifier', 'issues.nodes[].title']}); ({pr: pr, linear: linear.ok ? linear.data : {error: linear.error}});"}

List issues with server-side projection (only id, title, labels — no manual .map() needed):
  {"script": "api.call('github_list_issues', {owner: 'o', repo: 'r', state: 'open'}, {fields: ['number', 'title', 'labels[].name']});"}

Pipe rendered document content between tools (callRendered returns readable text, not raw JSON):
  {"script": "var page = api.callRendered('notion_get_page_content', {page_id: 'abc'}); var summary = api.call('ollama_chat', {model: 'gemma3', messages: [{role: 'user', content: 'Summarize:\\n' + page}]}); ({summary: summary.message.content});"}`,
		InputSchema: objectSchema(map[string]any{
			"tool_name": map[string]any{
				"type":        "string",
				"description": "The exact name of the tool to execute (mutually exclusive with script)",
			},
			"arguments": map[string]any{
				"type":        "object",
				"description": "Arguments to pass to the tool (mutually exclusive with script)",
			},
			"script": map[string]any{
				"type":        "string",
				"description": "ES5 JavaScript code to execute server-side. Use var (not let/const), function() (not =>), string + concatenation (not template literals). Use api.call(toolName, args, {fields: [...]}) to invoke tools with optional field projection. Return the final result. (mutually exclusive with tool_name)",
			},
		}, nil),
	}

	sessionTool := &mcpsdk.Tool{
		Name: "session",
		Description: `Manage session-scoped context to avoid repeating parameters.

Set context once (e.g., owner/repo) and all subsequent execute calls auto-inject those values as defaults.
Explicit arguments always override session context.

Actions:
- "set": Upsert key-value pairs into session context
- "get": Return current session context
- "clear": Reset session context to empty

Example: {"action": "set", "context": {"owner": "daltoniam", "repo": "switchboard"}}
Then: execute({tool_name: "github_list_issues", arguments: {state: "open"}}) — owner/repo injected automatically.`,
		InputSchema: objectSchema(map[string]any{
			"action": map[string]any{
				"type":        "string",
				"description": `The action to perform: "set", "get", or "clear".`,
				"enum":        []string{"set", "get", "clear"},
			},
			"context": map[string]any{
				"type":        "object",
				"description": "Key-value pairs to set in session context (only for \"set\" action).",
			},
		}, []string{"action"}),
	}

	historyTool := &mcpsdk.Tool{
		Name: "history",
		Description: `Retrieve a compact log of tool calls made in this session.

Useful after context compression to recover what was already fetched without re-executing.
Returns: [{seq, tool, args, summary, is_error, timestamp}] ordered by time.`,
		InputSchema: objectSchema(map[string]any{
			"last_n": map[string]any{
				"type":        "integer",
				"description": "Number of recent entries to return (default 20, max 200).",
			},
			"tool": map[string]any{
				"type":        "string",
				"description": "Filter breadcrumbs to a specific tool name.",
			},
		}, nil),
	}

	pinTool := &mcpsdk.Tool{
		Name: "pin",
		Description: `Manage pinned results from previous execute calls.

Every successful execute auto-pins its result with a handle ($1, $2, ...).
Use handles in execute arguments to reference previous results without re-fetching:
  execute({tool_name: "github_get_issue", arguments: {owner: "$1.owner.login", issue_number: "$2.number"}})

Actions:
- "list": Show all pinned handles with tool name and size
- "get": Retrieve a pinned result by handle, optionally extracting a sub-field via path
- "unpin": Free memory by removing a pinned result`,
		InputSchema: objectSchema(map[string]any{
			"action": map[string]any{
				"type":        "string",
				"description": `The action to perform: "list", "get", or "unpin".`,
				"enum":        []string{"list", "get", "unpin"},
			},
			"handle": map[string]any{
				"type":        "string",
				"description": "The handle to operate on (e.g. \"$1\"). Required for get and unpin.",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Dot-notation path to extract a sub-field (e.g. \"user.login\"). Only for get.",
			},
		}, []string{"action"}),
	}

	s.mcpServer.AddTool(searchTool, s.handleSearch)
	s.mcpServer.AddTool(executeTool, s.handleExecute)
	s.mcpServer.AddTool(sessionTool, s.handleSession)
	s.mcpServer.AddTool(historyTool, s.handleHistory)
	s.mcpServer.AddTool(pinTool, s.handlePin)
	if s.diagrams != nil {
		s.mcpServer.AddTool(displayMermaidTool(), s.handleDisplayMermaid)
	}
}

func (s *Server) configureIntegrations() {
	for _, integration := range s.services.Registry.All() {
		name := integration.Name()
		ic, exists := s.services.Config.GetIntegration(name)
		if !exists {
			continue
		}

		// Enabled is explicit durable user intent. Startup must never flip it in
		// either direction based on transient credentials or network health.
		if !ic.Enabled {
			continue
		}

		if err := mcp.ConfigureIntegration(context.Background(), integration, ic); err != nil {
			log.Printf("WARN: failed to configure %q: %v", name, err)
			continue
		}

		log.Printf("Configured integration %q with %d tools", name, len(integration.Tools()))
	}
}

// searchableIntegrationNames returns the list of integration names included in search.
func (s *Server) searchableIntegrationNames() []string {
	if s.discoverAll {
		return s.services.Registry.Names()
	}
	return s.services.Config.EnabledIntegrations()
}

// SearchIndex returns the pre-computed search index for sharing with
// ProjectRouter. The returned data is read-only after init.
func (s *Server) SearchIndex() SearchIndex {
	s.searchMu.RLock()
	defer s.searchMu.RUnlock()
	return SearchIndex{IDF: s.idf, SynMap: s.synMap, AllTools: s.allTools}
}

func (s *Server) RefreshSearchIndex() {
	s.buildSearchIndex()
}

// buildSearchIndex builds the synonym map and IDF index for scored search.
// When discoverAll is true, indexes all registered integrations (not just enabled).
func (s *Server) buildSearchIndex() {
	synMap := buildSynonymMap(synonymGroups)

	var tools []toolWithIntegration
	if s.discoverAll {
		for _, integration := range s.services.Registry.All() {
			name := integration.Name()
			for _, tool := range integration.Tools() {
				tools = append(tools, toolWithIntegration{Integration: name, Tool: tool})
			}
		}
	} else {
		for _, name := range s.services.Config.EnabledIntegrations() {
			integration, ok := s.services.Registry.Get(name)
			if !ok {
				continue
			}
			for _, tool := range integration.Tools() {
				tools = append(tools, toolWithIntegration{Integration: name, Tool: tool})
			}
		}
	}
	idf := computeIDF(tools) // also populates tools[i].tokens
	catalogBytes := computeCatalogBytes(tools)

	s.searchMu.Lock()
	s.idf = idf
	s.synMap = synMap
	s.allTools = tools
	s.catalogBytes = catalogBytes
	s.searchMu.Unlock()
}

// computeCatalogBytes returns the byte size of a faithful tools/list payload
// for the given tool set. This is the baseline an LLM client would have to
// receive on every turn if it connected directly to each vendor's MCP server
// instead of going through Switchboard's two-tool surface (search + execute).
// Each entry is rendered as {name, description, inputSchema{type, properties, required}}
// — the same shape vendor MCPs emit. Errors fall back to zero (i.e., no credit
// claimed) rather than failing the whole index build.
func computeCatalogBytes(tools []toolWithIntegration) int64 {
	type schema struct {
		Type       string            `json:"type"`
		Properties map[string]string `json:"properties,omitempty"`
		Required   []string          `json:"required,omitempty"`
	}
	type listing struct {
		Name        mcp.ToolName `json:"name"`
		Description string       `json:"description"`
		InputSchema schema       `json:"inputSchema"`
	}
	entries := make([]listing, 0, len(tools))
	for _, t := range tools {
		entries = append(entries, listing{
			Name:        t.Tool.Name,
			Description: t.Tool.Description,
			InputSchema: schema{
				Type:       "object",
				Properties: t.Tool.Parameters,
				Required:   t.Tool.Required,
			},
		})
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return 0
	}
	return int64(len(data))
}

func (s *Server) handleSearch(ctx context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	start := time.Now()
	if s.services.Metrics != nil {
		s.services.Metrics.RecordSearch()
	}
	var args struct {
		Query       string `json:"query"`
		Integration string `json:"integration"`
		Limit       *int   `json:"limit"`
		Offset      int    `json:"offset"`
	}
	if req.Params.Arguments != nil {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			slog.Debug("search", "duration", time.Since(start), "err", err)
			return errorResult("invalid arguments: " + err.Error()), nil
		}
	}

	limit := defaultSearchLimit
	if args.Limit != nil {
		limit = max(*args.Limit, 0)
	}
	if args.Offset < 0 {
		args.Offset = 0
	}

	query := strings.ToLower(args.Query)

	type toolInfo = searchToolInfo

	// Build the set of enabled integrations for configured/unconfigured tagging.
	enabledList := s.services.Config.EnabledIntegrations()
	enabledSet := make(map[string]bool, len(enabledList))
	for _, name := range enabledList {
		enabledSet[name] = true
	}

	// Collect searchable integrations: enabled only, or all registered if discoverAll.
	var searchable []searchableIntegration
	if s.discoverAll {
		for _, i := range s.services.Registry.All() {
			searchable = append(searchable, searchableIntegration{name: i.Name(), integration: i})
		}
	} else {
		for _, name := range enabledList {
			if i, ok := s.services.Registry.Get(name); ok {
				searchable = append(searchable, searchableIntegration{name: name, integration: i})
			}
		}
	}

	var all []toolInfo

	if query != "" {
		all = s.scoredSearch(query, args.Integration)
	} else {
		all = s.unrankedSearch(args.Integration, searchable)
	}

	// Tag unconfigured tools when discoverAll is active.
	if s.discoverAll {
		for i := range all {
			if !enabledSet[all[i].Integration] {
				f := false
				all[i].Configured = &f
			}
		}
	}

	total := len(all)

	// Clamp offset.
	offset := args.Offset
	if offset > total {
		offset = total
	}

	// Slice the window. limit=0 intentionally yields an empty page (count-only mode).
	end := offset + limit
	if end > total {
		end = total
	}
	page := all[offset:end]

	type response struct {
		Summary          string            `json:"summary"`
		ScriptHint       string            `json:"script_hint,omitempty"`
		SharedParameters map[string]string `json:"shared_parameters,omitempty"`
		Total            int               `json:"total"`
		Offset           int               `json:"offset"`
		Limit            int               `json:"limit"`
		HasMore          bool              `json:"has_more"`
		Integrations     []string          `json:"integrations"`
		Tools            []toolInfo        `json:"tools"`
	}

	summary := fmt.Sprintf("Found %d tools", total)
	if query != "" {
		summary += fmt.Sprintf(" matching %q", args.Query)
	}

	var scriptHint string
	if total > 1 {
		seen := map[string]bool{}
		for _, t := range page {
			seen[t.Integration] = true
		}
		if len(seen) >= 2 {
			scriptHint = "These tools span multiple integrations. Use execute with a script to chain them in a single call — intermediate results stay server-side and never enter the conversation."
		} else if total > 1 {
			scriptHint = "Tip: if your task requires multiple tool calls, use execute with a script to chain them in a single call and reduce token usage."
		}
	}

	shared := extractSharedParameters(page)

	data, err := json.Marshal(response{
		Summary:          summary,
		ScriptHint:       scriptHint,
		SharedParameters: shared,
		Total:            total,
		Offset:           offset,
		Limit:            limit,
		HasMore:          limit > 0 && offset+limit < total,
		Integrations:     s.searchableIntegrationNames(),
		Tools:            page,
	})
	if err != nil {
		slog.Debug("search",
			"query", args.Query,
			"integration", args.Integration,
			"limit", limit,
			"offset", offset,
			"duration", time.Since(start),
			"err", err,
		)
		return errorResult("marshal search response: " + err.Error()), nil
	}

	// Credit this search call with catalog-avoidance savings: every turn a
	// vanilla MCP client would have re-shipped the full catalog; here we only
	// shipped the matching slice. We use the columnarized response size since
	// that is what the LLM actually receives.
	columnarized := columnarizeResult(string(data))
	s.searchMu.RLock()
	catalogBytes := s.catalogBytes
	s.searchMu.RUnlock()
	if s.services.Metrics != nil && catalogBytes > 0 {
		avoided := catalogBytes - int64(len(columnarized))
		s.services.Metrics.RecordCatalogAvoidance(avoided)
	}

	slog.Debug("search",
		"query", args.Query,
		"integration", args.Integration,
		"limit", limit,
		"offset", offset,
		"total", total,
		"returned", len(page),
		"bytes", len(columnarized),
		"duration", time.Since(start),
	)

	return &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{
			&mcpsdk.TextContent{Text: columnarized},
		},
	}, nil
}

// scoredSearch returns tools ranked by TF-IDF + synonym relevance,
// respecting integration filter and ABAC tool globs.
func (s *Server) scoredSearch(query, integration string) []searchToolInfo {
	s.searchMu.RLock()
	allTools := s.allTools
	idf := s.idf
	synMap := s.synMap
	s.searchMu.RUnlock()

	var candidates []toolWithIntegration
	configs := make(map[string]*mcp.IntegrationConfig)
	for _, ti := range allTools {
		if integration != "" && ti.Integration != integration {
			continue
		}
		ic, seen := configs[ti.Integration]
		if !seen {
			ic, _ = s.services.Config.GetIntegration(ti.Integration)
			configs[ti.Integration] = ic
		}
		if ic != nil && !ic.ToolAllowed(mcp.ToolName(ti.Tool.Name)) {
			continue
		}
		candidates = append(candidates, ti)
	}

	scored := scoreTools(query, candidates, idf, synMap)
	all := make([]searchToolInfo, len(scored))
	for i, r := range scored {
		all[i] = toolDefToInfo(r.Integration, r.Tool)
	}
	return all
}

// unrankedSearch returns all tools sorted alphabetically, respecting ABAC globs.
func (s *Server) unrankedSearch(integration string, searchable []searchableIntegration) []searchToolInfo {
	var all []searchToolInfo
	for _, si := range searchable {
		if integration != "" && si.name != integration {
			continue
		}
		ic, _ := s.services.Config.GetIntegration(si.name)
		for _, tool := range si.integration.Tools() {
			if ic != nil && !ic.ToolAllowed(tool.Name) {
				continue
			}
			all = append(all, toolDefToInfo(si.name, tool))
		}
	}
	slices.SortFunc(all, func(a, b searchToolInfo) int {
		if c := cmp.Compare(a.Integration, b.Integration); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return all
}

// extractSharedParameters finds parameters with identical name+description
// across 3+ tools in the page, moves them to a shared map, and removes them
// from per-tool parameters. This deduplicates common params like "owner" and
// "repo" that appear verbatim across dozens of tools in an integration.
func extractSharedParameters(tools []searchToolInfo) map[string]string {
	const minCount = 3

	type paramKey struct{ name, desc string }
	counts := map[paramKey]int{}
	for _, t := range tools {
		for name, desc := range t.Parameters {
			counts[paramKey{name, desc}]++
		}
	}

	// For each param name, collect all descriptions that meet the threshold.
	// A name with multiple qualifying descriptions is ambiguous — skip it.
	candidates := map[string]string{} // name → description
	conflicted := map[string]bool{}
	for pk, count := range counts {
		if count < minCount {
			continue
		}
		if conflicted[pk.name] {
			continue
		}
		if prev, exists := candidates[pk.name]; exists && prev != pk.desc {
			delete(candidates, pk.name)
			conflicted[pk.name] = true
			continue
		}
		candidates[pk.name] = pk.desc
	}

	if len(candidates) == 0 {
		return nil
	}

	for i := range tools {
		for name, desc := range tools[i].Parameters {
			sharedDesc, ok := candidates[name]
			isShared := ok && sharedDesc == desc
			if isShared {
				delete(tools[i].Parameters, name)
			}
		}
	}

	return candidates
}

func (s *Server) handleExecute(ctx context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	start := time.Now()
	var args struct {
		ToolName  mcp.ToolName   `json:"tool_name"`
		Arguments map[string]any `json:"arguments"`
		Script    string         `json:"script"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		slog.Debug("execute", "duration", time.Since(start), "err", err)
		return errorResult("invalid arguments: " + err.Error()), nil
	}

	if args.Script != "" {
		result, err := s.handleScriptExecute(ctx, args.Script)
		logExecute(start, "script", result, err)
		return result, err
	}

	if args.ToolName == "" {
		result := errorResult("either tool_name or script is required")
		logExecute(start, "", result, nil)
		return result, nil
	}
	if args.ToolName == "search" || args.ToolName == "execute" || args.ToolName == "session" || args.ToolName == "history" || args.ToolName == "pin" {
		result := errorResult(fmt.Sprintf(
			"tool %q is a meta-tool — use it directly as an MCP tool call, not through execute",
			args.ToolName))
		logExecute(start, args.ToolName, result, nil)
		return result, nil
	}
	if args.Arguments == nil {
		args.Arguments = map[string]any{}
	}

	sess := s.sessionFor(ctx, req)
	resolveRefs(sess, args.Arguments)
	args.Arguments = sess.MergeDefaults(args.Arguments)

	integration, result, err := s.executeTool(ctx, args.ToolName, args.Arguments)
	if err != nil {
		sess.AddBreadcrumb(args.ToolName, args.Arguments, err.Error(), true)
		_ = s.sessionStore.Save(sess)
		out := errorResult(err.Error())
		logExecute(start, args.ToolName, out, err)
		return out, nil
	}
	var handle string
	if !result.IsError {
		handle = sess.PinResult(args.ToolName, result.Data)
	}
	sess.AddBreadcrumb(args.ToolName, args.Arguments, result.Data, result.IsError)
	_ = s.sessionStore.Save(sess)
	if result.IsError {
		out := &mcpsdk.CallToolResult{
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: result.Data}},
			IsError: true,
		}
		logExecute(start, args.ToolName, out, nil)
		return out, nil
	}
	applyResultProcessing(integration, args.ToolName, compact.ParseViewArgs(args.Arguments), result, s.services.Metrics)
	limit := responseLimitFor(integration, args.ToolName)
	resultSize := toolResultBytes(result)
	if resultSize > limit {
		if s.services.Metrics != nil {
			s.services.Metrics.RecordTruncation()
		}
		out := errorResult(fmt.Sprintf(
			"Response exceeded %dKB (actual: %dKB). Use more specific filters, lower limit/per_page, or fetch individual items.",
			limit/1024,
			resultSize/1024,
		))
		logExecute(start, args.ToolName, out, nil)
		return out, nil
	}
	content := toolResultContent(result)
	if handle != "" {
		content = append(content, &mcpsdk.TextContent{Text: "pinned as " + handle})
	}
	out := &mcpsdk.CallToolResult{Content: content}
	logExecute(start, args.ToolName, out, nil)
	return out, nil
}

func toolResultBytes(result *mcp.ToolResult) int {
	if result == nil {
		return 0
	}
	size := len(result.Data)
	for _, media := range result.Media {
		size += len(media.Data)
	}
	return size
}

func toolResultContent(result *mcp.ToolResult) []mcpsdk.Content {
	content := []mcpsdk.Content{&mcpsdk.TextContent{Text: result.Data}}
	for _, media := range result.Media {
		if strings.HasPrefix(media.MIMEType, "image/") {
			content = append(content, &mcpsdk.ImageContent{Data: media.Data, MIMEType: media.MIMEType})
			continue
		}
		name := media.Name
		if name == "" {
			name = "content"
		}
		content = append(content, &mcpsdk.EmbeddedResource{Resource: &mcpsdk.ResourceContents{
			URI:      (&url.URL{Scheme: "file", Path: "/" + name}).String(),
			MIMEType: media.MIMEType,
			Blob:     media.Data,
		}})
	}
	return content
}

func logExecute(start time.Time, tool mcp.ToolName, result *mcpsdk.CallToolResult, err error) {
	attrs := []any{
		"tool", tool,
		"duration", time.Since(start),
	}
	if err != nil {
		attrs = append(attrs, "err", err, "is_error", true)
	} else if result != nil {
		attrs = append(attrs, "is_error", result.IsError, "bytes", resultBytes(result))
	}
	slog.Debug("execute", attrs...)
}

func resultBytes(result *mcpsdk.CallToolResult) int {
	if result == nil {
		return 0
	}
	n := 0
	for _, c := range result.Content {
		switch content := c.(type) {
		case *mcpsdk.TextContent:
			n += len(content.Text)
		case *mcpsdk.ImageContent:
			n += len(content.Data)
		case *mcpsdk.EmbeddedResource:
			if content.Resource != nil {
				n += len(content.Resource.Blob) + len(content.Resource.Text)
			}
		}
	}
	return n
}

const maxScriptRetries = 10

func (s *Server) handleScriptExecute(ctx context.Context, source string) (*mcpsdk.CallToolResult, error) {
	if s.services.Metrics != nil {
		s.services.Metrics.RecordScript()
	}
	ctx = withRetryBudget(ctx, maxScriptRetries)
	result, err := s.scriptEngine.Run(ctx, source)
	if err != nil {
		return errorResult(err.Error()), nil
	}
	// Record script byte flow regardless of error state: even an errored
	// script may have already issued api.call() invocations whose bytes
	// stayed server-side. The "final" portion is the actual ToolResult.Data
	// the LLM ends up seeing — for scripts returning tabular data,
	// columnarization can cut output 30-50%, so credit the post-columnar
	// size on the happy path.
	if result.IsError {
		if s.services.Metrics != nil {
			s.services.Metrics.RecordScriptSavings(result.IntermediateBytes, result.FinalBytes)
		}
		return &mcpsdk.CallToolResult{
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: result.Data}},
			IsError: true,
		}, nil
	}
	result.Data = columnarizeResult(result.Data)
	if s.services.Metrics != nil {
		s.services.Metrics.RecordScriptSavings(result.IntermediateBytes, int64(len(result.Data)))
	}
	if len(result.Data) > defaultMaxResponseBytes {
		if s.services.Metrics != nil {
			s.services.Metrics.RecordTruncation()
		}
		return errorResult(fmt.Sprintf(
			"Script output exceeded %dKB (actual: %dKB). Return only the fields you need from each api.call() result.",
			defaultMaxResponseBytes/1024,
			len(result.Data)/1024,
		)), nil
	}
	return &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{
			&mcpsdk.TextContent{Text: result.Data},
		},
	}, nil
}

// resultProcessor encapsulates an integration's response processing capabilities.
// Built from an integration via buildResultProcessor; decouples processResult
// from knowledge of which optional interfaces exist.
type resultProcessor struct {
	markdown func(mcp.ToolName, []byte) (mcp.Markdown, bool)
	compact  func(mcp.ToolName) ([]mcp.CompactField, bool)
	maxBytes func(mcp.ToolName) (int, bool)
	views    func(mcp.ToolName) (compact.ViewSet, bool)
}

// buildResultProcessor inspects an integration's optional interfaces once
// and captures them as function fields. The returned processor is safe to
// reuse for the lifetime of the integration (capabilities are static).
func buildResultProcessor(integration mcp.Integration) resultProcessor {
	var rp resultProcessor
	if mr, ok := integration.(mcp.MarkdownIntegration); ok {
		rp.markdown = mr.RenderMarkdown
	}
	if fc, ok := integration.(mcp.FieldCompactionIntegration); ok {
		rp.compact = fc.CompactSpec
	}
	if tm, ok := integration.(mcp.ToolMaxBytesIntegration); ok {
		rp.maxBytes = tm.MaxBytes
	}
	if tv, ok := integration.(compact.ToolViewsIntegration); ok {
		rp.views = tv.Views
	}
	return rp
}

// applyResultProcessing runs the integration's response pipeline on a successful
// tool result, mutating result.Data in place. No-op on IsError or nil integration.
//
// view carries the LLM's view/format selection, parsed at the request boundary
// via compact.ParseViewArgs. Passing a typed compact.ViewArgs (not a raw args
// map) is the structural defense against the "caller forgot to thread args"
// leak: the parameter has no nil — every callsite must parse explicitly, and
// "no selection" is the well-defined zero value (which means "use defaults").
func applyResultProcessing(integration mcp.Integration, toolName mcp.ToolName, view compact.ViewArgs, result *mcp.ToolResult, metrics *mcp.Metrics) {
	if integration == nil || result == nil || result.IsError {
		return
	}
	rp := buildResultProcessor(integration)
	result.Data = processResult(rp, toolName, view, result.Data, metrics)
}

// processResult applies markdown rendering, compaction, and columnarization.
// Markdown rendering takes priority — if the processor has a markdown function
// and it returns rendered content for this tool, compaction and columnarization
// are skipped. Otherwise, parses JSON once, applies compact specs (if any),
// columnarizes arrays, and serializes once.
//
// If the tool declares multi-view config (rp.views returns a ViewSet), the
// pipeline dispatches via processViewsResult instead — view.View and
// view.Format select the projection and renderer.
func processResult(rp resultProcessor, toolName mcp.ToolName, view compact.ViewArgs, data string, metrics *mcp.Metrics) string {
	trimmed := strings.TrimLeft(data, " \t\n\r")
	if len(trimmed) == 0 || (trimmed[0] != '[' && trimmed[0] != '{') {
		return data
	}

	// Multi-view path takes priority when declared.
	if rp.views != nil {
		if viewSet, ok := rp.views(toolName); ok {
			return processViewsResult(viewSet, toolName, view, data, metrics)
		}
	}

	// Try markdown rendering first — replaces JSON compaction entirely.
	if rp.markdown != nil {
		if md, rendered := rp.markdown(toolName, []byte(data)); rendered {
			if metrics != nil {
				metrics.RecordMarkdownRender(toolName, len(data), len(md))
			}
			return string(md)
		}
	}

	originalLen := len(data)

	parsed, err := mcp.ParseJSONValue([]byte(data))
	if err != nil {
		slog.Warn("processResult: unmarshal failed", "tool", toolName, "err", err)
		return data
	}

	var fields []mcp.CompactField
	if rp.compact != nil {
		fields, _ = rp.compact(toolName)
	}
	result, err := mcp.EncodeJSONValue(parsed, mcp.JSONOptions{Fields: fields, Columnar: true})
	if err != nil {
		slog.Warn("processResult: marshal failed", "tool", toolName, "err", err)
		return data
	}

	if slog.Default().Handler().Enabled(context.Background(), slog.LevelDebug) {
		savings := 0
		if originalLen > 0 {
			savings = 100 - 100*len(result)/originalLen
		}
		slog.Debug("processResult: applied",
			"tool", toolName,
			"before_bytes", originalLen,
			"after_bytes", len(result),
			"savings_pct", savings,
		)
	}

	if metrics != nil && len(result) < originalLen {
		metrics.RecordCompaction(toolName, originalLen, len(result))
	}

	if rp.maxBytes != nil {
		if limit, ok := rp.maxBytes(toolName); ok && limit > 0 && len(result) > limit {
			return tooLargeEnvelope(toolName, len(result), limit)
		}
	}

	return string(result)
}

// processViewsResult handles the multi-view dispatch path. The tool's
// ViewSet was resolved at load time; here we parse the LLM's selection
// from args, apply the chosen view's spec, render in the chosen format,
// and enforce the per-view max_bytes cap.
//
// Unsupported (view, format) combos return a structured error envelope
// rather than silently falling back — the YAML is the contract, what's
// not declared is not available.
func processViewsResult(viewSet compact.ViewSet, toolName mcp.ToolName, view compact.ViewArgs, data string, metrics *mcp.Metrics) string {
	// Parse errors from the boundary surface here as a view envelope. The
	// parse boundary (compact.ParseViewArgs) catches type errors like
	// view=123; ViewSet-relative validation (unknown view, undeclared format)
	// happens in resolveSelection below.
	if err := view.Err(); err != nil {
		return viewErrorEnvelope(toolName, err)
	}

	selection, err := resolveSelection(view, viewSet)
	if err != nil {
		return viewErrorEnvelope(toolName, err)
	}

	renderer := viewSet.Renderers[selection.View][selection.Format]
	if renderer == nil {
		// Loader validated this combo at parse, so a miss here is a bug.
		return viewErrorEnvelope(toolName, fmt.Errorf("internal: no renderer for (view=%s, format=%s)", selection.View, selection.Format))
	}

	originalLen := len(data)

	parsed, err := mcp.ParseJSONValue([]byte(data))
	if err != nil {
		slog.Warn("processViewsResult: unmarshal failed", "tool", toolName, "err", err)
		return data
	}

	parsedView := viewSet.Views[selection.View]
	if len(parsedView.Spec) > 0 {
		parsed = mcp.CompactValue(parsed, parsedView.Spec)
	}

	out, err := renderer(parsed)
	if err != nil {
		slog.Warn("processViewsResult: render failed", "tool", toolName, "view", selection.View, "format", selection.Format, "err", err)
		return viewErrorEnvelope(toolName, fmt.Errorf("render failed: %w", err))
	}

	out = appendMoreHint(out, viewSet, selection)

	if parsedView.MaxBytes > 0 && len(out) > parsedView.MaxBytes {
		return tooLargeEnvelope(toolName, len(out), parsedView.MaxBytes)
	}

	// Match the flat path's contract: only record when output actually shrank.
	// appendMoreHint can grow the response past input; recording every call
	// would feed negative savings into compaction-rate monitoring.
	if metrics != nil && len(out) < originalLen {
		metrics.RecordCompaction(toolName, originalLen, len(out))
	}

	return string(out)
}

// resolveSelection takes the typed-but-unvalidated ViewArgs from the request
// boundary and fills in defaults from the ViewSet, then validates the result
// against the registered renderers. Empty View/Format fields fall back to
// viewSet.Default. Unknown view names or undeclared formats produce an error
// that the caller wraps in a viewErrorEnvelope.
//
// This is the second half of the old parseViewSelection — type-parsing now
// happens at the request boundary in compact.ParseViewArgs, leaving this
// function to do only ViewSet-relative resolution.
func resolveSelection(view compact.ViewArgs, viewSet compact.ViewSet) (compact.ViewSelection, error) {
	selection := viewSet.Default
	if view.View != "" {
		if _, exists := viewSet.Views[view.View]; !exists {
			return selection, fmt.Errorf("unknown view %q (available: %s)", view.View, listViewNames(viewSet))
		}
		selection.View = view.View
	}
	if view.Format != "" {
		selection.Format = view.Format
	}
	if _, ok := viewSet.Renderers[selection.View][selection.Format]; !ok {
		return selection, fmt.Errorf("view %q does not declare format %q (available formats: %s)",
			selection.View, selection.Format, listFormats(viewSet, selection.View))
	}
	return selection, nil
}

// Map iteration order in Go is non-deterministic. Sort the output so error
// messages are stable across runs — anything else flakes tests that match
// against the message string.
func listViewNames(vs compact.ViewSet) string {
	names := make([]string, 0, len(vs.Views))
	for v := range vs.Views {
		names = append(names, string(v))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func listFormats(vs compact.ViewSet, view compact.ViewName) string {
	formats := make([]string, 0)
	for f := range vs.Renderers[view] {
		formats = append(formats, string(f))
	}
	sort.Strings(formats)
	return strings.Join(formats, ", ")
}

// appendMoreHint adds a `_more` envelope listing alternate views the LLM
// could ask for. The hint teaches by response, not by tool description:
// the LLM learns the affordance from the bytes it just received.
//
// JSON-only for v1. Markdown responses are returned unchanged — appending
// a JSON `_more` envelope to markdown would pollute the format. A markdown
// footer hint is a future addition; for now the markdown response is what
// the LLM asked for, no metadata.
//
// Object root: `_more` is added at root as a sibling key.
// Array root: wrapped into `{"data": [...], "_more": {...}}`. This shape
// change for array-returning tools is the cost of discoverability.
// No alternates available: returns out unchanged (no envelope).
func appendMoreHint(out []byte, viewSet compact.ViewSet, selection compact.ViewSelection) []byte {
	if selection.Format != compact.FormatJSON {
		return out
	}

	alternates := make(map[string]string, len(viewSet.Views))
	for vn, vc := range viewSet.Views {
		if vn == selection.View {
			continue
		}
		alternates[string(vn)] = vc.Hint
	}
	if len(alternates) == 0 {
		return out
	}

	more, err := json.Marshal(alternateViewHints{Views: alternates})
	if err != nil {
		return out
	}
	return addViewHint(out, more)
}

func addViewHint(out, more json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(out)
	invalid := len(trimmed) == 0 || !json.Valid(out)
	if invalid {
		return out
	}
	if trimmed[0] == '[' {
		result, err := json.Marshal(struct {
			More json.RawMessage `json:"_more"`
			Data json.RawMessage `json:"data"`
		}{More: more, Data: out})
		if err != nil {
			return out
		}
		return result
	}
	return addObjectViewHint(out, more)
}

func addObjectViewHint(out, more json.RawMessage) []byte {
	var object map[string]json.RawMessage
	err := json.Unmarshal(out, &object)
	invalid := err != nil || object == nil
	if invalid {
		return out
	}
	object["_more"] = more
	result, err := json.Marshal(object)
	if err != nil {
		slog.Warn("appendMoreHint: marshal failed; returning unaugmented", "err", err)
		return out
	}
	return result
}

// viewErrorEnvelope structures a view-dispatch failure as JSON the LLM
// can read and recover from. Distinct from response_too_large; this
// signals contract mismatch (bad view/format), not size overrun.
func viewErrorEnvelope(toolName mcp.ToolName, err error) string {
	envelope := viewErrorResponse{
		Error:   "view_dispatch_failed",
		Tool:    toolName,
		Message: err.Error(),
	}
	out, mErr := json.Marshal(envelope)
	if mErr != nil {
		slog.Error("viewErrorEnvelope: marshal failed", "tool", toolName, "err", mErr)
		return fmt.Sprintf(`{"error":"view_dispatch_failed","tool":%q,"message":%q}`, toolName, err.Error())
	}
	return string(out)
}

// tooLargeEnvelope returns a structured JSON error replacing an oversized response.
// LLM-observable; preserves parseability where a raw truncation would corrupt JSON.
func tooLargeEnvelope(toolName mcp.ToolName, size, limit int) string {
	slog.Warn("processResult: response exceeded per-tool max_bytes",
		"tool", toolName, "size", size, "limit", limit)
	envelope := responseTooLarge{
		Error: "response_too_large",
		Tool:  toolName,
		Size:  size,
		Limit: limit,
		Hint:  "narrow your query (e.g., add a filter, reduce page size, or request fewer fields)",
	}
	out, err := json.Marshal(envelope)
	if err != nil {
		// Should be impossible given the static shape; preserve current data on the off-chance.
		slog.Error("processResult: envelope marshal failed", "tool", toolName, "err", err)
		return fmt.Sprintf(`{"error":"response_too_large","tool":%q,"size":%d,"limit":%d}`, toolName, size, limit)
	}
	return string(out)
}

// columnarizeResult applies columnar formatting only (no compaction).
// Used by script and search paths where per-tool compaction doesn't apply.
func columnarizeResult(data string) string {
	trimmed := strings.TrimLeft(data, " \t\n\r")
	if len(trimmed) == 0 || (trimmed[0] != '[' && trimmed[0] != '{') {
		return data
	}
	parsed, err := mcp.ParseJSONValue([]byte(data))
	if err != nil {
		slog.Warn("columnarizeResult: unmarshal failed", "err", err)
		return data
	}
	result, err := mcp.EncodeJSONValue(parsed, mcp.JSONOptions{Columnar: true})
	if err != nil {
		slog.Warn("columnarizeResult: marshal failed", "err", err)
		return data
	}
	return string(result)
}

const maxRetries = 3

// computeBackoff returns a jittered backoff duration for the given retry attempt.
// Uses equal jitter: half the exponential base plus a random value in [0, half].
// This guarantees a minimum wait while decorrelating concurrent retries.
func (s *Server) computeBackoff(attempt int) time.Duration {
	base := s.retryBackoff << attempt
	half := base / 2
	return half + time.Duration(rand.Int64N(int64(half)+1)) // #nosec G404 -- jitter, not security
}

// getBreaker returns the circuit breaker for the given integration, creating one if needed.
func (s *Server) getBreaker(integrationName string) *breaker {
	if b, ok := s.breakers[integrationName]; ok {
		return b
	}
	b := newBreaker(s.breakerThreshold, s.breakerCooldown)
	s.breakers[integrationName] = b
	return b
}

// executeTool finds and runs a single tool by name. Used by both direct
// execute and as the bridge for the script engine's api.call().
// Returns the owning integration alongside the result so callers can
// apply post-processing (e.g. compaction) without a redundant findTool call.
// Retries automatically on RetryableError (5xx, 429) with exponential backoff.
// Respects per-integration circuit breakers to avoid hammering down services.
func (s *Server) executeTool(ctx context.Context, toolName mcp.ToolName, args map[string]any) (mcp.Integration, *mcp.ToolResult, error) {
	integration, toolDef, err := s.findTool(toolName)
	if err != nil {
		return nil, &mcp.ToolResult{
			Data:    err.Error(),
			IsError: true,
		}, nil
	}

	if err := validateArgs(toolDef, args, reservedArgsFor(integration, toolName)); err != nil {
		return nil, &mcp.ToolResult{Data: err.Error(), IsError: true}, nil
	}

	cb := s.getBreaker(integration.Name())
	if !cb.allow() {
		if s.services.Metrics != nil {
			s.services.Metrics.RecordCircuitBreak(mcp.IntegrationName(integration.Name()))
		}
		return nil, &mcp.ToolResult{
			Data: fmt.Sprintf(
				"integration %q temporarily unavailable (circuit breaker open, try again in ~%ds). Other integrations still work.",
				integration.Name(), int(s.breakerCooldown.Seconds()),
			),
			IsError: true,
		}, nil
	}

	var lastErr error
	retries := 0
	var callDuration time.Duration
	for attempt := range maxRetries {
		callStart := time.Now()
		result, err := integration.Execute(ctx, toolName, args)
		callDuration += time.Since(callStart)
		if err == nil {
			cb.recordSuccess()
			if s.services.Metrics != nil {
				s.services.Metrics.RecordExecution(mcp.IntegrationName(integration.Name()), toolName, callDuration, false, retries)
			}
			return integration, result, nil
		}

		if !mcp.IsRetryable(err) {
			if s.services.Metrics != nil {
				s.services.Metrics.RecordExecution(mcp.IntegrationName(integration.Name()), toolName, callDuration, true, retries)
			}
			return nil, result, err
		}
		lastErr = err
		if attempt >= maxRetries-1 {
			break
		}
		if !consumeRetry(ctx) {
			break // script retry budget exhausted
		}
		retries++
		backoff := s.computeBackoff(attempt)
		// Prefer server-suggested Retry-After over computed backoff.
		var re *mcp.RetryableError
		if errors.As(err, &re) && re.RetryAfter > 0 {
			backoff = re.RetryAfter
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(backoff):
		}
	}

	// All retries exhausted — record one failure per call (not per attempt).
	cb.recordFailure()
	if s.services.Metrics != nil {
		s.services.Metrics.RecordExecution(mcp.IntegrationName(integration.Name()), toolName, callDuration, true, retries)
	}
	return nil, &mcp.ToolResult{Data: lastErr.Error(), IsError: true}, nil
}

// findTool returns the integration and tool definition that owns toolName.
// Respects ABAC tool glob restrictions. Returns a descriptive error when
// the tool exists but its integration is not configured.
func (s *Server) findTool(toolName mcp.ToolName) (mcp.Integration, mcp.ToolDefinition, error) {
	for _, name := range s.services.Config.EnabledIntegrations() {
		integration, ok := s.services.Registry.Get(name)
		if !ok {
			continue
		}
		ic, _ := s.services.Config.GetIntegration(name)
		for _, tool := range integration.Tools() {
			if tool.Name == toolName {
				if ic != nil && !ic.ToolAllowed(tool.Name) {
					continue
				}
				return integration, tool, nil
			}
		}
	}

	// When discoverAll is active, check if the tool exists in an unconfigured
	// integration. This gives LLMs an actionable "not configured" error instead
	// of a generic "not found" that triggers a retry loop.
	if s.discoverAll {
		for _, integration := range s.services.Registry.All() {
			for _, tool := range integration.Tools() {
				if tool.Name == toolName {
					return nil, mcp.ToolDefinition{}, fmt.Errorf(
						"tool %q exists but integration %q is not configured. Configure it via the web UI or config file",
						toolName, integration.Name())
				}
			}
		}
	}

	return nil, mcp.ToolDefinition{}, fmt.Errorf(
		"tool %q not found. Use the search tool to discover available tools", toolName)
}

// reservedArgsFor returns the argument names that bypass the tool's
// declared schema for this (integration, tool) pair. View-aware tools
// reserve "view" and "format" so they reach parseViewSelection instead
// of failing the validator as unknown parameters. Returns nil unless the
// integration both implements compact.ToolViewsIntegration and reports a
// ViewSet for the named tool — non-view tools that receive a stray view
// arg still get a clear "unknown parameter" error.
func reservedArgsFor(integration mcp.Integration, toolName mcp.ToolName) []string {
	vi, ok := integration.(compact.ToolViewsIntegration)
	if !ok {
		return nil
	}
	if _, hasViews := vi.Views(toolName); !hasViews {
		return nil
	}
	return compact.ReservedArgs()
}

// validateArgs checks that all required parameters are present and all provided
// parameters are declared in the tool's schema. Returns a descriptive error
// naming the offending parameter and suggesting corrections for typos.
//
// allowedExtras names additional argument keys that are valid for this tool
// even though they aren't declared in tool.Parameters. View-aware tools pass
// compact.ReservedArgs() via reservedArgsFor so view/format reach
// parseViewSelection instead of failing as unknown parameters.
func validateArgs(tool mcp.ToolDefinition, args map[string]any, allowedExtras []string) error {
	for _, req := range tool.Required {
		if _, ok := args[req]; !ok {
			return fmt.Errorf("missing required parameter %q for tool %q. Required: %v", req, tool.Name, tool.Required)
		}
	}
	if len(tool.Parameters) == 0 {
		return nil // no schema declared — skip unknown-param check
	}
	extras := make(map[string]struct{}, len(allowedExtras))
	for _, k := range allowedExtras {
		extras[k] = struct{}{}
	}
	for key := range args {
		if _, ok := tool.Parameters[key]; ok {
			continue
		}
		if _, ok := extras[key]; ok {
			continue
		}
		return unknownParamError(key, tool)
	}
	return nil
}

func unknownParamError(key string, tool mcp.ToolDefinition) error {
	valid := paramNames(tool.Parameters)
	suggestion := closestParam(key, tool.Parameters)
	if suggestion != "" {
		return fmt.Errorf("unknown parameter %q for tool %q, did you mean %q? Valid parameters: %v",
			key, tool.Name, suggestion, valid)
	}
	return fmt.Errorf("unknown parameter %q for tool %q. Valid parameters: %v",
		key, tool.Name, valid)
}

// closestParam returns the parameter name closest to key by edit distance,
// or empty string if no parameter is within a reasonable threshold.
func closestParam(key string, params map[string]string) string {
	best := ""
	bestDist := len(key)/2 + 1 // threshold: half the key length
	for name := range params {
		d := editDistance(key, name)
		if d < bestDist {
			bestDist = d
			best = name
		}
	}
	return best
}

// editDistance computes the Levenshtein distance between two strings.
func editDistance(a, b string) int {
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr := make([]int, lb+1)
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(curr[j-1]+1, min(prev[j]+1, prev[j-1]+cost))
		}
		prev = curr
	}
	return prev[lb]
}

// paramNames returns sorted parameter names for error messages.
func paramNames(params map[string]string) []string {
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// toolExecutor bridges the script.Executor interface to the server's tool dispatch.
type toolExecutor struct {
	server *Server
}

// checkMetaTool rejects meta-tools from script calls.
func (te *toolExecutor) checkMetaTool(toolName mcp.ToolName) *mcp.ToolResult {
	if toolName == "search" || toolName == "execute" || toolName == "session" || toolName == "history" || toolName == "pin" {
		return &mcp.ToolResult{
			Data: fmt.Sprintf(
				"tool %q is a meta-tool and cannot be called from scripts. "+
					"Use the search MCP tool before writing a script to discover tool names.",
				toolName),
			IsError: true,
		}
	}
	return nil
}

func (te *toolExecutor) Execute(ctx context.Context, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	if r := te.checkMetaTool(toolName); r != nil {
		return r, nil
	}
	// Integration is discarded: script-path calls intentionally skip per-tool
	// compaction so scripts can access all fields by name before projecting.
	_, result, err := te.server.executeTool(ctx, toolName, args)
	return result, err
}

// ExecuteRendered applies the same markdown/compaction/columnarization pipeline
// as the execute meta-tool, returning LLM-readable output. Used by api.callRendered().
func (te *toolExecutor) ExecuteRendered(ctx context.Context, toolName mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	if r := te.checkMetaTool(toolName); r != nil {
		return r, nil
	}
	integration, result, err := te.server.executeTool(ctx, toolName, args)
	if err != nil {
		return nil, err
	}
	applyResultProcessing(integration, toolName, compact.ParseViewArgs(args), result, te.server.services.Metrics)
	return result, nil
}

// Handler returns an http.Handler that serves MCP over streamable HTTP transport
// in the SDK's stateful compatibility mode. Production HTTP must use
// [Server.StatelessHandler] via [BuildHTTPMux] so modern 2026-07-28 clients
// can discover and call tools without an MCP transport session.
//
// App session ids (pin/context/history) are resolved via X-Switchboard-Session-Id
// when present; see AppSessionMiddleware and resolveAppSessionID.
func (s *Server) Handler() http.Handler {
	return AppSessionMiddleware(mcpsdk.NewStreamableHTTPHandler(
		func(r *http.Request) *mcpsdk.Server {
			return s.mcpServer
		},
		&mcpsdk.StreamableHTTPOptions{
			Logger: slog.Default(),
		},
	))
}

// StatelessHandler returns an http.Handler that serves MCP over streamable HTTP
// transport in stateless mode. Transport-level session state is not retained
// across calls, so it is safe behind a load balancer without session affinity.
//
// Switchboard app sessions (pin/context/history) are still keyed by
// X-Switchboard-Session-Id (or legacy Mcp-Session-Id). Pair with a shared
// SessionStore in multi-replica deployments; the default in-memory store is
// process-local.
func (s *Server) StatelessHandler() http.Handler {
	return AppSessionMiddleware(mcpsdk.NewStreamableHTTPHandler(
		func(r *http.Request) *mcpsdk.Server {
			return s.mcpServer
		},
		&mcpsdk.StreamableHTTPOptions{
			Stateless:    true,
			JSONResponse: true,
			Logger:       slog.Default(),
		},
	))
}

// RunStdio starts the MCP server over stdio transport.
func (s *Server) RunStdio(ctx context.Context) error {
	return s.mcpServer.Run(ctx, &mcpsdk.StdioTransport{})
}

func matches(tool mcp.ToolDefinition, integrationName, query string) bool {
	searchable := strings.ToLower(string(tool.Name) + " " + tool.Description + " " + integrationName)
	for _, word := range strings.Fields(query) {
		if !strings.Contains(searchable, word) {
			return false
		}
	}
	return true
}

func errorResult(text string) *mcpsdk.CallToolResult {
	return &mcpsdk.CallToolResult{
		Content: []mcpsdk.Content{
			&mcpsdk.TextContent{Text: text},
		},
		IsError: true,
	}
}

func objectSchema(properties map[string]any, required []string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

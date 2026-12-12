# Architecture

## Project Structure

```
mcp.go                       Domain types + port interfaces (the hexagonal core)
compact.go                   Field compaction engine — CompactAny/CompactJSON, ColumnarizeAny/ColumnarizeJSON, ParseCompactSpecs
cmd/server/main.go           Composition root — wires adapters into Services, starts server + daemon subcommand
diagram/                     display_mermaid domain: validate + render Mermaid in headless Chromium (bundled mermaid.js),
                             PNG history store with retention, host light/dark detection, default-app opener
awmgrpc/                     Native AWM gRPC (loopback h2c + optional UDS, health, typed services)
rust/switchboard-awm/        Consumable tonic client crate for switchboard.awm.v1
server/server.go             MCP server — exposes search/execute tools, routes to integrations, applies field compaction
config/config.go             ConfigService adapter — JSON file at ~/.config/switchboard/config.json
registry/registry.go         Registry adapter — thread-safe integration lookup
daemon/
  daemon.go                  Daemon management — PID file, health checks, process control, status
  launchd.go                 macOS launchd plist generation + launchctl commands
  systemd.go                 Linux systemd user unit generation + systemctl commands
  fallback.go                Platform dispatch + pure Go process detach fallback
  proc_unix.go               Unix-specific SysProcAttr (Setsid)
  proc_windows.go            Windows-specific SysProcAttr (CREATE_NO_WINDOW)
integrations/
  github/
    github.go                GitHub integration adapter (core, dispatch, helpers, FieldCompactionIntegration)
    compact.yaml             Field compaction specs (~45 list/search tools)
    tools.go                 GitHub tool definitions (~100 tools)
    repos.go                 Repos, releases, deploy keys, webhooks, rate limit handlers
    issues.go                Issues, comments, labels, milestones handlers
    pulls.go                 Pull requests, reviews, merge handlers
    git.go                   Low-level git (commits, refs, trees, tags) handlers
    users_orgs.go            Users, followers, orgs, teams handlers
    actions.go               Actions workflows, runs, jobs, secrets, checks handlers
    search.go                Search (code, issues, users, commits) handlers
    extras.go                Gists, activity, code/secret/dependabot scanning, copilot handlers
    oauth.go                 GitHub Device Flow OAuth (device code grant, polling, token exchange)
  forgejo/                   Forgejo typed SDK adapter — repositories, issues, pull requests, and Forgejo 16+ Actions runs/jobs/logs
  datadog/
    datadog.go               Datadog integration adapter (core, dispatch, SDK client, helpers)
    tools.go                 Datadog tool definitions (~60 tools)
    logs.go                  Logs search and aggregation handlers
    metrics.go               Metrics query, search, metadata handlers
    monitors.go              Monitors CRUD, search, mute handlers
    dashboards.go            Dashboards list, get, create, delete handlers
    events.go                Events list, search, get, create handlers
    extras.go                Hosts, tags, SLOs, downtimes, incidents, synthetics,
                             notebooks, users, spans, software catalog, IP ranges handlers
  linear/
    linear.go                Linear integration adapter (core, dispatch, GraphQL helpers)
    tools.go                 Linear tool definitions (~60 tools)
    issues.go                Issues, comments, relations, labels, attachments handlers
    projects.go              Projects, project updates, milestones handlers
    teams.go                 Teams and users handlers
    extras.go                Cycles, labels, workflow states, documents, initiatives,
                             favorites, webhooks, notifications, templates, org,
                             custom views, rate limit handlers
    oauth.go                 Linear OAuth (PKCE authorization code flow, token exchange)
  sentry/
    sentry.go                Sentry integration adapter (core, dispatch, HTTP helpers)
    tools.go                 Sentry tool definitions (~55 tools)
    organizations.go         Organizations, members, teams, repos handlers
    issues.go                Projects, issues, events, tags, stats handlers
    releases.go              Releases, deploys, commits, files handlers
    extras.go                Alerts, monitors (cron), discover, replays handlers
    oauth.go                 Sentry Device Flow OAuth (device code grant, polling)
  slack/
    slack.go                 Slack integration adapter (core, dispatch, cookie transport, mutex-protected client)
    tokens.go                Token store (persistence, Chrome disk-read extraction via LevelDB+SQLite+AES, background refresh)
    tools.go                 Slack tool definitions (~42 tools)
    conversations.go         Channels, DMs, history, threads handlers
    messages.go              Send, update, delete, search, reactions, pins handlers
    users.go                 Users, user groups, presence handlers
    extras.go                Files, bookmarks, reminders, emoji, team info, auth handlers
    extract.go               Exported helpers for web UI token extraction (Chrome, manual, snippet)
    oauth.go                 Slack OAuth v2 (authorization code flow, callback handling)
    refresh.go               Cookie-based token refresh (fetches fresh xoxc via xoxd cookie HTTP request)
  figma/
    figma.go                 Official hosted Figma MCP proxy filtered to FigJam planning tools
    figma_test.go            FigJam tool filtering, skill injection, and routing tests
  metabase/
    metabase.go              Metabase adapter: Sign in with Metabase (built-in MCP server over OAuth, tools from the server) or API key mode
    client.go                API key mode REST client and dispatch
    instance.go              Metabase URL normalization and sign-in target
    probe.go                 MCP endpoint probe mapping disabled servers and non-Metabase answers to clear errors
    tools.go                 API key mode tool definitions (23 tools)
    databases.go             Database, table, field metadata handlers
    queries.go               Native SQL query execution, card CRUD handlers
    dashboards.go            Dashboard CRUD, add-card-to-dashboard handlers
    collections.go           Collection CRUD, search handlers
  obsidian/
    obsidian.go              Obsidian Local REST API adapter (core, dispatch, HTTP + TLS helpers)
    tools.go                 Obsidian tool definitions (13 tools: vault files, notes, search, tags, commands)
    handlers.go              Note read/write/patch, search, query, tag, and command handlers
    markdown.go              Note markdown rendering (read_note, get_active_note)
    compact.yaml             Field compaction specs (read tools)
  grist/
    grist.go                 Grist spreadsheet adapter (core, dispatch, HTTP helpers)
    compact.yaml             Field compaction specs (read tools)
    tools.go                 Grist tool definitions (~30 tools)
    handlers.go              Orgs, workspaces, docs, tables, columns, records, SQL, webhooks, attachments
  onepassword/
    onepassword.go           1Password adapter (core, store port over the 1Password Go SDK, desktop app or service account sign-in, Close, FieldCompactionIntegration)
    desktop_cgo.go           Whether this build can sign in through the 1Password desktop app (cgo or Windows)
    identities.go            Named identities (several 1Password accounts), identity_id routing, the one-desktop-identity limit
    compact.yaml             Field compaction specs (read tools)
    tools.go                 1Password tool definitions and dispatch maps (9 tools)
    handlers.go              Vaults, item list/get/create/update/archive/delete with redaction, secret references
  grafana/
    grafana.go               Grafana integration adapter (core, HTTP error handling, FieldCompactionIntegration)
    compact.yaml             Field compaction specs (read tools)
    tools.go                 Grafana tool definitions and dispatch map (7 tools)
    handlers.go              Dashboards (search, get, save/import), folders, data sources, queries, health
  groupme/
    groupme.go               GroupMe integration adapter (core, HTTP envelope handling, FieldCompactionIntegration)
    compact.yaml             Field compaction specs (read tools)
    tools.go                 GroupMe tool definitions and dispatch map (10 tools)
    handlers.go              Account, groups, group messages, chats, direct messages, bots
  discord/
    discord.go               Discord bot integration adapter (core, HTTP helpers, FieldCompactionIntegration)
    compact.yaml             Field compaction specs (read tools)
    tools.go                 Discord tool definitions and dispatch map (7 tools)
    handlers.go              Bot user, guilds, channels, messages, users, channel and direct message sends
  mobbin/
    mobbin.go                Mobbin hosted MCP proxy (static catalog, remotemcp OAuth)
    tools.go                 Mobbin tool definitions (8 tools)
  render/
    render.go                Render hosted MCP proxy (API-key bearer, default workspace, cursor pages, health via list_workspaces)
    tools.go                 Render tool definitions and dispatch map to upstream names (48 tools)
    compact.yaml             Compaction specs for services, deploys, events, logs, Postgres, Key Value, Blueprints
  higgsfield/
    higgsfield.go            Higgsfield hosted MCP proxy (curated static allowlist, remotemcp OAuth)
  panther/
    panther.go               Panther adapter: Remote MCP proxy (per-instance api. origin, OAuth renewal, tools from the server) or API token mode
    instance.go              Instance URL resolution (Console or API URL to REST, GraphQL, and Remote MCP endpoints)
    client.go                API token mode: REST and GraphQL client (X-API-Key, no redirects, retryable 429/5xx)
    tools.go                 Native tool specs, generic REST list/get builders, dispatch map
    alerts.go detections.go  Alerts, comments, status and assignee; rules, policies, correlation rules, enable/disable
    datalake.go platform.go  Data lake SQL with polling; log sources, schemas, data models, globals, queries, users, roles, metrics
    compact.yaml             Compaction specs for native read tools (API token mode only)
  ashby/
    ashby.go                 Ashby adapter: hosted MCP proxy (/mcp/v1, OAuth renewal, upstream schema merge) or API key mode
    tools.go                 Reviewed hosted MCP tool allowlist with access classes
    native.go                API key mode: REST client (Basic auth, envelope errors), declarative endpoint/argument mapping
    native_*.go              Native tools by domain (jobs, candidates, applications, interviews, hiring, org, offers)
    compact.yaml             Compaction specs for native read tools (API key mode only)
    tools.go                 Tool definitions and dispatch map (exposed name → upstream tool)
    compact.yaml             Compaction specs for verified response shapes
  notion/
    notion.go                Notion v3 integration adapter (core, dispatch, HTTP helpers)
    tools.go                 Notion tool definitions (~24 tools)
    compact.yaml             Field compaction specs (13 read tools)
    data_sources.go          Database create, data sources read/update/query/templates handlers
    pages.go                 Pages CRUD, move, property + convenience (getPageContent, createPageWithContent) handlers
    blocks.go                Blocks CRUD, children list/append handlers
    search.go                Search handler (normalized results + recordMap merge)
    users.go                 Users list, retrieve, get-self handlers
    comments.go              Comments create, retrieve handlers
    recordmap.go             recordMap extraction helpers (extractRecord, extractAllRecords)
    transaction.go           submitTransaction builder helpers (buildOp, buildTransaction)
    hosted.go                Hosted Notion MCP backend for Sign in with Notion (dynamic tools, remotemcp OAuth)
    hosted_test.go           Hosted MCP protocol, credential precedence, and dynamic routing tests
  aws/
    aws.go                   AWS integration adapter (core, dispatch, typed SDK clients, helpers)
    tools.go                 AWS tool definitions (~65 tools)
    sts.go                   STS caller identity handler
    s3.go                    S3 buckets, objects CRUD, copy, head handlers
    ec2.go                   EC2 instances, security groups, VPCs, subnets, volumes, addresses handlers
    lambda.go                Lambda functions, invoke, event source mappings handlers
    iam.go                   IAM users, roles, policies, groups, attached policies handlers
    cloudwatch.go            CloudWatch metrics, metric data, alarms, statistics handlers
    ecs.go                   ECS clusters, services, tasks, task definitions handlers
    sns.go                   SNS topics, subscriptions, publish handlers
    sqs.go                   SQS queues, messages, send/receive/delete handlers
    dynamodb.go              DynamoDB tables, items CRUD, query, scan handlers
    cloudformation.go        CloudFormation stacks, resources, templates, events handlers
  posthog/
    posthog.go               PostHog integration adapter (core, dispatch, HTTP helpers)
    tools.go                 PostHog tool definitions (~50 tools)
    projects.go              Projects CRUD handlers
    feature_flags.go         Feature flags CRUD, activity handlers
    cohorts.go               Cohorts CRUD, persons-in-cohort handlers
    insights.go              Insights (trends, funnels) CRUD handlers
    persons.go               Persons, groups, property management handlers
    extras.go                Annotations, dashboards, actions, events, experiments, surveys handlers
  microsoft365/
    microsoft365.go          Microsoft 365 Graph adapter (core, dispatch, OAuth refresh)
    compact.yaml             Field compaction specs (~20 read tools)
    tools.go                 Microsoft 365 tool definitions (~35 tools)
    mail.go                  Outlook mail list/get/send/draft/reply handlers
    calendar.go              Outlook calendar and event handlers
    files.go                 OneDrive/SharePoint drive item handlers
    teams.go                 Teams, channels, chats, and messages handlers
    todo.go                  Microsoft To Do list and task handlers
    users.go                 Signed-in user, directory users, people search
    oauth.go                 Azure AD / Entra ID OAuth2 PKCE
    markdown.go              Outlook message markdown rendering
  postgres/
    postgres.go              PostgreSQL integration adapter (core, dispatch, sql.DB helpers)
    tools.go                 PostgreSQL tool definitions (~25 tools)
    databases.go             Schema discovery, table/column/index/constraint/view/function/trigger/enum handlers
    queries.go               Query execution, EXPLAIN, SELECT builder, read-only transaction wrappers
    management.go            Database info, size, stats, roles, grants, extensions, connections, locks handlers
  clickhouse/
    clickhouse.go            ClickHouse integration adapter (core, dispatch, native driver helpers)
    tools.go                 ClickHouse tool definitions (~20 tools)
    queries.go               SQL query execution, EXPLAIN handlers
    databases.go             Database, table, column metadata handlers
    extras.go                System info, processes, merges, replicas, disk usage,
                             parts, dictionaries, users, roles, query log handlers
  pganalyze/
    pganalyze.go             pganalyze integration adapter (core, dispatch, GraphQL helpers)
    compact.yaml             Field compaction specs
    tools.go                 pganalyze tool definitions (~3 tools)
    servers.go               Server listing handler
    issues.go                Issue listing handler
    queries.go               Query statistics handler
  rwx/
    rwx.go                   RWX integration adapter (core, dispatch, HTTP helpers, proxy client)
    tools.go                 RWX tool definitions (~11 tools + dynamic proxy tools)
    runs.go                  CI run listing and detail handlers
    logs.go                  Run log retrieval and caching handlers
    extras.go                Workspaces, branches, suites handlers
    proxy.go                 Proxy client for rwx mcp serve (dynamic tool forwarding)
  gmail/
    gmail.go                 Gmail integration adapter (core, dispatch, HTTP helpers, OAuth2 refresh)
    compact.yaml             Field compaction specs (~9 list tools)
    tools.go                 Gmail tool definitions (~44 tools)
    messages.go              Message CRUD, send, trash, labels handlers
    threads.go               Thread list, get, trash, labels handlers
    labels.go                Label CRUD handlers
    drafts.go                Draft CRUD, send handlers
    settings.go              Filters, forwarding, send-as, delegates, vacation handlers
    oauth.go                 Gmail OAuth2 (authorization code flow, token refresh)
  homeassistant/
    homeassistant.go         Home Assistant integration adapter (core, dispatch, HTTP helpers)
    compact.yaml             Field compaction specs
    tools.go                 Home Assistant tool definitions (~17 tools)
    states.go                Entity state listing and detail handlers
    services.go              Service domain and call handlers
    history.go               Entity history handlers
    events.go                Event firing and listening handlers
    extras.go                Config, areas, devices, entities, templates, logs handlers
  ynab/
    ynab.go                  YNAB integration adapter (core, dispatch, HTTP helpers, FieldCompactionIntegration)
    compact.yaml             Field compaction specs (~10 list tools)
    tools.go                 YNAB tool definitions (~25 tools)
    budgets.go               User, budgets, budget settings, accounts handlers
    categories.go            Categories, payees, months handlers
    transactions.go          Transactions, scheduled transactions handlers
  digitalocean/
    digitalocean.go          DigitalOcean integration adapter (core, dispatch, godo SDK client, helpers)
    tools.go                 DigitalOcean tool definitions (~45 tools)
    droplets.go              Droplets CRUD, reboot, power on/off handlers
    kubernetes.go            Kubernetes clusters, node pools handlers
    databases.go             Managed databases, DBs, users, connection pools handlers
    networking.go            Domains, DNS records, load balancers, firewalls, VPCs, volumes handlers
    extras.go                Account, apps, regions, sizes, images, SSH keys, snapshots,
                             projects, billing, CDN, certificates, registry, tags handlers
  imessage/
    imessage.go              iMessage adapter (core, dispatch, read-only chat.db access, macOS-only defaults)
    compact.yaml             Field compaction specs (4 read tools)
    tools.go                 iMessage tool definitions (6 tools)
    messages.go              Chats, transcripts, reactions, attachments, search, unread handlers
    send.go                  Send via osascript (argv-only, allow_send gate, recipient allowlist, delivery confirm)
    contacts.go              macOS AddressBook name/handle resolution (cached)
    typedstream.go           NSAttributedString (attributedBody) plain-text decoder
    db.go                    Read-only SQLite (modernc, pure Go) open, Apple epoch time helpers, search match func
  okta/
    okta.go                  Okta identity adapter (core, dispatch, SSWS HTTP helpers, FieldCompactionIntegration)
    compact.yaml             Field compaction specs (~16 list/get tools)
    tools.go                 Okta tool definitions (~34 tools)
    handlers.go              Users, groups, apps, policies, logs, org handlers
  gcp/
    gcp.go                   GCP integration adapter (core, dispatch, typed SDK clients, helpers)
    tools.go                 GCP tool definitions (~55 tools)
    resourcemanager.go       Projects, folders, IAM policy handlers
    storage.go               Cloud Storage buckets, objects CRUD, copy handlers
    compute.go               Compute Engine instances, disks, networks, subnetworks, firewalls handlers
    functions.go             Cloud Functions list, get, IAM policy handlers
    iam.go                   IAM service accounts, keys, roles handlers
    monitoring.go            Cloud Monitoring metrics, time series, alert policies handlers
    run.go                   Cloud Run services, revisions handlers
    pubsub.go                Pub/Sub topics, subscriptions, publish, pull handlers
    firestore.go             Firestore collections, documents CRUD, query handlers
    logging.go               Cloud Logging entries, log names, sinks handlers
web/
  web.go                     Web UI HTTP server for config dashboard + Slack token setup routes
  templates/                 Templ-based templates — do not edit *_templ.go (generated)
    layouts/                 Base layout templates
    pages/                   dashboard, integrations_list, integration detail,
                             github_setup, linear_setup, sentry_setup, slack_setup, notion_setup
    components/              Shared UI components
```

## Hexagonal Pattern

The root package is `package mcp` (not `switchboard`, despite the module name). Import as:
```go
mcp "github.com/daltoniam/switchboard"
```

Defines domain types and port interfaces. Adapters satisfy interfaces. Dependencies point inward.

```mermaid
graph BT
    subgraph "Adapters"
        GH["integrations/github/"] & FJ["integrations/forgejo/"] & DD["integrations/datadog/"] & LN["integrations/linear/"]
        SN["integrations/sentry/"] & SL["integrations/slack/"] & MB["integrations/metabase/"]
        NT["integrations/notion/"] & PG["integrations/postgres/"] & CH["integrations/clickhouse/"]
        PA["integrations/pganalyze/"] & RW["integrations/rwx/"] & GM["integrations/gmail/"]
        HA["integrations/homeassistant/"] & YN["integrations/ynab/"]
        CF["config/"] & RG["registry/"]
    end

    GH & FJ & DD & LN & SN & SL & MB & NT & PG & CH -->|implements\nIntegration| Core
    PA & RW & GM & HA & YN -->|implements\nIntegration| Core
    CF -->|implements\nConfigService| Core
    RG -->|implements\nRegistry| Core

    Core["mcp.go\n(types + port interfaces)"]

    SRV["server/"] & WEB["web/"] -->|consumes| DI["Services\n(DI container)"]
    DI --> Core
```

**Core (`mcp.go` + `compact.go`)**:
- Types: `Config`, `Credentials`, `IntegrationConfig`, `ToolDefinition`, `ToolResult`, `HealthStatus`, `CompactField`
- Port interfaces: `Integration`, `ConfigService`, `Registry`
- Opt-in interface: `FieldCompactionIntegration` — adapters implement to declare field compaction specs
- DI container: `Services` struct

**Adapters** (each implements a port interface):
- `integrations/github/`, `integrations/forgejo/`, `integrations/datadog/`, `integrations/linear/`, `integrations/sentry/`, `integrations/slack/`, `integrations/metabase/`, `integrations/notion/`, `integrations/aws/`, `integrations/posthog/`, `integrations/postgres/`, `integrations/clickhouse/`, `integrations/pganalyze/`, `integrations/rwx/`, `integrations/gmail/`, `integrations/homeassistant/`, `integrations/ynab/`, `gcp/` → `Integration`
- `config/` → `ConfigService`
- `registry/` → `Registry`
- `server/` → MCP server (consumes `Services`)
- `web/` → Web UI server (consumes `Services`)

## Search/Execute Pattern

| MCP Tool | Purpose |
|----------|---------|
| `search` | Discover tools across enabled integrations. Filter by name, integration, keyword. Returns `ToolDefinition`s |
| `execute` | Run a tool by name with arguments. Routes to correct adapter |

**Flow:**
1. `search({"query": "github issues"})` → tool definitions with parameter schemas
2. `execute({"tool_name": "github_list_issues", "arguments": {"owner": "golang", "repo": "go"}})` → results

## Key Interface: `Integration`

Every integration adapter implements this interface defined in `mcp.go`:

```go
type Integration interface {
    Name() string
    Configure(ctx context.Context, creds Credentials) error
    Tools() []ToolDefinition
    Execute(ctx context.Context, toolName string, args map[string]any) (*ToolResult, error)
    Healthy(ctx context.Context) bool
}
```

- **`Name()`** — Lowercase identifier (e.g., `"github"`). Must match config key.
- **`Configure(ctx)`** — Receives `context.Context` and `Credentials` (`map[string]string`). Validate and store. I/O adapters propagate ctx.
- **`Tools()`** — Returns tool definitions for progressive discovery via the `search` MCP tool.
- **`Execute()`** — Dispatches to the correct handler by tool name. Returns `*ToolResult`.
- **`Healthy()`** — Lightweight API call to verify credentials.

## Other Port Interfaces

```go
type ConfigService interface {
    Load() error
    Save() error
    Get() *Config
    Update(cfg *Config) error
    GetIntegration(name string) (*IntegrationConfig, bool)
    SetIntegration(name string, ic *IntegrationConfig) error
    EnabledIntegrations() []string
}

type Registry interface {
    Register(i Integration) error
    Get(name string) (Integration, bool)
    All() []Integration
    Names() []string
}
```

## MCP protocol versions and sessions

Switchboard speaks MCP over Streamable HTTP at `/mcp`.

- **Modern clients (2026-07-28)** use `server/discover` plus per-request `_meta` / `Mcp-Protocol-Version`. Production mounts `Server.StatelessHandler()` through `server.BuildHTTPMux`, so no `Mcp-Session-Id` is required or minted. Tool availability does not depend on a prior initialize handshake.
- **Legacy clients** still complete the initialize / initialized sequence on the same endpoint. The SDK's stateless compatibility path handles that during the migration window.
- **Switchboard app sessions** (`X-Switchboard-Session-Id`, with `Mcp-Session-Id` only as a documented legacy fallback) key history, pins, and context. They never select a project and are not advertised as MCP transport sessions.
- MCP Roots and Tasks are not used. Project workspace identity is an explicit `rootUri` on Project Catalog operations.
- Project Catalog tools and `project://` resources are on the main `/mcp` endpoint (enabled by default). See [docs/project-catalog.md](project-catalog.md).

## Services Struct (DI Container)

```go
type Services struct {
    Config   ConfigService
    Registry Registry
}
```

Constructed in `cmd/server/main.go` and passed to both `server.New()` and `web.New()`.

The composition root also constructs **one** filesystem Project Catalog (`project.NewStore`) and injects that same object into `projectinterop.NewWithCatalog` and `server.NewProjectRouter`. The JSON files under the catalog root remain authoritative; adapters do not own a second store.

## Adding a New Integration

1. Create `integrations/<name>/<name>.go`.
2. Define an unexported struct implementing `Integration`.
3. Export a `New()` constructor that returns `mcp.Integration`.
4. In `Tools()`, return `[]mcp.ToolDefinition` describing each operation.
5. In `Execute()`, add the tool name to the `dispatch` map and implement the handler method.
6. Add `TestDispatchMap_AllToolsCovered` and `TestDispatchMap_NoOrphanHandlers` tests (see any existing adapter for the pattern). These enforce bidirectional parity between `Tools()` and the `dispatch` map.
7. If the integration has read tools, create `compact.yaml` (the spec file the binary embeds at init) and `compact_specs_test.go` with parity + shape tests (see [docs/field-compaction.md](field-compaction.md) for the schema and [docs/adapter-reference.md](adapter-reference.md) for the full pattern).
8. Register in `cmd/server/main.go` by adding to the integration list.
9. Add default credentials to `config.defaultConfig()` in `config/config.go`.
10. Add env var mappings for the new integration's credentials to `envMapping` in `config/config.go`.
11. Update the **Environment Variables** table in `README.md` with the new env var names.

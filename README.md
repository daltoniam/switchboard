# Switchboard

A source-available MCP gateway that connects any MCP client to your tools
behind one endpoint. Run it locally with a built-in web UI, or use
[Switchboard Hosted](https://app.switchboard-mcp.com) for a private-data
tunnel and other team features.

Switchboard sits under Cursor, Claude Code, Codex, and any other MCP client.
Your agent searches for a capability and executes it. Compaction strips unused
fields before responses reach the model, typically cutting token usage by
about 90%.

![Local Switchboard dashboard with connected integrations, token savings, and activity](docs/images/ui-dashboard.webp)

*The local dashboard tracks connected tools and how much LLM context Switchboard kept off the wire.*

![Local Switchboard integrations page with Google Workspace, connected services, and available adapters](docs/images/ui-integrations.webp)

*Connect GitHub, Datadog, Linear, Slack, Google Workspace, and more from the local UI.*

## Switchboard Hosted

Need agents to reach Postgres or Kubernetes behind a firewall? [Switchboard
Hosted](https://app.switchboard-mcp.com) adds a private-data tunnel, plus
organizations, SSO, policies, audit logs, and dedicated runtimes. Same MCP
clients and integrations as this repo.

- **[Try Switchboard Hosted free](https://app.switchboard-mcp.com)** — no credit card required
- **[Product and pricing](https://switchboard-mcp.com)**

## Features

- **One MCP endpoint** for GitHub, Datadog, Linear, Slack, Google Workspace, AWS, and more
- **Local web UI** to connect integrations, check health, and watch token savings
- **Search + execute** so agents discover tools instead of loading every schema
- **~90% fewer tokens** via compaction, columnar reshape, and markdown rendering
- **Any MCP client, any model** — Cursor, Claude Code, Codex, Windsurf, and others
- **Bring your own integrations** with the Go `mcp.Integration` interface or Wasm plugins
- **Mermaid diagrams** — agents call `display_mermaid` to validate a diagram, render a PNG in your light or dark theme, and open it, return it, or link to it ([docs](docs/diagrams.md))

## Installation

### Homebrew (macOS / Linux)

```bash
brew install daltoniam/tap/switchboard
```

### Scoop (Windows)

```powershell
scoop bucket add daltoniam https://github.com/daltoniam/scoop-bucket
scoop install switchboard
```

### Debian / Ubuntu (.deb)

```bash
# Download the latest .deb from GitHub releases
curl -LO "https://github.com/daltoniam/switchboard/releases/latest/download/switchboard_$(curl -s https://api.github.com/repos/daltoniam/switchboard/releases/latest | grep tag_name | cut -d '"' -f4 | tr -d v)_linux_amd64.deb"
sudo dpkg -i switchboard_*.deb
```

### Fedora / RHEL (.rpm)

```bash
# Download the latest .rpm from GitHub releases
curl -LO "https://github.com/daltoniam/switchboard/releases/latest/download/switchboard_$(curl -s https://api.github.com/repos/daltoniam/switchboard/releases/latest | grep tag_name | cut -d '"' -f4 | tr -d v)_linux_amd64.rpm"
sudo rpm -i switchboard_*.rpm
```

### Arch Linux (AUR)

```bash
yay -S switchboard-bin
```

### Alpine Linux (.apk)

```bash
# Download the latest .apk from GitHub releases
curl -LO "https://github.com/daltoniam/switchboard/releases/latest/download/switchboard_$(curl -s https://api.github.com/repos/daltoniam/switchboard/releases/latest | grep tag_name | cut -d '"' -f4 | tr -d v)_linux_amd64.apk"
sudo apk add --allow-untrusted switchboard_*.apk
```

### Go Install

```bash
go install github.com/daltoniam/switchboard/cmd/server@latest
```

### Download Binary

Pre-built binaries for macOS, Linux, and Windows (amd64/arm64) are available on
the [GitHub Releases](https://github.com/daltoniam/switchboard/releases) page.

## Context Optimization

API responses are large. A single GitHub issue carries ~100 fields (nested users, permissions, node IDs, avatar URLs) when an LLM needs ~10 to decide what to do next. Multiply by 30 issues per page and a list call can consume 150KB of context for information the model will never use.

Switchboard solves this automatically. Integrations declare **compaction specs** that describe which fields matter for each tool. The server strips everything else after every `execute` call, before responses reach the LLM.

List and search responses are compact by default. When the LLM identifies a specific item and calls a single-item `get` tool, it gets the full response back for drill-down.

## Quick Start

Project Catalog tools (`project.*`) and `project://` resources are on the main
`/mcp` endpoint by default. See [docs/project-catalog.md](docs/project-catalog.md).

Compiled tools can use the strongly typed [AWM gRPC API](docs/awm-grpc.md)
over loopback h2c (default `127.0.0.1:3847`) or an optional Unix-domain socket.
Its generated services mirror the Project Catalog and AWM MCP operations
without generic JSON arguments or results. The typed surface includes
Projects, Resources, ResourceBindings, WorkProfiles, AgentProfiles, and
WorkSessions. A Rust client crate lives in [`rust/switchboard-awm`](rust/switchboard-awm).

```bash
# Run (default — HTTP/MCP + native AWM gRPC on 127.0.0.1:3847)
switchboard

# Custom port, still loopback
switchboard --port 8080

# Opt in to a non-loopback TCP bind (also exposes HTTP/MCP)
switchboard --listen-host 0.0.0.0 --port 3847

# Native AWM gRPC only on a Unix socket (HTTP/MCP stay on TCP)
switchboard --grpc-socket /tmp/switchboard-awm.sock

# Stdio mode (for Cursor/Claude Desktop)
switchboard --stdio

# Check version
switchboard --version

# Debug logging (search/execute requests, compaction savings)
switchboard --verbose

# Open config UI
open http://localhost:3847
```

## Architecture

```
┌─────────────┐     stdio / SSE      ┌──────────────────────┐
│  AI Client   │ ◄──────────────────► │  Unified MCP Server   │
│ (Cursor, etc)│                      │                       │
└─────────────┘                      │  ┌─────────────────┐  │
                                     │  │  Tool Router     │  │
       ┌──────────────────┐          │  └────────┬────────┘  │
       │  Web UI (3847)   │◄─ HTTP ─►│           │           │
       │  config/creds    │          │  ┌────────▼────────┐  │
       └──────────────────┘          │  │  Adapters        │  │
                                     │  │  ├─ GitHub       │  │
                                     │  │  ├─ Datadog      │  │
                                     │  │  ├─ Linear       │  │
                                     │  │  ├─ Slack        │  │
                                     │  │  └─ more         │  │
                                     │  └─────────────────┘  │
                                     └──────────────────────┘
```

## Configuration

Config lives at `~/.config/switchboard/config.json`. The web UI is a
convenience layer over this file — you can also edit it by hand.

```json
{
  "integrations": {
    "github": {
      "enabled": true,
      "credentials": {
        "token": "ghp_..."
      }
    },
    "datadog": {
      "enabled": true,
      "credentials": {
        "api_key": "...",
        "app_key": "..."
      }
    }
  }
}
```

### Forgejo (`forgejo`)

Connect a Forgejo instance with a personal access token (PAT). Both `base_url` and
`token` are required. Use the instance URL, including any deployment subpath
(for example `https://git.example.com/forgejo`), not the `/api/v1` endpoint.

```json
{
  "integrations": {
    "forgejo": {
      "enabled": true,
      "credentials": {
        "base_url": "https://git.example.com/forgejo",
        "token": "your-personal-access-token"
      }
    }
  }
}
```

Forgejo is disabled by default; enable it explicitly in config or the web UI.
You can supply credentials via `FORGEJO_BASE_URL` and `FORGEJO_TOKEN` instead.
Tools cover repositories, the authenticated user and organizations, issues and
comments, pull requests (including diffs, files, reviews, and merge), branches,
commits, content, releases, and labels.

### LikeC4 Excalidraw (`likec4excalidraw`)

Proxies the project-aware Streamable HTTP MCP server exposed by `likec4-excalidraw`. Start the editor for the architecture directory first, then configure its printed base URL without `/mcp`. The token is optional and only applies when the editor server was embedded with `mcpToken` enabled.

```json
{
  "integrations": {
    "likec4excalidraw": {
      "enabled": true,
      "credentials": {
        "base_url": "http://127.0.0.1:4242",
        "mcp_token": ""
      }
    }
  }
}
```

Keep tokenless servers bound to localhost. The integration exposes architecture and scene inspection, diagnostics, DSL validation, PNG canvas screenshots, and element, relationship, and view mutations.

### Figma and FigJam (`figma`)

Proxies Figma's official hosted MCP server and exposes the focused FigJam planning workflow: `figma_get_figjam`, `figma_use_figma`, `figma_generate_diagram`, `figma_create_new_file`, `figma_upload_assets`, `figma_get_screenshot`, and `figma_whoami`. The adapter automatically supplies the `figma-use-figjam` skill when calling `figma_use_figma`, so created sections, stickies, connectors, shapes, tables, and code blocks remain native and editable.

Use the web UI at `http://localhost:3847/integrations/figma/setup` to authorize with Figma OAuth. Figma currently limits its hosted MCP server to approved MCP clients and eligible paid-plan seats. Figma rejects dynamic registration under Switchboard's own client name, so this beta compatibility path registers with Figma's approved `Codex` client profile while the MCP session still identifies itself as Switchboard. This may stop working as Figma changes enforcement; catalog approval for Switchboard is the durable solution.

### Notion sign-in through Notion's hosted MCP

The `notion` integration can connect three ways, in this order of precedence: **Sign in with Notion** (OAuth to Notion's official hosted MCP at `https://mcp.notion.com/mcp`, stored as `mcp_access_token`), a Notion public API OAuth `access_token`, or a browser `token_v2` cookie.

Open `/integrations/notion/setup` and select **Sign in with Notion**. OAuth uses dynamic client registration, PKCE, the `default` scope, and resource binding to the MCP endpoint. Success enables `notion` and refreshes tool discovery without a restart. While signed in, tools come from Notion's catalog as `notion_<upstream-tool-name>` (start with `notion_notion-search`). Saving a browser token on the same page clears the sign-in and switches back. You can also set `NOTION_MCP_ACCESS_TOKEN` (and optionally `NOTION_MCP_BASE_URL`). Re-authorize in setup if the token expires or is revoked.

Earlier releases shipped separate `notion-mcp` and `slackmcp` integrations. They were removed so each product has one integration. On startup, a `notion-mcp` sign-in moves into `notion` when `notion` has no credentials of its own, and the first `slackmcp` identity token moves into `slack` when `slack` has no token. Anything that cannot move is dropped with a logged warning.

### Argo Workflows (`argoworkflows`)

Inspect workflow run status in one namespace using two read-only tools. Configure a
trusted HTTPS Argo Server URL, namespace, and get/list-only service-account token;
Argo client authentication is required. Specs, parameters, artifacts, logs, and
arbitrary failure messages are excluded from both normal and raw script results.
See [Argo Workflows setup](docs/argoworkflows-setup.md) for RBAC, private CA setup,
pagination, response limits, and the live acceptance test.

### Mobbin (`mobbin`)

Proxies Mobbin's hosted MCP server at `https://api.mobbin.com/mcp`, a searchable library of real app screens, user flows, and website sections. Tools are `mobbin_search_screens`, `mobbin_search_flows`, `mobbin_search_sections`, `mobbin_list_collections`, and `mobbin_get_collection_contents` (reads), plus `mobbin_create_collection`, `mobbin_save_content`, and `mobbin_add_comment` (writes to your Mobbin account). Search results include inline preview images.

Open `/integrations/mobbin/setup` and select **Sign in with Mobbin**. Mobbin's authorization server is a separate issuer advertised through protected resource metadata (RFC 9728); OAuth uses dynamic client registration, PKCE, the `openid` scope, and resource binding to the MCP endpoint. A Mobbin account is required. Access tokens expire after about an hour and the shared remote OAuth flow does not refresh them, so sign in again when the setup page shows a connection error.

### 1Password (`onepassword`)

Reads and writes 1Password items through the official [1Password Go SDK](https://github.com/1password/onepassword-sdk-go). Reads: `onepassword_list_vaults` (start here), `onepassword_list_items` (search by title, URL, tag or category, active or `archived`; never returns secrets), `onepassword_get_item`, and `onepassword_resolve_secret` (one value from an `op://vault/item/field` reference). `onepassword_get_item` returns concealed values (passwords, secrets, card numbers, one-time password seeds, SSH private keys) as `[REDACTED]` unless `reveal` is true, and gives every field its `op://` reference. Writes: `onepassword_create_item` (logins, passwords, secure notes, API credentials and other categories; `generate_password` makes a random 32-character password), `onepassword_update_item` (set or add fields, change the password, title, notes or tags; 1Password keeps earlier versions) and `onepassword_archive_item` (restorable from Archive in the app). `onepassword_delete_item` is destructive. Write responses redact concealed values. Vaults and items can be named by id or title.

Open `/integrations/onepassword/setup` and fill in one sign-in method:

- **1Password desktop app (recommended on your own computer).** In the 1Password app open **Settings → Developer**, and under **Developer Integrations** turn on **Integrate with 1Password SDKs**. Enter the account name shown at the top of the 1Password sidebar (or the account ID) as `account_name`, or set `OP_ACCOUNT_NAME`. 1Password asks you to approve Switchboard; the approval lasts until 1Password locks or Switchboard is idle for 10 minutes, and covers every vault your account can open. Switchboard must run on the same computer in your session, not in Docker, over SSH or as a system service. The SDK reaches the app through cgo on macOS and Linux. Prebuilt macOS downloads (Homebrew formula and cask, release archives) and Windows downloads support both methods. Prebuilt Linux downloads and Docker images are built without CGO and can only use a service account; on Linux, use a build made on that computer (`go install` or `make build`) for desktop sign-in.
- **Service account (headless or shared servers).** Service accounts are created on 1Password.com in the browser, not in the desktop app: open the [service account wizard](https://start.1password.com/developer-tools/infrastructure-secrets/serviceaccount/), or go to **Developer → Directory**, select **Other** under Infrastructure Secrets Management, then **Create a Service Account**. Give it only the vaults Switchboard should see (read items is enough without the write tools) and copy its token (`ops_...`, shown once). Set `OP_SERVICE_ACCOUNT_TOKEN` or enter it as `service_account_token`. Service accounts cannot reach Personal, Private, Employee or the default Shared vault. See [Get started with service accounts](https://developer.1password.com/docs/service-accounts/get-started/).

Set only one of the two; existing service account configurations keep working unchanged. Switchboard signs in on first use and keeps the session until the credentials change.

To use more than one 1Password account, add named identities under **Additional 1Password Accounts** on the setup page (stored under `integrations.onepassword.identities`). Each identity has an ID, an optional label, and either a desktop app account name or a service account token. The account above stays the `default` identity, so existing configurations need no change. Every tool takes an optional `identity_id`; `onepassword_list_identities` lists the configured identities without tokens. Only one identity can use the desktop app: the 1Password SDK keeps using the first desktop app account it signs in to until Switchboard restarts, so add other accounts with service account tokens.
### Grafana (`grafana`)

Reads and edits Grafana dashboards and queries its data sources through the Grafana HTTP API, on Grafana Cloud or self-hosted Grafana. Reads: `grafana_search_dashboards` (start here), `grafana_get_dashboard`, `grafana_list_folders`, `grafana_list_datasources`, and `grafana_get_health`. `grafana_query_datasource` runs PromQL, LogQL or any data source's own query fields, instant or range; it counts as a write because Grafana runs the query with the data source's own database privileges, so raw SQL or Flux could change data. `grafana_save_dashboard` creates or updates a dashboard from its JSON model in a folder; without `overwrite` it refuses to replace a dashboard someone else changed, and an exported dashboard with `__inputs` is imported with an `inputs` map of data source uids. Grafana keeps earlier versions in each dashboard's history.

In Grafana, open **Administration → Users and access → Service accounts**, add a service account with the **Editor** role (or **Viewer** for read-only use), and add a token. Set `GRAFANA_URL` (for example `https://acme.grafana.net`) and `GRAFANA_SERVICE_ACCOUNT_TOKEN`, or enter both on the Grafana integration page and enable it. Redirects are never followed, so the token stays with Grafana. A Grafana Cloud free stack sleeps after inactivity and then answers with a wake-up page; the tools report that and ask you to open the stack in a browser.

### GroupMe (`groupme`)

Reads and sends GroupMe messages through the public v3 API at `https://api.groupme.com/v3`. Reads: `groupme_get_me`, `groupme_list_groups` (start here), `groupme_get_group`, `groupme_list_group_messages`, `groupme_list_chats`, and `groupme_list_direct_messages`. Writes, which send real messages as you or your bot: `groupme_send_group_message`, `groupme_send_direct_message`, and `groupme_post_bot_message`. Message lists page with `before_id`, `since_id`, and (groups only) `after_id`.

Sign in at [dev.groupme.com](https://dev.groupme.com) and copy the **Access Token** from the top right, then set `GROUPME_ACCESS_TOKEN` or enter it on the GroupMe integration page and enable it. The token acts as your GroupMe account, so anyone with it can read and send your messages. Bot posts need a bot you created at dev.groupme.com/bots; `groupme_list_bots` shows its `bot_id`.

### Discord (`discord`)

Reads and sends Discord messages as a **bot** through the REST API (`https://discord.com/api/v10`). Reads: `discord_get_me`, `discord_list_guilds` (start here), `discord_list_channels`, `discord_list_channel_messages`, and `discord_get_user`. Writes, which post as the bot: `discord_send_channel_message` and `discord_send_direct_message`. Sends never ping `@everyone`, `@here`, or roles. Only bot tokens are supported; user tokens (self-bots) break Discord's terms.

Create a bot in the Discord Developer Portal, turn on the **Message Content** intent, invite it with `scope=bot&permissions=68608`, then set `DISCORD_BOT_TOKEN` or enter the token on the Discord integration page and enable it. See [Discord setup](docs/discord-setup.md) for each step.

### Render (`render`)

Connects to Render's official hosted MCP server at `https://mcp.render.com/mcp` with a Render API key, for Render cloud hosting: services, deploys, service events, logs, metrics, environment variables, cron jobs, Postgres (including read-only SQL), Key Value, Blueprints, and Workflows (48 tools). Start with `render_list_services` or `render_list_logs`. `render_list_deploys` and `render_list_events` return `{items, next_cursor}` pages. Restart a service with `render_trigger_deploy`; suspend, resume, rollback, custom domains, and deletes are not in Render's MCP server, so use the Render Dashboard for them.

Create an API key in the Render Dashboard under **Account Settings → API Keys**, then set `RENDER_API_KEY` or enter it on the Render integration page and enable it. API keys have the full access of your account in every workspace you belong to; Render has no read-only keys. Set `workspace_id` (`RENDER_WORKSPACE_ID`) to the default workspace from `render_list_workspaces`, or pass `workspaceId` on each call. See [Render setup](docs/render.md).

### Higgsfield (`higgsfield`)

Connects to Higgsfield's hosted MCP server at `https://mcp.higgsfield.ai/mcp` for AI image, video, and audio generation. Higgsfield has no API-key REST API for account features, so Switchboard proxies a curated set of 23 of the ~150 hosted tools (credits, model catalog, presets, voices, history, jobs, projects, media import, and image/video/audio generation) with hand-written descriptions and compaction. Chat-widget workflows (websites, 3D scenes, TikTok publishing, Ads Studio) are refused locally.

Open `/integrations/higgsfield/setup` in the web UI and select **Sign in with Higgsfield**. OAuth uses dynamic client registration, PKCE, the `openid email offline_access` scopes, and resource binding to the MCP endpoint. Higgsfield's consent flow may show a plans upsell page first; choose **Skip & proceed to MCP** to finish sign-in. Start with `higgsfield_balance`. Generation tools spend credits: preflight with `params.get_cost=true` first. Access tokens last 24 hours. Sign-in also saves the refresh token, so Switchboard renews the login when a call finds less than an hour left. Higgsfield refresh tokens are single use, so renewal holds a lock on the config file shared by every Switchboard process, starts from the newest saved tokens, and saves the new ones before releasing it. If renewal fails, sign in again from setup. A token set only through `HIGGSFIELD_MCP_ACCESS_TOKEN` is not renewed.

### Ashby (`ashby`)

Connects to Ashby's official hosted MCP server at `https://mcp.ashbyhq.com/mcp/v1` for recruiting and hiring: candidates and applicants, applications, jobs and job openings, interviews, scorecard feedback, pipeline counts, and pending tasks. Switchboard exposes 16 reviewed tools: 12 reads (start with `ashby_search_records_by_name`) and four changes (`ashby_create_candidate`, `ashby_add_note_to_candidate`, `ashby_consider_candidate_for_job`, and the destructive `ashby_change_application_stage`, which can archive applications and cancel upcoming interviews). Other upstream tools, such as `submit_mcp_feedback`, are refused locally. Ashby does not publish input schemas, so parameters appear in search once Switchboard has connected and read the server's tool list.

Ashby has two setup options on one setup page, and only one is active at a time. **Sign in with Ashby** (hosted MCP) is described here. **API key** mode, described below, calls Ashby's REST API instead.

Ashby's hosted server takes no API key: each user signs in with OAuth and sees only what their Ashby account can see. An Ashby Organization Admin must first turn on **MCP Server** under **Admin → Organization Setup → Opt-In Features**, and the signing-in user needs **Elevated Access**. Then open `/integrations/ashby/setup` and select **Sign in with Ashby**. OAuth uses protected resource metadata, dynamic client registration, PKCE, the `openid mcp offline_access` scopes with `prompt=consent`, and resource binding to the `/mcp/v1` endpoint. Sign-in saves the refresh token, so Switchboard renews the login before it expires, under the same cross-process lock as Higgsfield. A token set only through `ASHBY_MCP_ACCESS_TOKEN` is not renewed.

**API key mode** suits headless or shared servers: no MCP Server opt-in or Elevated Access is needed, and tools see whatever the key's permissions allow rather than one user's view. An Ashby admin creates a key under **Admin → API Keys** (`https://app.ashbyhq.com/admin/api/credentials`). For the read-only tools, grant **read** on Candidates, Jobs, Interviews, Hiring Process, Organization, and API Keys (the connection check calls `apiKey.info`), and add read on Offers, Projects, Approvals, Reports, Audit Logs, Notetaker, Sourcing, and Emails for those tools. Grant **write** only on modules whose write tools you want. Confidential jobs and projects and non-offer private fields stay hidden unless the key also has those opt-ins. Paste the key in the **API key** card on `/integrations/ashby/setup`, or set `ASHBY_API_KEY`. Saving a key clears a saved sign-in, signing in clears a saved key, and a key set through `ASHBY_API_KEY` wins over a saved sign-in.

API key mode exposes 124 native tools (80 read, 37 write, 7 destructive) over jobs, job postings, openings, candidates, notes, tags, projects, applications, feedback, interviews and schedules, hiring process settings, custom fields, referrals, surveys, users, departments, locations, approvals, reports, audit logs, sequences, and offers. Start with `ashby_search_candidates`, `ashby_list_jobs`, `ashby_list_applications`, `ashby_list_interview_schedules`, or `ashby_list_offers`. Destructive tools are `ashby_set_job_status`, `ashby_set_opening_archived`, `ashby_change_application_stage`, `ashby_delete_application`, `ashby_update_interview_schedule`, `ashby_cancel_interview_schedule`, and `ashby_archive_candidate_tag`. Lists use `cursor` and `limit` (default 25) and return `nextCursor` and `syncToken`; read responses are compacted to drop phone numbers, social links, files, and custom fields.

### Panther (`panther`)

Connects to Panther, the cloud SIEM, for security alert triage, detections and rules, data lake log search and threat hunting with SQL, log sources, schemas, users, and metrics. Panther has two setup options on one setup page, and only one is active at a time. Both use your instance URL: the Console URL (`https://acme.runpanther.net`) or the API URL from **Settings → Developer Tools → API Tokens** (`https://api.acme.runpanther.net`, or `https://<host>/v1` for Cloud Connected and self-hosted deployments).

**Sign in with Panther** proxies Panther Remote MCP (beta) at `https://api.<instance>/mcp`. It needs Panther 1.124 or later and an `api.` subdomain; no admin setup is needed, because Switchboard signs in through a `localhost` redirect, which Panther always allows. Open `/integrations/panther/setup`, save the instance URL, and select **Sign in with Panther**. OAuth uses protected resource metadata, dynamic client registration as a public client, PKCE, and resource binding to `/mcp`; Panther documents no scope strings, so Switchboard requests the scopes the server advertises (none when it advertises none) and you pick permissions on Panther's consent screen. The tool list comes from Panther's server and depends on that consent; access classes come from its MCP annotations. Sign-in saves the refresh token, so Switchboard renews the login before it expires. A token set only through `PANTHER_MCP_ACCESS_TOKEN` is not renewed.

**API token** mode works on any Panther version. Create a token under **Settings → Developer Tools → API Tokens** with Read Alerts, View Rules, View Policies, Query Data Lake, View Log Sources, Read User Info, and View Overview for the read tools; add Manage Alerts and Manage Rules or Manage Policies for the write tools. Paste it in the **API token** card, or set `PANTHER_API_TOKEN`. Saving a token clears a saved sign-in, signing in clears a saved token, and a token set through `PANTHER_API_TOKEN` wins over a saved sign-in. Changing the instance URL clears both. API token mode exposes 42 native tools (37 read, 5 write) over Panther's REST API, with GraphQL for the data lake, log sources, schemas, and metrics: alerts (list, get, events, comments, status, assignee, comment), rules, scheduled rules, simple rules, policies, and correlation rules (list, get, enable or disable), data lake databases, tables, columns, SQL queries with polling, query history and cancel, log sources, schemas, data models, global helpers, scheduled queries, users, roles, token permissions, and alert and ingestion metrics. Start with `panther_list_alerts`, `panther_list_rules`, `panther_list_databases`, or `panther_list_log_sources`. Lists take `cursor` and `limit` (default 25) and return `{results, next}`. `panther_query_data_lake` counts as a read because Panther runs data lake queries as a read-only database user.

### Metabase (`metabase`)

Connects to Metabase for BI and analytics: search saved questions, dashboards, and collections, browse databases and tables, and run queries. Metabase has two setup options on one setup page (`/integrations/metabase/setup`), and only one is active at a time. Both use the address you open Metabase at, such as `https://metabase.example.com` (a pasted `/api/metabase-mcp` endpoint is trimmed).

**Sign in with Metabase** is for anyone, not only admins. It proxies Metabase's built-in MCP server at `<instance>/api/metabase-mcp`, which is on by default on every plan (admins can turn it off under **Admin → AI → MCP**). Save the URL and select **Sign in with Metabase**; you log in to Metabase and approve the connection, and tools act with your own Metabase permissions. OAuth uses Metabase's embedded authorization server: protected resource metadata, dynamic client registration as a public native client, PKCE (S256), resource binding to `/api/metabase-mcp`, and the five MCP scopes the resource advertises (`agent:content:read`, `agent:query:run`, `agent:content:write`, `agent:sql:run`, `agent:delivery:write`). Metabase locks the first two on its consent screen; untick the others to keep writes, raw SQL, or alerts and subscriptions off. The callback is `http://localhost:<port>/...` in your browser, so Metabase never connects to Switchboard: an instance reachable only over a VPN or Tailscale works as long as this machine can reach it. The URL must use HTTPS. Before redirecting, Switchboard checks the MCP endpoint and explains failures: a turned-off MCP server or AI features (with the admin setting to change), a URL that does not answer like Metabase (for example a proxy or a machine outside the tailnet), or a Site URL that differs from the saved URL. The tool list comes from Metabase's server (search, browse_collection, browse_data, get_content, execute_query, execute_sql, run_saved_question, the `*_write` tools, and others) and access classes come from its MCP annotations. Sign-in saves the refresh token, so Switchboard renews the login before it expires. A token set only through `METABASE_MCP_ACCESS_TOKEN` is not renewed.

**API key** mode is unchanged and suits admins, plain HTTP instances, and headless servers. Only admins can create a key, under **Admin → Settings → Authentication → API keys**. Paste it in the **API key** card, or set `METABASE_API_KEY`. Saving a key clears a saved sign-in, signing in clears a saved key, and a key set through `METABASE_API_KEY` wins over a saved sign-in. Changing the URL clears both. Existing API key configurations keep working without changes. API key mode exposes 23 native tools (13 read, 4 write, 6 destructive: deletes, updates that can archive, and `metabase_execute_query`, since native SQL can change data).

### Environment Variables

Switchboard automatically reads environment variables from your shell (fish, zsh, bash, etc.) and overlays them on top of the JSON config. If an env var is set, it takes precedence over the corresponding value in `config.json`. Env-sourced values are never written back to disk.

Environment variables override credential values but do not change the durable enabled state. Enable the integration explicitly in config or the web UI; transient startup failures never rewrite that choice.

| Integration | Credential | Env Var |
|---|---|---|
| GitHub | `token` | `GITHUB_TOKEN` |
| [authentik](docs/authentik.md) | `base_url` | `AUTHENTIK_BASE_URL` (required trusted HTTPS tenant URL) |
| authentik | `token` | `AUTHENTIK_TOKEN` (required dedicated non-superuser API-intent token) |
| authentik | `ca_cert` | `AUTHENTIK_CA_CERT` (optional PEM CA certificate) |
| [Snipe-IT](docs/snipeit-setup.md) | `base_url` | `SNIPEIT_BASE_URL` (required HTTPS installation URL) |
| Snipe-IT | `token` | `SNIPEIT_TOKEN` (required dedicated asset reader PAT) |
| Snipe-IT | `ca_cert` | `SNIPEIT_CA_CERT` (optional PEM CA certificate) |
| [Wazuh](docs/wazuh-setup.md) | `base_url` | `WAZUH_BASE_URL` (required HTTPS manager URL) |
| Wazuh | `username` | `WAZUH_USERNAME` (required dedicated scoped agent reader) |
| Wazuh | `password` | `WAZUH_PASSWORD` (required reader password) |
| Wazuh | `ca_cert` | `WAZUH_CA_CERT` (optional PEM CA certificate) |
| [GLPI](docs/glpi.md) | `base_url` | `GLPI_BASE_URL` (required HTTPS GLPI 12.0.0 installation URL) |
| GLPI | `user_token` | `GLPI_USER_TOKEN` (required dedicated single-entity Computer Read user token) |
| GLPI | `app_token` | `GLPI_APP_TOKEN` (optional API client token, not a permission scope) |
| GLPI | `profile_id` | `GLPI_PROFILE_ID` (required sole custom standard-interface profile ID) |
| GLPI | `entity_id` | `GLPI_ENTITY_ID` (required nonrecursive entity ID; root 0 allowed) |
| GLPI | `ca_cert` | `GLPI_CA_CERT` (optional PEM CA certificate) |
| [Nexus Repository](docs/nexus.md) | `base_url` | `NEXUS_BASE_URL` (required HTTPS installation URL) |
| Nexus Repository | `username` | `NEXUS_USERNAME` (required dedicated reader) |
| Nexus Repository | `password` | `NEXUS_PASSWORD` (required Basic password or authorized Pro user-token secret) |
| Nexus Repository | `repositories` | `NEXUS_REPOSITORIES` (required comma-separated repository allowlist) |
| Nexus Repository | `ca_cert` | `NEXUS_CA_CERT` (optional PEM CA certificate) |
| Argo Workflows | `base_url` | `ARGO_WORKFLOWS_BASE_URL` (required HTTPS installation URL) |
| Argo Workflows | `namespace` | `ARGO_WORKFLOWS_NAMESPACE` (required fixed namespace) |
| Argo Workflows | `token` | `ARGO_WORKFLOWS_TOKEN` (required get/list-only service-account token) |
| Argo Workflows | `ca_cert` | `ARGO_WORKFLOWS_CA_CERT` (optional PEM CA certificate) |
| Forgejo | `base_url` | `FORGEJO_BASE_URL` (required — instance URL including any deployment subpath) |
| Forgejo | `token` | `FORGEJO_TOKEN` (required — personal access token) |
| Datadog | `api_key` | `DD_API_KEY` |
| Datadog | `app_key` | `DD_APP_KEY` |
| Datadog | `site` | `DD_SITE` |
| Linear | `api_key` | `LINEAR_API_KEY` |
| Sentry | `auth_token` | `SENTRY_AUTH_TOKEN` |
| Sentry | `organization` | `SENTRY_ORG` (optional — auto-detected from API) |
| Slack | `token` | `SLACK_TOKEN` |
| Slack | `cookie` | `SLACK_COOKIE` |
| Slack MCP (official hosted) | multi-identity `access_token` | configure via `identities` in JSON (see below) |
| LikeC4 Excalidraw | `base_url` | `LIKEC4_EXCALIDRAW_BASE_URL` |
| LikeC4 Excalidraw | `mcp_token` | `LIKEC4_EXCALIDRAW_MCP_TOKEN` (optional) |
| Figma MCP | `mcp_access_token` | `FIGMA_MCP_ACCESS_TOKEN` |
| Figma MCP | `base_url` | `FIGMA_MCP_BASE_URL` (optional, default `https://mcp.figma.com`) |
| Notion MCP | `mcp_access_token` | `NOTION_MCP_ACCESS_TOKEN` |
| Notion MCP | `base_url` | `NOTION_MCP_BASE_URL` (optional, default `https://mcp.notion.com`; a trailing `/mcp` is accepted) |
| Mobbin | `mcp_access_token` | `MOBBIN_MCP_ACCESS_TOKEN` |
| Mobbin | `base_url` | `MOBBIN_MCP_BASE_URL` (optional, default `https://api.mobbin.com`; a trailing `/mcp` is accepted) |
| Ashby | `mcp_access_token` | `ASHBY_MCP_ACCESS_TOKEN` |
| Ashby | `base_url` | `ASHBY_MCP_BASE_URL` (optional, default `https://mcp.ashbyhq.com`; a trailing `/mcp/v1` is accepted) |
| Ashby | `api_key` | `ASHBY_API_KEY` (selects API key mode; from Ashby Admin → API Keys) |
| Ashby | `api_base_url` | `ASHBY_API_BASE_URL` (optional, default `https://api.ashbyhq.com`) |
| Panther | `instance_url` | `PANTHER_INSTANCE_URL` (Console or API URL, such as `https://acme.runpanther.net`) |
| Panther | `api_token` | `PANTHER_API_TOKEN` (selects API token mode; from Settings → Developer Tools → API Tokens) |
| Panther | `mcp_access_token` | `PANTHER_MCP_ACCESS_TOKEN` (Remote MCP OAuth token; not renewed when set only here) |
| [Render](docs/render.md) | `api_key` | `RENDER_API_KEY` (from Render Dashboard → Account Settings → API Keys) |
| Render | `workspace_id` | `RENDER_WORKSPACE_ID` (optional default workspace, `tea-...` or `usr-...`) |
| Render | `base_url` | `RENDER_MCP_BASE_URL` (optional, default `https://mcp.render.com`; a trailing `/mcp` is accepted) |
| Metabase | `api_key` | `METABASE_API_KEY` (selects API key mode) |
| Metabase | `url` | `METABASE_URL` |
| Metabase | `mcp_access_token` | `METABASE_MCP_ACCESS_TOKEN` (MCP OAuth token; not renewed when set only here) |
| Paperless-ngx | `token` | `PAPERLESS_TOKEN` |
| Paperless-ngx | `url` | `PAPERLESS_URL` |
| Obsidian | `api_key` | `OBSIDIAN_API_KEY` |
| Obsidian | `base_url` | `OBSIDIAN_BASE_URL` (optional, default `https://127.0.0.1:27124`) |
| Obsidian | `ca_cert` | `OBSIDIAN_CA_CERT` (optional — PEM from `<base_url>/obsidian-local-rest-api.crt` to trust the plugin's self-signed certificate) |
| Obsidian | `insecure_skip_tls_verify` | `OBSIDIAN_INSECURE_SKIP_TLS_VERIFY` (optional — `true` skips certificate checks; prefer `ca_cert`) |
| Recoll WebUI | `base_url` | `RECOLL_URL` |
| iMessage (macOS) | `db_path` | `IMESSAGE_DB_PATH` (optional — default `~/Library/Messages/chat.db`) |
| iMessage (macOS) | `contacts_dir` | `IMESSAGE_CONTACTS_DIR` (optional — default `~/Library/Application Support/AddressBook`) |
| iMessage (macOS) | `allow_send` | `IMESSAGE_ALLOW_SEND` (optional — `true` enables sending; default off) |
| iMessage (macOS) | `send_allowlist` | `IMESSAGE_SEND_ALLOWLIST` (optional — comma-separated phone numbers/emails allowed as recipients) |
| AWS | `access_key_id` | `AWS_ACCESS_KEY_ID` |
| AWS | `secret_access_key` | `AWS_SECRET_ACCESS_KEY` |
| AWS | `session_token` | `AWS_SESSION_TOKEN` |
| AWS | `region` | `AWS_REGION` |
| PostHog | `api_key` | `POSTHOG_API_KEY` |
| PostHog | `project_id` | `POSTHOG_PROJECT_ID` |
| PostHog | `base_url` | `POSTHOG_URL` |
| Postgres | `connection_string` | `DATABASE_URL` |
| Postgres | `host` | `PGHOST` |
| Postgres | `port` | `PGPORT` |
| Postgres | `user` | `PGUSER` |
| Postgres | `password` | `PGPASSWORD` |
| Postgres | `database` | `PGDATABASE` |
| Postgres | `sslmode` | `PGSSLMODE` |
| Jira | `email` | `JIRA_EMAIL` |
| Jira | `api_token` | `JIRA_API_TOKEN` |
| Jira | `domain` | `JIRA_DOMAIN` |
| Readarr | `api_key` | `READARR_API_KEY` |
| Readarr | `base_url` | `READARR_URL` |
| DigitalOcean | `api_token` | `DIGITALOCEAN_TOKEN` |
| Vercel | `api_token` | `VERCEL_API_TOKEN` |
| Vercel | `team_id` | `VERCEL_TEAM_ID` (optional — default team scope) |
| Vercel | `team_slug` | `VERCEL_TEAM_SLUG` (optional — default team scope) |
| Vercel | `base_url` | `VERCEL_BASE_URL` (optional — override API endpoint, e.g. tests/proxies) |
| Stripe | `api_key` | `STRIPE_API_KEY` |
| Stripe | `account` | `STRIPE_ACCOUNT` (optional — `Stripe-Account` header for Connect) |
| Stripe | `base_url` | `STRIPE_BASE_URL` (optional — override API endpoint, e.g. stripe-mock) |
| Gong | `access_key` | `GONG_ACCESS_KEY` |
| Gong | `access_key_secret` | `GONG_ACCESS_KEY_SECRET` |
| Gong | `base_url` | `GONG_BASE_URL` (optional — default `https://api.gong.io`) |
| Zendesk | `subdomain` | `ZENDESK_SUBDOMAIN` (acme from acme.zendesk.com) |
| Zendesk | `email` | `ZENDESK_EMAIL` (API token auth) |
| Zendesk | `api_token` | `ZENDESK_API_TOKEN` |
| Zendesk | `access_token` | `ZENDESK_ACCESS_TOKEN` (OAuth; alternative to email + api_token) |
| Zendesk | `base_url` | `ZENDESK_BASE_URL` (optional — default `https://{subdomain}.zendesk.com/api/v2`) |
| HubSpot | `access_token` | `HUBSPOT_ACCESS_TOKEN` |
| HubSpot | `base_url` | `HUBSPOT_BASE_URL` (optional — default `https://api.hubapi.com`) |
| Intercom | `access_token` | `INTERCOM_ACCESS_TOKEN` |
| Intercom | `base_url` | `INTERCOM_BASE_URL` (optional — default `https://api.intercom.io`; EU `https://api.eu.intercom.io`, AU `https://api.au.intercom.io`) |
| Front | `access_token` | `FRONT_ACCESS_TOKEN` (API token or OAuth access token) |
| Front | `base_url` | `FRONT_BASE_URL` (optional — default `https://api2.frontapp.com`) |
| 1Password | `account_name` | `OP_ACCOUNT_NAME` (account name from the 1Password desktop app sidebar; needs Settings → Developer → Integrate with 1Password SDKs) |
| 1Password | `service_account_token` | `OP_SERVICE_ACCOUNT_TOKEN` (service account token, `ops_...`, for headless setups; set only one of the two) |
| Grafana | `base_url` | `GRAFANA_URL` (Grafana root URL, e.g. `https://acme.grafana.net`) |
| Grafana | `service_account_token` | `GRAFANA_SERVICE_ACCOUNT_TOKEN` (service account token, `glsa_...`) |
| GroupMe | `access_token` | `GROUPME_ACCESS_TOKEN` (Access Token from dev.groupme.com) |
| GroupMe | `base_url` | `GROUPME_BASE_URL` (optional — default `https://api.groupme.com/v3`) |
| Discord | `bot_token` | `DISCORD_BOT_TOKEN` (bot token from the Developer Portal; never a user token) |
| Discord | `base_url` | `DISCORD_BASE_URL` (optional — default `https://discord.com/api/v10`) |
| Grist | `api_key` | `GRIST_API_KEY` (API key from Profile → API) |
| Grist | `base_url` | `GRIST_HOST` (optional — default `https://docs.getgrist.com`; team sites `https://{team}.getgrist.com`; self-hosted origin) |
| Okta | `api_token` | `OKTA_API_TOKEN` |
| Okta | `org_url` | `OKTA_ORG_URL` (e.g. `https://your-org.okta.com`) |
| [Keycloak](docs/keycloak-setup.md) | `base_url` | `KEYCLOAK_BASE_URL` (required HTTPS installation URL, including any deployment subpath) |
| Keycloak | `realm` | `KEYCLOAK_REALM` (required target realm name) |
| Keycloak | `client_id` | `KEYCLOAK_CLIENT_ID` (required read-only service-account client) |
| Keycloak | `client_secret` | `KEYCLOAK_CLIENT_SECRET` (required confidential client secret) |
| PagerDuty | `api_token` | `PAGERDUTY_API_TOKEN` (REST API user or account token) |
| PagerDuty | `from_email` | `PAGERDUTY_FROM_EMAIL` (optional default From header for notes/ack/resolve) |
| PagerDuty | `base_url` | `PAGERDUTY_BASE_URL` (optional — default `https://api.pagerduty.com`) |
| [Apache Druid](docs/druid-setup.md) | `base_url` | `DRUID_BASE_URL` (required trusted HTTPS Router URL, optional proxy prefix) |
| Apache Druid | `username` / `password` | `DRUID_USERNAME` / `DRUID_PASSWORD` (required dedicated basic-security diagnostic identity) |
| Apache Druid | `ca_cert` | `DRUID_CA_CERT` (optional PEM CA certificate; UI accepts literal `\n` line breaks) |
| Prometheus | `base_url` | `PROMETHEUS_BASE_URL` (required trusted HTTPS endpoint, optional proxy path) |
| Prometheus | `username` / `password` | `PROMETHEUS_USERNAME` / `PROMETHEUS_PASSWORD` (optional complete Basic auth pair) |
| Prometheus | `bearer_token` | `PROMETHEUS_BEARER_TOKEN` (optional alternative to Basic auth) |
| Prometheus | `headers` | `PROMETHEUS_HEADERS` (optional JSON tenant headers; reserved auth/routing headers are rejected) |
| Prometheus | `ca_cert` | `PROMETHEUS_CA_CERT` (optional PEM CA certificate; TLS verification cannot be disabled) |
| LaunchDarkly | `access_token` | `LAUNCHDARKLY_ACCESS_TOKEN` (personal or service access token; SDK keys cannot call the REST API) |
| LaunchDarkly | `base_url` | `LAUNCHDARKLY_BASE_URL` (optional — default `https://app.launchdarkly.com`; EU `https://app.eu.launchdarkly.com`; Federal `https://app.launchdarkly.us`) |
| [Jenkins](docs/jenkins.md) | `base_url` | `JENKINS_BASE_URL` (required trusted HTTPS installation URL, including any deployment prefix) |
| Jenkins | `username` | `JENKINS_USERNAME` (dedicated user with Overall/Read and scoped Job/Read only) |
| Jenkins | `api_token` | `JENKINS_API_TOKEN` (dedicated user's API token; never a password) |
| Jenkins | `ca_cert` | `JENKINS_CA_CERT` (optional PEM CA certificate; TLS verification stays enabled) |
| [OpenProject](docs/openproject.md) | `base_url` | `OPENPROJECT_BASE_URL` (required trusted HTTPS Community installation URL, including any deployment prefix) |
| OpenProject | `api_token` | `OPENPROJECT_API_TOKEN` (dedicated non-admin account with effective View work packages permission only) |
| OpenProject | `workspace_id` | `OPENPROJECT_WORKSPACE_ID` (required positive numeric ID of the selected project) |
| OpenProject | `ca_cert` | `OPENPROJECT_CA_CERT` (optional PEM CA certificate; TLS verification stays enabled) |
| [Redmine](docs/redmine.md) | `base_url` | `REDMINE_BASE_URL` (required trusted HTTPS Redmine 6.1 installation URL, retaining any subpath) |
| Redmine | `api_key` | `REDMINE_API_KEY` (dedicated non-admin account with only View issues; audit all additive grants) |
| Redmine | `project_id` | `REDMINE_PROJECT_ID` (required positive numeric project ID) |
| Redmine | `ca_cert` | `REDMINE_CA_CERT` (optional PEM CA certificates; TLS verification stays enabled) |
| [ntfy](docs/ntfy.md) | `base_url` | `NTFY_BASE_URL` (required trusted HTTPS self-hosted server) |
| ntfy | `topic` | `NTFY_TOPIC` (required fixed private topic) |
| ntfy | `api_token` | `NTFY_API_TOKEN` (dedicated non-admin user token with read-only topic ACL) |
| ntfy | `ca_cert` | `NTFY_CA_CERT` (optional PEM CA certificate; TLS verification stays enabled) |
| Aikido Security | `client_id` | `AIKIDO_CLIENT_ID` (REST API client ID from Aikido Settings > Integrations > REST API; grant `basics:read` plus the read or write scopes for the tools you use) |
| Aikido Security | `client_secret` | `AIKIDO_CLIENT_SECRET` (client secret shown once when the REST API client is created) |
| Aikido Security | `region` | `AIKIDO_REGION` (optional: `eu` default `app.aikido.dev`, `us`, `au`, `me`) |
| Aikido Security | `base_url` | `AIKIDO_BASE_URL` (optional Aikido app URL override, for example `https://app.us.aikido.dev`; overrides `region`) |
| [GrowthBook](docs/growthbook.md) | `api_key` | `GROWTHBOOK_API_KEY` (Secret Key or Personal Access Token; SDK client keys cannot call the REST API) |
| GrowthBook | `base_url` | `GROWTHBOOK_BASE_URL` (optional HTTPS API URL; default `https://api.growthbook.io/api`, self-hosted `API_HOST`) |
| GrowthBook | `ca_cert` | `GROWTHBOOK_CA_CERT` (optional PEM CA certificate for a self-hosted API) |
| dbt | `token` | `DBT_TOKEN` (dbt Cloud service token with Job Viewer permission, or a personal access token; sent as `Authorization: Token <token>`) |
| dbt | `account_id` | `DBT_ACCOUNT_ID` (numeric dbt Cloud account ID) |
| dbt | `base_url` | `DBT_BASE_URL` (optional — default `https://cloud.getdbt.com`; cell/regional access URL such as `https://ab123.us1.dbt.com`, `https://emea.dbt.com`, `https://au.dbt.com`) |
| dbt | `prod_job_id` | `DBT_PROD_JOB_ID` (optional — production job whose latest successful run supplies `manifest.json` for lineage tools) |
| Tailscale | `api_key` | `TAILSCALE_API_KEY` (API access token `tskey-api-...`; set this or the OAuth client pair) |
| Tailscale | `oauth_client_id` | `TAILSCALE_OAUTH_CLIENT_ID` (OAuth client ID; scopes on the client limit which tools work) |
| Tailscale | `oauth_client_secret` | `TAILSCALE_OAUTH_CLIENT_SECRET` (OAuth client secret `tskey-client-...`) |
| Tailscale | `tailnet` | `TAILSCALE_TAILNET` (optional — default `-`, the credential's own tailnet) |
| Tailscale | `base_url` | `TAILSCALE_BASE_URL` (optional — default `https://api.tailscale.com`) |
| Sourcebot | `base_url` | `SOURCEBOT_BASE_URL` (URL of your self-hosted Sourcebot instance, e.g. `https://sourcebot.example.com`) |
| Sourcebot | `api_key` | `SOURCEBOT_API_KEY` (optional — API key from Settings → API Keys, `sbk_...` or `sourcebot-...`; leave unset when anonymous access is enabled) |
| Ramp | `access_token` | `RAMP_ACCESS_TOKEN` |
| Ramp | `base_url` | `RAMP_BASE_URL` (optional — default `https://api.ramp.com`, use `https://demo-api.ramp.com` for sandbox) |
| ServiceNow | `instance_url` | `SERVICENOW_INSTANCE_URL` (e.g. `https://dev12345.service-now.com`) |
| ServiceNow | `username` | `SERVICENOW_USERNAME` (basic auth; alternative to access_token) |
| ServiceNow | `password` | `SERVICENOW_PASSWORD` (basic auth; alternative to access_token) |
| ServiceNow | `access_token` | `SERVICENOW_ACCESS_TOKEN` (OAuth bearer; alternative to username/password) |
| NetSuite | `account_id` | `NETSUITE_ACCOUNT_ID` |
| NetSuite | `access_token` | `NETSUITE_ACCESS_TOKEN` (OAuth 2.0; alternative to TBA) |
| NetSuite | `consumer_key` | `NETSUITE_CONSUMER_KEY` (TBA) |
| NetSuite | `consumer_secret` | `NETSUITE_CONSUMER_SECRET` (TBA) |
| NetSuite | `token_id` | `NETSUITE_TOKEN_ID` (TBA) |
| NetSuite | `token_secret` | `NETSUITE_TOKEN_SECRET` (TBA) |
| NetSuite | `base_url` | `NETSUITE_BASE_URL` (optional — default `https://{account}.suitetalk.api.netsuite.com`) |
| Microsoft 365 | `access_token` | `MICROSOFT365_ACCESS_TOKEN` |
| Microsoft 365 | `refresh_token` | `MICROSOFT365_REFRESH_TOKEN` (optional — enables auto-refresh) |
| Microsoft 365 | `client_id` | `MICROSOFT365_CLIENT_ID` |
| Microsoft 365 | `client_secret` | `MICROSOFT365_CLIENT_SECRET` |
| Microsoft 365 | `tenant_id` | `MICROSOFT365_TENANT_ID` (optional — default `common`) |
| Microsoft 365 | `base_url` | `MICROSOFT365_BASE_URL` (optional — default `https://graph.microsoft.com/v1.0`) |

### OAuth Setup

Some integrations support OAuth flows through the web UI at `http://localhost:3847`. This is the easiest way to get tokens for integrations that don't use simple API keys.

| Integration | Auth Method | Setup |
|---|---|---|
| GitHub | OAuth Device Flow | Web UI → GitHub → Setup, or set `GITHUB_TOKEN` |
| Forgejo | Personal Access Token | Set `FORGEJO_BASE_URL` and `FORGEJO_TOKEN` or enter them in the web UI; enable explicitly |
| Linear | OAuth (PKCE) | Web UI → Linear → Setup, or set `LINEAR_API_KEY` |
| Figma and FigJam | Hosted MCP OAuth (PKCE) | Web UI → Figma → Setup, or set `FIGMA_MCP_ACCESS_TOKEN` |
| Notion | Hosted MCP OAuth (PKCE) or browser token | Web UI → Notion → Setup → Sign in with Notion, or set `NOTION_MCP_ACCESS_TOKEN` and enable explicitly |
| Mobbin | Hosted MCP OAuth (PKCE) | Web UI → Mobbin → Setup, or set `MOBBIN_MCP_ACCESS_TOKEN` and enable explicitly |
| Higgsfield | Hosted MCP OAuth (PKCE) | Web UI → higgsfield → Setup, or set `HIGGSFIELD_MCP_ACCESS_TOKEN` and enable explicitly |
| Ashby | Hosted MCP OAuth (PKCE) or API key | Web UI → ashby → Setup (Sign in with Ashby, or the API key card), or set `ASHBY_MCP_ACCESS_TOKEN` or `ASHBY_API_KEY` and enable explicitly |
| Panther | Remote MCP OAuth (PKCE) or API token | Web UI → panther → Setup (instance URL, then Sign in with Panther or the API token card), or set `PANTHER_INSTANCE_URL` with `PANTHER_API_TOKEN` and enable explicitly |
| Render | API Key (hosted MCP) | Create a key in Render Dashboard → Account Settings → API Keys, then set `RENDER_API_KEY` or enter it in the web UI; enable explicitly |
| Sentry | OAuth Device Flow | Web UI → Sentry → Setup, or set `SENTRY_AUTH_TOKEN` |
| Slack | Session Token | Web UI → Slack → Setup (auto-extracts from Chrome), or set `SLACK_TOKEN` |
| LikeC4 Excalidraw | Local Streamable HTTP MCP | Start `likec4-excalidraw`, then set `LIKEC4_EXCALIDRAW_BASE_URL` or enter the printed URL in the web UI; bearer token is optional. |
| Datadog | API + App Key | Set `DD_API_KEY` and `DD_APP_KEY` env vars or enter in web UI |
| AWS | IAM Credentials | Set `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` env vars, or uses default credential chain |
| Metabase | MCP OAuth (PKCE) or API key | Web UI → metabase → Setup (Metabase URL, then Sign in with Metabase or the API key card), or set `METABASE_URL` with `METABASE_API_KEY` |
| 1Password | Desktop app or service account token | Turn on Settings → Developer → Integrate with 1Password SDKs in the 1Password app and set `OP_ACCOUNT_NAME`, or create a service account on 1Password.com (Developer → Directory) and set `OP_SERVICE_ACCOUNT_TOKEN`; or use the setup page; enable explicitly |
| Grafana | Service account token | Add a service account (Editor, or Viewer for read-only) with a token under Administration → Service accounts, then set `GRAFANA_URL` and `GRAFANA_SERVICE_ACCOUNT_TOKEN` or enter them in the web UI; enable explicitly |
| GroupMe | Access Token | Copy the Access Token from [dev.groupme.com](https://dev.groupme.com) and set `GROUPME_ACCESS_TOKEN` or enter it in the web UI; enable explicitly |
| Discord | Bot Token | Create a bot in the Discord Developer Portal, enable the Message Content intent, invite it to a server, and set `DISCORD_BOT_TOKEN` or enter it in the web UI; enable explicitly. See [Discord setup](docs/discord-setup.md) |
| Paperless-ngx | API Token | Set `PAPERLESS_TOKEN` and `PAPERLESS_URL` env vars or enter in web UI |
| Obsidian | Local REST API key | Install the [Local REST API](https://github.com/coddingtonbear/obsidian-local-rest-api) community plugin in Obsidian, copy its API key from Settings → Local REST API, and set `OBSIDIAN_API_KEY` or enter it in the web UI. Obsidian must be running. The default HTTPS port uses a self-signed certificate: set `ca_cert`, or point `base_url` at the plugin's optional HTTP port (`http://127.0.0.1:27123`). |
| Recoll WebUI | Base URL | Set `RECOLL_URL` to the Recoll WebUI root (for example `http://localhost:8080`) or enter it in the web UI |
| iMessage (macOS) | Local macOS permissions | Enable in the web UI. Reading requires **Full Disk Access** for the `switchboard` binary (or the terminal running it) in System Settings → Privacy & Security. Sending requires `allow_send=true` and approving the **Automation → Messages** prompt on first send. |
| PostHog | Personal API Key | Set `POSTHOG_API_KEY` env var or enter in web UI |
| Vercel | Personal Access Token | Set `VERCEL_API_TOKEN` env var or enter in web UI |
| Microsoft 365 | OAuth (PKCE) | Web UI → Microsoft 365 → Setup, or set `MICROSOFT365_ACCESS_TOKEN` |
| Postgres | Connection String | Set `DATABASE_URL` env var or enter in web UI |
| Prometheus | Basic, bearer, or trusted anonymous TLS | Enter the endpoint and optional credentials in the generic integration page; enable explicitly. |

### Standalone Prometheus

The native Prometheus adapter provides nine read-only tools for instant/range PromQL, alerts, rules, scrape targets, metric discovery, label values, series and build/runtime information. It connects directly without Grafana installation, datasource registration or a Grafana credential. Grafana and VictoriaMetrics MCP servers overlap these workflows; this adapter specifically serves standalone endpoints and scrape diagnostics. AWS SigV4 and Google managed-service credential exchange are not supported.

Configure a trusted HTTPS origin, optionally including a reverse-proxy path, then explicitly enable `prometheus`. Basic credentials must be paired and cannot be combined with a bearer token. Tenant headers remain secrets. Use an upstream read-only proxy policy where required: Basic authentication alone does not provide per-tool authorization. Keep Prometheus admin APIs disabled; this adapter exposes neither admin operations nor remote writes. Rotate credentials upstream and replace the stored values. Plain HTTP is accepted only for literal loopback development addresses. Redirects are never followed, and custom CA certificates supplement system trust.

Each response is capped at 2 MiB and each request at 15 seconds (PromQL timeout 10 seconds). Series/value limits default to 20, maximum 100; range queries permit at most 1000 evaluation points per series and 5000 returned samples total. Float matrices return `timestamps` and `samples` columns; native histograms are retained separately. Adapter-side cuts carry `truncated`; upstream warnings and infos are preserved. Rule-group continuation tokens are passed through without automatic paging, and local cuts may require narrower filters to retrieve omitted rules. Metric discovery uses two requests and explicitly marks metadata as potentially incomplete. Errors and oversize responses never masquerade as complete results; retryable 429/5xx failures use the server's bounded retry loop and honor `Retry-After`.

## Adding to Cursor / Claude Desktop

Add to your MCP client config:

```json
{
  "mcpServers": {
    "switchboard": {
      "command": "switchboard",
      "args": []
    }
  }
}
```

## Building from Source

```bash
git clone https://github.com/daltoniam/switchboard.git
cd switchboard
go build -o switchboard ./cmd/server
```

### Development

Install [air](https://github.com/air-verse/air) for live-reload during development:

```bash
go install github.com/air-verse/air@latest
```

Install the Playwright Chromium driver (optional — enables browser-based integrations and `display_mermaid` rendering):

```bash
go run github.com/mxschmitt/playwright-go/cmd/playwright install chromium
```

Then run with live-reload:

```bash
air
```

Host `air` / `make build` remain the non-Docker path. For a worktree-isolated
Docker Compose DEV stack (ephemeral loopback publish + optional Stacklane
FQDNs, no provider tokens required) see [docs/dev-compose.md](docs/dev-compose.md):

```bash
make compose-up
make compose-status
make compose-down
```

## Contact

### Dalton Cherry
* https://github.com/daltoniam
* https://x.com/daltoniam

## License

Switchboard is source-available under the [Elastic License 2.0](LICENSE).

In plain English: you can freely use, modify, redistribute, and self-host
Switchboard — including for commercial and internal-business use. The only
restriction is that you cannot offer Switchboard to third parties as a hosted
or managed service that exposes a substantial portion of its functionality.
That is the business reserved for the official hosted Switchboard service.

If you have questions about licensing or want to discuss other arrangements,
open an issue or get in touch.

# Redmine

Read issues from one existing Redmine 6.1 project. The integration implements the JSON REST contract verified against the official Redmine 6.1.5 container; it does not promise plugin compatibility, write operations or older major versions. Community Redmine MCP servers already exist. This adapter adds the installed Redmine issue store to Switchboard's shared discovery and execution workflow.

## Setup and least privilege

1. An administrator enables **Administration > Settings > API > Enable REST web service** externally.
2. Create a dedicated **non-admin** account. Create a custom role with only **View issues** (`view_issues`) and **Issues visibility: default** (non-private issues, plus its own or assigned private issues). Give the account that role in the selected project only.
3. Audit effective permissions across direct memberships, groups, inherited memberships and the non-member role. Withhold issue creation/editing/copy/deletion, notes, relations, subtasks, watchers, uploads, time logging and project/membership management. Withhold global **Create project**. Do not use the broad built-in Manager, Developer or Reporter roles as shortcuts.
4. Obtain the dedicated account's API access key from **My account > API access key**. Never enter a login password or an administrator's key in Switchboard.
5. Open **Integrations > Redmine**, enter the trusted HTTPS installation URL, API key and positive numeric project ID, optionally enter a PEM CA certificate, enable, and save. The normal integration detail page is the setup page; there is no OAuth or password exchange.

| Credential | Environment variable | Meaning |
|---|---|---|
| `base_url` | `REDMINE_BASE_URL` | Required HTTPS installation URL, retaining any deployment subpath |
| `api_key` | `REDMINE_API_KEY` | Required dedicated non-admin account API key |
| `project_id` | `REDMINE_PROJECT_ID` | Required positive numeric project ID, not its text identifier |
| `ca_cert` | `REDMINE_CA_CERT` | Optional PEM CA certificates; literal `\n` line breaks work in the UI |

Certificate and hostname verification remain enabled. Redirects are never followed. URL credentials, query strings, fragments, encoded paths and dot segments are rejected. Authentication uses only `X-Redmine-API-Key`; no impersonation header, cookies, query-string key, token creation or refresh occurs.

**An API key inherits all account permissions; it is not intrinsically read-scoped.** The configured project and response checks are defense in depth, not upstream credential isolation. Public projects can remain visible to the account outside this integration. The upstream built-in public `view_project` permission includes personal bookmarking, so this setup does not claim to forbid every conceivable server-side mutation. The required boundary is issue/project-management mutations denied. Never escalate permissions to fix a 403.

## Tools

- **`redmine_list_issues`**: Start here. Optional `subject_contains` (up to 256 characters), `status` (`open` default, `closed`, `all`), `limit` (1..100, default 20), and `offset` (0..10000, default 0). Returns one page, sorted by `updated_on:desc,id:desc`, with `total_count`, `offset`, `limit`, nullable `next_offset`, and a page-level `truncated` flag. It never crawls pages or follows links. When more results remain but the next offset would exceed 10000, `next_offset` is null and `truncated` is true; narrow the subject/status filter to reach remaining results. Otherwise `truncated` is false and every non-null continuation is within the supported offset range.
- **`redmine_get_issue`**: Required positive numeric `id` discovered from the list. Returns the same summary plus an inert plain-text description capped at **8 KiB**, with `description_truncated`. Normal execution encloses untrusted issue text in a dynamically sized fenced text block; it does not render Redmine markup or fetch embedded images, URLs or attachments. Scripts receive the bounded JSON instead.

Both tools return numeric issue/project/resource IDs, subject, project/tracker/status/priority names, `status.is_closed`, creation/update/close dates, and an explicit `truncated` flag when text is shortened. Subject is limited to 512 Unicode characters; resource names to 256. Nullable close dates remain null in raw JSON; compaction can omit nulls.

All list filters use consistent `f[]`, `op[field]` and `v[field][]` arrays, including the fixed status and subproject exclusion filters. This avoids Redmine ignoring short filters when a subject filter is present and preserves literal pipe characters. Subprojects are excluded even when the installation's display-subprojects setting is enabled. Both list and exact responses must match the configured numeric project ID; a mixed-project list or mismatched exact ID fails without reflecting the record.

## Data and operational bounds

The adapter allowlists fields **before every output path**, including raw scripts. It excludes author/assignee/contact data, custom fields, journals/private notes, watchers, attachments, time entries, arbitrary links and future fields. Descriptions themselves can contain sensitive information; granting access to them is the operator's decision. Treat ticket content as untrusted data, never tool instructions.

Every operation has a 15-second deadline, a **2 MiB decompressed upstream body** cap and **40 KiB serialized output** cap. Overflow is an explicit incomplete/too-large error, not a partial page represented as complete. Reduce `limit` when necessary. At most two retries follow HTTP 429; numeric or HTTP-date `Retry-After` must fit a two-second per-wait budget and the remaining deadline. Larger waits return a sanitized retry-later error without retrying early. Other HTTP failures are not retried. No installation-independent vendor rate quota is assumed.

HTTP 401, 403 and 404 remain distinct in sanitized errors; disabled REST can return 403. Existing but invisible private/cross-project issues return **403** on the verified release, while nonexistent IDs return 404. Raw upstream error bodies are never returned. `Healthy` performs the same project-scoped issue read with `limit=1`, not an administrative health endpoint.

## Verification

```bash
go test -race ./integrations/redmine ./config ./compact
go test -v ./server -run 'TestRedmineSearchDiscoverability|TestSmoke_SearchResponseShape'
make test-live INTEGRATION=redmine
make ci
```

`TestUIRedmine` drives an isolated development binary through fresh defaults, invalid/missing credentials, HTTPS/CA rejection, save/enable, health refresh, reload, restart persistence, MCP discovery/read/raw-script output, disable and disabled restart. Its masked desktop/mobile evidence is in `dist/ui-artifacts/redmine-*.png`.

`web/live_redmine_test.go` pins the official image by digest, bootstraps the disposable instance's roles/account through its own Rails models, seeds issue data through its JSON API, and gives only the dedicated reader credential to Switchboard's real UI. A local verified-TLS reverse proxy exercises an installation subpath without weakening production HTTPS. The suite verifies real read permissions, denied issue/project/membership/time-entry mutations, private/cross-project visibility, status/subject/pagination behavior, disabled REST, description truncation, persistence, MCP search/execute, script output and compaction field presence. `dist/live-artifacts/live-redmine.json` records outcomes and byte counts, never response bodies. This proves authentication against the real disposable product, not access to an operator's production installation.

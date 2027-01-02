# GLPI computer inventory

Switchboard supports the legacy REST API in **GLPI 12.0.0** through two read-only tools:

| Tool | Purpose |
|---|---|
| `glpi_list_computers` | Start here: one computer inventory page, optionally using GLPI name text search |
| `glpi_get_computer` | Inspect an exact positive computer ID discovered in a page |

This is not a generic ITSM API wrapper. There are no ticket, personnel, financial, network, software, relationship, document, history, attachment, plugin or management tools. Other GLPI releases and the separate OAuth/high-level API are not verified.

## Prepare a least-privilege account

1. Create a dedicated non-admin user and one custom **standard-interface** profile. Grant **Computer Read only** (`computer=1`). All other resource permissions, including ticket/helpdesk, notes, configuration, profiles, users, financial data, plugins, create, update, delete and purge, must be zero. Do not use Observer, Technician, Administrator or Super-Admin.
2. Assign that account exactly this one profile, non-recursively, to exactly one approved entity. Remove default, secondary and dynamic assignments. Set this sole profile and entity as the account defaults. Record their numeric IDs; entity `0` is allowed.
3. Enable the legacy API and external user-token login in the installation. Generate the dedicated user's API token through authorized administration. Password login and token creation are not part of this adapter.
4. Optionally configure a dedicated API client and App-Token with an appropriate source-IP restriction. App-Token identifies an API client, **not** a read-only permission scope.
5. Use a trusted HTTPS installation URL, including any fixed installation subpath but not `/apirest.php`. TLS verification is mandatory. An optional PEM CA certificate adds trust for a private deployment; literal `\n` is accepted. Redirects are never followed.
6. Open **Integrations → GLPI**, fill the fields below, enable, save and require **Connected**. Verify that the account has only the intended inventory visibility. Rotate and revoke tokens externally.

| Credential | Environment variable | Required |
|---|---|---|
| `base_url` | `GLPI_BASE_URL` | Yes, HTTPS installation URL |
| `user_token` | `GLPI_USER_TOKEN` | Yes, dedicated restricted user token |
| `app_token` | `GLPI_APP_TOKEN` | No |
| `profile_id` | `GLPI_PROFILE_ID` | Yes, positive numeric custom profile ID |
| `entity_id` | `GLPI_ENTITY_ID` | Yes, nonnegative numeric entity ID |
| `ca_cert` | `GLPI_CA_CERT` | No, PEM CA certificate |

The integration is disabled by default. Lazy session initialization verifies `getMyProfiles`, `getActiveProfile` and `getActiveEntities` before reading inventory. A mismatched profile, additional nonzero/unknown resource grant, multiple entity assignments or recursive context fails closed. It never switches profiles or entities automatically. Session initialization is synchronized and cached for at most five minutes; an explicit expired-session error permits one reinitialization and replay. Shutdown, reconfiguration and cache retirement attempt short-deadline session cleanup.

These checks are defense in depth, not a universal audit of future permissions or plugins. Only independently reviewed deployments with the documented single-profile contract are supported. A Computer Read token can expose broader computer inventory fields through direct upstream calls outside Switchboard. The output allowlist does not constrain a leaked token. Operators must accept that residual visibility, isolate API access and remove unsupported plugin/profile assignments. Authentication bookkeeping, personal/session housekeeping and session creation/cleanup can change upstream state; “read-only” describes inventory/ITSM management, not an absence of every server-side side effect.

## Output and limits

Every output path, including scripts and raw results, first projects to `id`, `name`, `serial`, `otherserial` (inventory tag), `states_id`, `locations_id`, `computermodels_id`, `entities_id`, `date_mod` and `truncated`. Reference IDs are not expanded. Strings are limited to 256 characters with explicit truncation. An entity mismatch or malformed required identity/reference rejects the entire result. No contact, comments, UUID, credentials or unknown fields are returned.

- One upstream data page per call; no crawling or automatic fanout.
- `limit`: default 20, range 1–50. `offset`: default 0, range 0–10000.
- Optional `name_search`: at most 128 characters, mapped only to `searchText[name]`; GLPI text search is not exact matching.
- Lists use ascending numeric ID order, nondeleted computers and disabled dropdown/HATEOAS expansions.
- `Content-Range` provides `total`, `has_more` and `next_offset` only when valid and consistent with the returned page. Missing/invalid metadata means `pagination_known=false`, not completeness. A full unknown page provides a possible `next_offset`; continuation is not proof of more rows. A continuation beyond offset 10000 returns `pagination_limited=true` and `next_offset=null`, while preserving known `has_more` and `total` values; the cap is not proof of completeness. Concurrent updates can shift offset pages.
- A range-exceeded error is an error, not an empty successful page. Hidden/forbidden assets and missing IDs are actionable errors, not proof of absence.
- Overall calls have a 15-second deadline, decoded bodies are capped at 2 MiB, and projected results must remain below 40 KiB. Overflow fails explicitly.
- Installation rate limits are not a universal vendor quota. HTTP 429 surfaces a sanitized bounded Retry-After duration without automatic retry storms. Permission errors, HTML errors and redirects never expose upstream bodies or credentials.

## Acceptance

`TestUIGLPI` drives the isolated real Switchboard binary through fresh credential fields, invalid and missing tokens, save/enable, connected health, desktop/mobile capture, restart persistence, MCP discovery/read and disable. TLS fixture success is not production authentication evidence.

`make test-live INTEGRATION=glpi` starts official GLPI 12.0.0 and MariaDB images pinned by digest, seeds computer inventory through the product API, provisions a dedicated computer-only profile and account, and verifies denied management operations and out-of-entity reads. The browser enters only the restricted credential, restarts, then exercises both tools through MCP and scripts, validating every compaction field. Its TLS loopback proxy wraps the disposable product's HTTP listener; it does not replace the product with a response fixture. Evidence is written under `dist/live-artifacts/` without credentials or response bodies.

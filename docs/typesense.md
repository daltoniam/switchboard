# Typesense keyword diagnostics

The native `typesense` integration targets Typesense **30.2** with three read-only operations. It helps diagnose an existing collection's missing keyword results without indexing, exporting documents, changing configuration or running semantic models.

| Tool | Purpose |
|---|---|
| `typesense_list_collections` | Start with approved collection names and document counts. |
| `typesense_get_collection` | Inspect the exact collection's schema and approve indexed string fields for keyword search. |
| `typesense_search_documents` | Return ranked document IDs and optional integer text-match scores, never document contents or highlights. |

## Configure

An operator must provision a dedicated, expiring API key externally. Grant **exactly** `collections:list`, `collections:get`, and `documents:search`, restricted to explicit approved collection names. Do not use a bootstrap/admin key, wildcard or regular-expression collection scope, document get/export permissions, mutations or key-management actions. A search-only key cannot inspect schemas. Configure finite expiration and rotation; delete the key to revoke it. The adapter neither provisions nor refreshes keys.

Open **Integrations > Typesense**, enter the credentials, enable and save:

| Field | Environment override | Meaning |
|---|---|---|
| `base_url` | `TYPESENSE_BASE_URL` | Trusted HTTPS origin; no installation path, URL credentials, query or fragment. |
| `api_key` | `TYPESENSE_API_KEY` | Dedicated expiring key with only the three read actions above. |
| `collections` | `TYPESENSE_COLLECTIONS` | Required comma-separated literal allowlist, at most 100 unique names. Supported names contain 1..128 ASCII letters, digits, underscores or hyphens. |
| `ca_cert` | `TYPESENSE_CA_CERT` | Optional PEM CA certificate; literal `\n` is accepted. Certificate and hostname verification remain mandatory. |

All requests use `X-TYPESENSE-API-KEY`; credentials are never query parameters. Redirects and caller-selected URLs, headers and arbitrary API parameters are rejected. A **Connected** badge proves a bounded authenticated collection-list read succeeded, not that every action, collection or effective permission is correct. Correct 401/403 failures externally; do not escalate to administrator.

### Credential residuals

The local allowlist and projected output do not constrain a stolen key. The same key can search full documents outside Switchboard. Typesense warns that joined searches can read referenced collections even when those collections cannot be searched directly. Approve that exposure explicitly, or use isolated collections without sensitive references. Enumeration behavior must be verified on the deployment; local filtering is not proof of upstream isolation. The live test verifies out-of-scope exact/search denial and absence of unapproved names in adapter output.

## Keyword-only workflow

1. Discover an approved name with `typesense_list_collections`.
2. Call `typesense_get_collection` for that name.
3. Within **60 seconds**, call `typesense_search_documents` with 1..5 simple indexed `string` or `string[]` field names from that schema. Repeat schema discovery after expiry, reconfiguration or restart. Only fields in the returned schema prefix are approved (at most 200 entries, further limited by the encoded response budget).

Schema approval is necessary because Typesense can automatically invoke an embedding model when an embedding field appears in `query_by`, even without `vector_query`. Unknown, object, nested, unindexed and vector fields are refused locally. Schema discovery and each search remain separate, single-page requests; no hidden schema fetch or fanout occurs. Operators must keep schema types stable during the short diagnostic window; local approval is not an atomic upstream schema lock.

Queries must be nonblank and at most 256 Unicode characters. Native Typesense query operators are not exposed: the adapter rejects every ASCII hyphen (`-`), double quote (`"`) and asterisk (`*`) before any request, including escaped forms. This deliberately rejects hyphenated words as well as exclusion, quoted-phrase and wildcard syntax; use ordinary unquoted words instead. Accepted text is sent unchanged, not rewritten or escaped into a different query. The adapter sends only `q`, `query_by`, `page`, `per_page`, and fixed `include_fields=id`, `highlight_fields=none`, `enable_highlight_v1=false`, `search_cutoff_ms=2000`. No filters, joins, aliases, facets, sorting, vectors, conversation models, multi-search or document dereferencing are exposed. Upstream keyword tokenization, typo tolerance and ranking still apply. The cutoff is best effort, not a server CPU/cancellation guarantee; a returned `search_cutoff=true` means results may be incomplete.

## Paging and output

Collection listing always sends a positive `limit` (default 20, maximum 50), `offset` (0..10000) and `exclude_fields=fields`. It filters one upstream page locally. `scanned_this_page` is the unfiltered page size and `returned` is the approved count. A full upstream page sets `continuation_possible=true`; follow a nonnegative `next_offset` as a possible continuation, not a guaranteed total. **`next_offset=-1`** means no supported continuation. `offset_limit_reached=true` distinguishes the local ceiling from a short terminal page. Empty approved pages may still have a next offset. The sentinel survives compaction, unlike a null scalar.

Schema responses include name, document count, optional default sorting field and field name/type/facet/sort/optional/index. False values remain false; absent/null flags remain null in raw output and may be omitted by normal compaction. The longest complete field prefix that fits both 200 fields and the 40 KiB encoded response budget is returned. `total_fields` preserves the upstream count, and `schema_truncated=true` signals omission due to either limit; truncation never shortens a field's text. No metadata, reference destinations, embedding/provider settings or unknown future attributes are retained.

Search uses page 1..100 and per-page 1..20 (default 10). Results preserve found count, page, requested page size and optional timing/cutoff. Missing IDs or scores are not invented; scores retain their integer precision in adapter JSON. Empty arrays remain explicit in compacted output. IDs and schema text are untrusted data, never URLs to follow.

Each operation has a 15-second overall deadline, 2 MiB decompressed upstream ceiling and 40 KiB projected-output ceiling. Oversized or invalid responses fail explicitly instead of silently clipping pages. A schema's declared truncation is the only partial field-list result. Rate-limit errors return a sanitized numeric/HTTP-date `Retry-After` suggestion in whole seconds, rounded up for dates without shortening the server's delay. Numeric delays must fit a signed 64-bit integer; missing, invalid, negative or overflowing values report zero seconds. No automatic retry or server-level retry loop is enabled. Other HTTP statuses are distinct and errors never echo upstream bodies, credentials or URLs.

## Verification

The adapter uses `net/http` and minimal typed DTOs without new dependencies. It decodes upstream JSON once and projects before normal, raw/script and compacted output. Unit tests cover dispatch/access parity, lifecycle and TLS, request shape, scope, schema approval, pagination, truncation, errors, byte limits, deadlines, exact integer scores and secret-sentinel removal.

`TestUITypesense` drives a real isolated Switchboard binary with Chromium through fresh credential fields, invalid/missing keys, save/enable, health, restart persistence, normal/raw-script discovery and execution, disable and masked desktop/mobile evidence. Browser fixtures do not prove production authentication.

`make test-live INTEGRATION=typesense` runs the official image pinned to `typesense/typesense:30.2@sha256:610f2d34b1f93d00762869da2c67736775e5798d19a2c8b91b014b8a0cc1e110`. It seeds real collections/documents and creates a separate expiring read key; only that key reaches the setup UI. It proves the three reads, real schema/search validation, expired/invalid/revoked credentials, out-of-scope reads and denied document get/export/create/update/delete, collection create/delete and key administration. All tools run through MCP and raw scripts with compaction field checks. Empty search output is additionally checked directly and through compaction, because the shared live harness requires each nested spec field to match a nonempty result in every catalog case. TLS terminates at a test-local proxy to the loopback-bound product container. This proves disposable-container authentication, not a production account.

Evidence: `dist/ui-artifacts/typesense-{desktop,mobile}.png`, `dist/live-artifacts/live-typesense-{desktop,mobile}.png`, and `dist/live-artifacts/live-typesense.json`. The live summary records only outcomes, sizes and verification flags, not response bodies or credentials.

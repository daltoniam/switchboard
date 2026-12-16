# Integration UI acceptance gate

Every new integration must be configurable from a fresh local Web UI, not only through a hand-written config file. Orca integration automations must load the repository's `add-integration` and `pr-shepherd` skills and complete this gate before declaring a PR ready. Never merge from an automation.

## Commands

```bash
make ui-install
make test-ui
make ci
```

On Linux, install Chromium's system dependencies with `make ui-install UI_INSTALL_ARGS=--with-deps`. The Playwright Go module (`github.com/mxschmitt/playwright-go`) pins the driver/browser version and downloads the matching npm `playwright-core` release plus its own Node.js runtime, so no system Node.js is required. Keep it current: each Playwright release only supports the Linux distributions that existed when it shipped, so a GitHub runner image upgrade (for example to Ubuntu 26.04) needs a matching Playwright Go upgrade.

`make ci` includes `test-ui`. Ordinary `go test ./...` skips the opt-in UI tests so unit tests do not require a browser. The explicit UI target builds the development binary, sets `SWITCHBOARD_UI_BINARY`, and fails on missing drivers, Chromium, server startup, assertions, or browser errors. GitHub Actions runs a separate `ui` job with Chromium installed. Repository administrators should require the `ui` check in branch protection; adding a workflow does not change remote protection rules.

## Isolation and evidence

The binary lifecycle test starts an actual development binary on an ephemeral loopback port with a temporary `HOME` and `XDG_CONFIG_HOME`. Its environment is allowlisted: host credential variables cannot override fixture credentials. The provider is a local HTTP fixture. Browser contexts are fresh, servers are stopped before temporary directories are removed, and no host configuration or browser profile is copied.

Screenshots are written to `dist/ui-artifacts/`, with all input fields masked. CI uploads them under the tested commit SHA with seven-day retention. Never upload config files, raw DOM snapshots, traces, request bodies, or logs containing credentials. Ordinary password inputs currently contain their saved value in the DOM; password masking alone is not artifact redaction.

The baseline tests cover:

- Fresh integration listing, detail navigation, text/password credential inputs.
- Save, enable, valid/invalid/missing credentials, and configuration persistence across process restarts.
- Read-only MCP discovery followed by execution against the same configured server.
- Health refresh, disable, list state, and exclusion from default MCP discovery.
- Desktop and narrow-viewport screenshot evidence.
- Named identity add/edit/delete and blank-secret preservation without rendering identity secrets.
- Mocked OAuth sign-in, reauthorization, cancellation, and token-exchange errors without visiting a real identity provider.

## Requirements for each new adapter

The baseline examples are not coverage for an arbitrary new integration. Add a `TestUI<Integration>` test in `web/` using the helpers in `web/ui_test.go`. It must run under `make test-ui` and use local mock providers. Assert the actual default credential keys, placeholders, optional labels, setup routing, tool count, and authentication behavior for the new integration. Missing defaults must fail on a fresh install. Do not pre-seed credentials just to make fields appear.

For basic-token integrations, model the real-binary lifecycle test. For custom setup, OAuth, and named identities, add the integration-specific browser flows and retain existing handler tests. Include persistence and MCP discovery/execute verification for the new adapter, not just the shared examples. Intentional auth failures must assert the visible error state, not merely a successful save redirect.

## Live acceptance against the real product

Fixture-backed tests prove the UI and the contract the adapter author wrote down. They cannot prove the product answers that way. `make test-live INTEGRATION=<name>` closes that gap:

1. The spec's `Provision` starts the real product (a container image pinned by digest), seeds known data through the product's own API, and returns least-privilege credentials.
2. The development binary starts in the same isolated sandbox as `make test-ui`. Chromium enters the credentials on the real setup page, enables the integration, saves, and requires a `Connected` health badge. The server restarts and the badge must persist.
3. Every case runs through MCP `search` then `execute`, asserting seeded values in the response.
4. Every read case runs again as a script (raw output, no compaction). Each `compact.yaml` field must match something in that raw response, so a stale field name that strips data from every LLM response fails the run.
5. Masked desktop and mobile screenshots and `live-<name>.json` (outcomes and byte counts only, never response bodies) are written to `dist/live-artifacts/`.

Specs live in `web/live_<name>_test.go` and register from `init()`. `TestLiveSpecs_Coverage` runs in ordinary `go test` without Docker and fails when any tool lacks a declared `Access`, has neither a case nor a skip reason, or when a `liveSandbox` spec runs a tool that is not `AccessRead`. Container specs may exercise writes because the provider is disposable. `TestLive` itself only runs when `SWITCHBOARD_LIVE=1`, which `make test-live` sets; it needs the Docker CLI.

When a server log or container log is shown after a failure, it is only for `liveContainer` specs, whose credentials are disposable.

On pull requests and pushes to `main`, the `live-integration` workflow runs `scripts/live-targets.sh` to choose specs: changed integrations and their specs, or every spec when shared code (root Go files, `server/`, `config/`, `cmd/`, `web/*.go`, the harness, `go.mod`) changes. A new `integrations/<name>/` directory without `web/live_<name>_test.go` fails the job. The job holds no secrets and uploads `dist/live-artifacts/` as masked evidence.

CI builds the server, Go test binary and Playwright installer once. Up to six runners share those binaries. Each runner starts at most two integrations at a time, with a separate 20-minute timeout for each. A failure leaves the other tests running. Each runner uploads its own masked evidence, and the required `live-integration` check waits for every runner.

## Orca browser walkthrough

In addition to repeatable tests, the automation must drive the new integration's actual local UI using Go Playwright, agent-browser, or Chrome DevTools. Playwright is already available and is the default; no additional CLI dependency is required. If using agent-browser, pin its version and load its installed workflow instructions. Never attach to a personal browser session.

Use a fresh sandbox with both `HOME` and `XDG_CONFIG_HOME`, an allowlisted server environment, a unique loopback port, and fixture credentials. Build before changing the runtime environment. Never use the host daemon, default host config, or copied personal credentials. Confirm the server URL belongs to the current worktree before filling any form. Register shutdown and browser cleanup before starting the walkthrough.

Exercise list -> setup/detail -> enter credentials -> save -> verify health -> reload -> restart -> verify persistence -> discover and execute a safe read -> disable. Inspect desktop and narrow-viewport screenshots for clipped inputs, overlapping controls, unreadable errors, and broken navigation. Check JavaScript errors and unexpected failed network requests. Turn discoveries into regression tests; do not waive them because unit tests pass.

With explicit dedicated test credentials, additionally perform live sign-in through the UI and a read-only MCP smoke test. Never automate MFA bypass or use a personal identity-provider profile. If credentials are unavailable, record **Live authentication: unverified**. Mock-backed UI verification is still mandatory and must pass; do not claim that mock success proves a production provider works.

## Completion evidence

The automation's PR test plan must include:

- Exact head SHA and successful `make ci` / `make test-ui` results.
- New integration browser test name and tested setup/auth scenarios.
- Local development URL, browser driver, desktop/mobile evidence paths, and console/network findings.
- MCP search/read result and whether it used fixtures or dedicated live credentials.
- Explicit live-auth status and any external blocker.

Re-run and replace evidence after changing the PR head. Missing browser infrastructure, missing integration-specific tests, or a skipped UI lane is a blocker, not a passing result. Remote CI and review remain required under the PR shepherd's exact-head contract.

## Automation prompt requirement

Include this in the Orca new-integration automation prompt:

> Load the repository add-integration and pr-shepherd skills. Follow docs/integration-ui-testing.md. Add integration-specific browser acceptance coverage, run make ui-install when necessary, and pass make test-ui and make ci. Drive the new integration's isolated local Web UI and inspect desktop/mobile evidence. Verify save, health, restart persistence, and read-only MCP discovery/execute. Report fixture versus live authentication separately. Bind evidence to the exact PR head. Do not declare completion with a skipped browser gate, and never merge.

The automation definition is managed by Orca, not by files in this repository. Apply the prompt through the running Orca CLI/UI; do not edit its application-state JSON directly.

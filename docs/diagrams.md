# Mermaid diagrams (`display_mermaid`)

`display_mermaid` is a native MCP tool. Agents call it directly, alongside `search` and `execute`. It is not an integration tool, so it does not go through `execute`. Switchboard checks the Mermaid text, renders it to a PNG, saves a copy in its history, and delivers the image the way the agent asked.

## Tool

| Argument | Required | Values |
|----------|----------|--------|
| `mermaid` | yes | Mermaid text, without code fences (up to 100 KB) |
| `output` | no | `open` (default): open the PNG in the user's image viewer. `inline`: return the PNG to the agent as MCP image content. `url`: return a link to the copy Switchboard serves |
| `theme` | no | `auto` (default): follow the host's light/dark setting. Or `light` or `dark` |
| `title` | no | Label shown in the history |

A successful call returns JSON text: `{id, output, theme, width, height}`, plus `opened` and `path` for `open` and `url` for `url`. `inline` also returns an `image/png` content block.

Invalid Mermaid returns `isError: true` with the parser's message and line number, for example `invalid mermaid diagram (line 3): Parse error on line 3: ...`. Invalid diagrams are not saved. Argument errors (empty text, unknown `output`/`theme`) look the same. `url` is refused in `--stdio` mode, because the web UI is not running.

## Rendering

- `diagram.ChromiumRenderer` loads the bundled `mermaid.min.js` ([diagram/assets](../diagram/assets), mermaid 12.4.1, MIT, gzip-embedded) into a tab of the shared headless Chromium (the same lazy `BrowserService` Amazon uses). The tab stays open between renders, so mermaid.js loads only once. Renders run one at a time.
- `mermaid.parse` validates the text, then `mermaid.render` produces SVG, with `securityLevel: "strict"`. The SVG is drawn at 2× (capped at 8000 px on the longest side) on a solid background (`#ffffff` light, `#1e1e1e` dark), and the frame is captured with `BrowserPage.ScreenshotElement`.
- A render times out after 30 s. A timeout or browser failure closes the tab, and the next call opens a fresh one.
- Chromium must be installed: `go run github.com/mxschmitt/playwright-go/cmd/playwright install chromium` (or `make ui-install`). If it is missing, the tool error says so.

### Light/dark detection (`theme: auto`)

| OS | Source |
|----|--------|
| macOS | `defaults read -g AppleInterfaceStyle` (`Dark`) |
| Windows | `HKCU\...\Themes\Personalize\AppsUseLightTheme` (`0x0` = dark) |
| Linux/BSD | XDG desktop portal `org.freedesktop.appearance color-scheme` over `dbus-send`, then `gsettings` `color-scheme`, then `gtk-theme`, then `$GTK_THEME` |

When none of these give an answer, the light theme is used. Daemons (systemd user services, launchd) need the session's D-Bus/display environment for detection and for opening a viewer.

## Opening

`open` starts `xdg-open` (Linux/BSD), `open` (macOS), or `rundll32 url.dll,FileProtocolHandler` (Windows) in its own session and does not wait for it. The **Open PNGs with** setting replaces that command. It is split like a shell command line, and the PNG path replaces `{file}` or is added at the end. Examples: `eog`, `open -a Preview`, `feh --scale-down {file}`. If the viewer fails to start, the diagram is still saved, and the error includes its path.

## History and settings

- Files live in `~/.config/switchboard/diagrams/` as `<id>.png` plus `<id>.json` (metadata and source). IDs are UUIDv7.
- **Web UI:** `/diagrams` lists the history, newest first, and holds the settings form. `/diagrams/{id}` shows the image, metadata, and source, with Open, Download, and Delete. `/diagrams/{id}/image.png` serves the PNG; this is the link the `url` output returns.
- **Retention:** saved in `config.json` under `diagrams`: `{"keep_forever": bool, "retention_days": int, "open_command": string}`. The default is 30 days. Pruning runs at startup, hourly, after each render, and when settings are saved.
- **Safety:** settings, open, and delete posts must be same-origin. The open command runs programs on the host. So changing it, or re-opening a diagram from the UI, also requires a loopback client that addressed a loopback host (no remote machines, no DNS rebinding).

## Code map

| Path | Role |
|------|------|
| `diagram/diagram.go` | Types, `Renderer`/`Opener` ports, `ValidationError`/`RequestError` |
| `diagram/service.go` | `Service.Display`, `Open`, `Prune`, `StartPruner` |
| `diagram/store.go` | File store |
| `diagram/chromium.go`, `diagram/assets/*.js` | Browser renderer and page scripts |
| `diagram/appearance.go`, `diagram/opener.go` | Host theme detection, viewer launch |
| `server/diagram_tool.go` | MCP tool (`server.WithDiagrams`) |
| `web/diagrams.go`, `web/templates/pages/diagrams.templ` | History pages |
| `cmd/server/main.go` | Wiring (base URL, pruner, shared browser) |

Tests: `go test ./diagram ./server ./web -run 'Diagram|Mermaid'`. `TestChromiumRenderer_*` renders with real Chromium and skips when it is not installed (set `SWITCHBOARD_DIAGRAM_ARTIFACTS=<dir>` to keep the PNGs). `TestUIDiagrams` (in `make test-ui`) runs the built binary end to end: settings, all three outputs, history, delete, and restart persistence.

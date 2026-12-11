package web

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/diagram"
	"github.com/daltoniam/switchboard/web/templates/pages"
)

const (
	diagramsPath     = "/diagrams"
	maxRetentionDays = 36500
)

// WithDiagrams enables the diagram history pages backed by svc.
func WithDiagrams(svc *diagram.Service) Option {
	return func(w *WebServer) { w.diagrams = svc }
}

func (w *WebServer) registerDiagramRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /diagrams", w.handleDiagrams)
	mux.HandleFunc("POST /diagrams/settings", w.handleDiagramSettingsSave)
	mux.HandleFunc("GET /diagrams/{id}", w.handleDiagramDetail)
	mux.HandleFunc("GET /diagrams/{id}/image.png", w.handleDiagramImage)
	mux.HandleFunc("POST /diagrams/{id}/open", w.handleDiagramOpen)
	mux.HandleFunc("POST /diagrams/{id}/delete", w.handleDiagramDelete)
}

func diagramDetailPath(id string) string {
	return diagramsPath + "/" + url.PathEscape(id)
}

func redirectDiagrams(rw http.ResponseWriter, r *http.Request, path, key, message string) {
	http.Redirect(rw, r, path+"?"+key+"="+url.QueryEscape(message), http.StatusSeeOther)
}

func diagramSummary(rec diagram.Record) pages.DiagramSummary {
	kind := diagramKind(rec.Source)
	title := rec.Title
	if title == "" {
		title = kind
	}
	local := rec.CreatedAt.Local()
	return pages.DiagramSummary{
		ID:         rec.ID,
		Title:      title,
		Kind:       kind,
		Theme:      string(rec.Theme),
		Created:    local.Format("Jan 2, 2006 15:04"),
		CreatedISO: rec.CreatedAt.UTC().Format(time.RFC3339),
		Width:      rec.Width,
		Height:     rec.Height,
		ImageURL:   diagram.ImagePath(rec.ID),
		DetailURL:  diagramDetailPath(rec.ID),
	}
}

// diagramKind returns the diagram's first meaningful line (its type, such
// as "flowchart LR"), skipping front matter, directives, and comments.
func diagramKind(source string) string {
	inFrontMatter := false
	inDirective := false
	for i, line := range strings.Split(source, "\n") {
		line = strings.TrimSpace(line)
		if line == "---" && (i == 0 || inFrontMatter) {
			inFrontMatter = !inFrontMatter
			continue
		}
		if inFrontMatter {
			continue
		}
		if inDirective || strings.HasPrefix(line, "%%{") {
			inDirective = !strings.Contains(line, "}%%")
			continue
		}
		if line == "" || strings.HasPrefix(line, "%%") {
			continue
		}
		const maxLen = 60
		count := 0
		for index := range line {
			if count == maxLen {
				return line[:index] + "…"
			}
			count++
		}
		return line
	}
	return "Mermaid diagram"
}

func defaultOpenerName() string {
	name, _, err := diagram.OpenCommand(runtime.GOOS, "", "")
	if err != nil {
		return "system default"
	}
	return name
}

func (w *WebServer) handleDiagrams(rw http.ResponseWriter, r *http.Request) {
	cfg := w.services.Config.Get().Diagrams
	data := pages.DiagramsData{
		KeepForever:   cfg.KeepForever,
		RetentionDays: cfg.RetentionDays,
		OpenCommand:   cfg.OpenCommand,
		DefaultOpener: defaultOpenerName(),
		StoreDir:      diagram.DefaultDir(),
	}
	if data.RetentionDays <= 0 {
		data.RetentionDays = mcp.DefaultDiagramRetentionDays
	}
	page := w.pageData(r, "Diagrams", diagramsPath)
	if w.diagrams != nil {
		data.StoreDir = w.diagrams.Store().Dir()
		records, err := w.diagrams.Store().List()
		if err != nil {
			page.FlashError = "Could not read diagram history: " + err.Error()
		}
		for _, rec := range records {
			data.Diagrams = append(data.Diagrams, diagramSummary(rec))
		}
	}
	rw.Header().Set("Cache-Control", "no-store")
	_ = pages.Diagrams(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleDiagramSettingsSave(rw http.ResponseWriter, r *http.Request) {
	if !sameOriginForm(r) {
		http.Error(rw, "Same-origin request required", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		redirectDiagrams(rw, r, diagramsPath, "error", "Invalid form data.")
		return
	}
	keepForever := r.FormValue("retention") == "forever"
	days := mcp.DefaultDiagramRetentionDays
	if raw := strings.TrimSpace(r.FormValue("retention_days")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxRetentionDays {
			redirectDiagrams(rw, r, diagramsPath, "error", fmt.Sprintf("Days must be a whole number from 1 to %d.", maxRetentionDays))
			return
		}
		days = parsed
	}
	openCommand := strings.TrimSpace(r.FormValue("open_command"))
	if openCommand != "" {
		if _, err := diagram.SplitCommand(openCommand); err != nil {
			redirectDiagrams(rw, r, diagramsPath, "error", "Open command: "+err.Error()+".")
			return
		}
	}
	w.configMu.Lock()
	err := mcp.UpdateConfig(w.services.Config, func(cfg *mcp.Config) error {
		if openCommand != cfg.Diagrams.OpenCommand && !localBrowserRequest(r) {
			return errors.New("the open command can only be changed from a browser on this computer")
		}
		cfg.Diagrams = mcp.DiagramsConfig{
			KeepForever:   keepForever,
			RetentionDays: days,
			OpenCommand:   openCommand,
		}
		return nil
	})
	w.configMu.Unlock()
	if err != nil {
		redirectDiagrams(rw, r, diagramsPath, "error", "Failed to save: "+err.Error())
		return
	}
	message := "Diagram settings saved."
	if w.diagrams != nil {
		removed, err := w.diagrams.Prune()
		if err != nil {
			log.Printf("diagram: prune after settings change: %v", err)
		}
		if removed > 0 {
			message = fmt.Sprintf("Diagram settings saved. Removed %d older diagram(s).", removed)
		}
	}
	redirectDiagrams(rw, r, diagramsPath, "success", message)
}

func (w *WebServer) diagramRecord(rw http.ResponseWriter, r *http.Request) (diagram.Record, bool) {
	if w.diagrams == nil {
		http.NotFound(rw, r)
		return diagram.Record{}, false
	}
	rec, err := w.diagrams.Store().Get(r.PathValue("id"))
	if errors.Is(err, diagram.ErrNotFound) {
		http.NotFound(rw, r)
		return diagram.Record{}, false
	}
	if err != nil {
		http.Error(rw, "Could not read diagram", http.StatusInternalServerError)
		return diagram.Record{}, false
	}
	return rec, true
}

func (w *WebServer) handleDiagramDetail(rw http.ResponseWriter, r *http.Request) {
	rec, ok := w.diagramRecord(rw, r)
	if !ok {
		return
	}
	summary := diagramSummary(rec)
	expires := "Never (kept forever)"
	if days := w.services.Config.Get().Diagrams.EffectiveRetentionDays(); days > 0 {
		expires = rec.CreatedAt.Add(time.Duration(days) * 24 * time.Hour).Local().Format("Jan 2, 2006 15:04")
	}
	data := pages.DiagramDetailData{
		Diagram: summary,
		Source:  rec.Source,
		Output:  string(rec.Output),
		Size:    formatBytes(rec.Bytes),
		Expires: expires,
	}
	page := w.pageData(r, summary.Title, diagramsPath)
	rw.Header().Set("Cache-Control", "no-store")
	_ = pages.DiagramDetail(page, data).Render(r.Context(), rw)
}

func formatBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

func (w *WebServer) handleDiagramImage(rw http.ResponseWriter, r *http.Request) {
	if w.diagrams == nil {
		http.NotFound(rw, r)
		return
	}
	path, err := w.diagrams.Store().PNGPath(r.PathValue("id"))
	if err != nil {
		http.NotFound(rw, r)
		return
	}
	rw.Header().Set("Content-Type", "image/png")
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	http.ServeFile(rw, r, path)
}

func (w *WebServer) handleDiagramOpen(rw http.ResponseWriter, r *http.Request) {
	if !sameOriginForm(r) || !localBrowserRequest(r) {
		http.Error(rw, "Local same-origin request required", http.StatusForbidden)
		return
	}
	rec, ok := w.diagramRecord(rw, r)
	if !ok {
		return
	}
	detail := diagramDetailPath(rec.ID)
	if err := w.diagrams.Open(r.Context(), rec.ID); err != nil {
		redirectDiagrams(rw, r, detail, "error", "Could not open the diagram: "+err.Error())
		return
	}
	redirectDiagrams(rw, r, detail, "success", "Opened the diagram on this computer.")
}

func (w *WebServer) handleDiagramDelete(rw http.ResponseWriter, r *http.Request) {
	if !sameOriginForm(r) {
		http.Error(rw, "Same-origin request required", http.StatusForbidden)
		return
	}
	rec, ok := w.diagramRecord(rw, r)
	if !ok {
		return
	}
	if err := w.diagrams.Store().Delete(rec.ID); err != nil {
		redirectDiagrams(rw, r, diagramDetailPath(rec.ID), "error", "Could not delete the diagram: "+err.Error())
		return
	}
	redirectDiagrams(rw, r, diagramsPath, "success", "Diagram deleted.")
}

// localBrowserRequest reports whether the request came from this computer
// and was addressed to a loopback host, which rules out other machines on
// the network and DNS rebinding.
func localBrowserRequest(r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(peer); ip == nil || !ip.IsLoopback() {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

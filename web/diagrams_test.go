package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/config"
	"github.com/daltoniam/switchboard/diagram"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubDiagramRenderer struct{}

func (stubDiagramRenderer) Render(context.Context, string, diagram.Theme) (*diagram.Rendered, error) {
	return &diagram.Rendered{PNG: []byte("\x89PNG\r\n\x1a\nstub"), Width: 320, Height: 200}, nil
}

type stubDiagramOpener struct{ paths, commands []string }

func (o *stubDiagramOpener) Open(_ context.Context, path, command string) error {
	o.paths = append(o.paths, path)
	o.commands = append(o.commands, command)
	return nil
}

type diagramWebFixture struct {
	web    *WebServer
	cfg    mcp.ConfigService
	svc    *diagram.Service
	opener *stubDiagramOpener
	now    *time.Time
}

func newDiagramWebFixture(t *testing.T) *diagramWebFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg, err := config.NewManager()
	require.NoError(t, err)
	now := time.Now()
	f := &diagramWebFixture{cfg: cfg, opener: &stubDiagramOpener{}, now: &now}
	f.svc = diagram.NewService(diagram.NewStore(t.TempDir()), stubDiagramRenderer{},
		func() mcp.DiagramsConfig { return cfg.Get().Diagrams },
		diagram.WithOpener(f.opener),
		diagram.WithAppearance(func(context.Context) diagram.Theme { return diagram.ThemeLight }),
		diagram.WithClock(func() time.Time { return *f.now }),
	)
	w, _, _ := setupTestWeb()
	w.services.Config = cfg
	w.diagrams = f.svc
	f.web = w
	return f
}

func (f *diagramWebFixture) display(t *testing.T, source, title string) diagram.Record {
	t.Helper()
	res, err := f.svc.Display(context.Background(), diagram.Request{Source: source, Title: title, Output: diagram.OutputInline})
	require.NoError(t, err)
	return res.Record
}

func (f *diagramWebFixture) serve(r *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	f.web.Handler().ServeHTTP(rr, r)
	return rr
}

func localForm(path string, form url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:3847"+path, strings.NewReader(form.Encode()))
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	return r
}

func TestDiagramsPage_ListsHistoryAndSettings(t *testing.T) {
	f := newDiagramWebFixture(t)
	first := f.display(t, "%% comment\nflowchart LR\n  A-->B", "")
	*f.now = f.now.Add(time.Minute)
	second := f.display(t, "sequenceDiagram\n  A->>B: hi", "Login <flow>")

	rr := f.serve(httptest.NewRequest(http.MethodGet, "/diagrams", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	doc, err := goquery.NewDocumentFromReader(rr.Body)
	require.NoError(t, err)

	assert.Contains(t, doc.Find(".page-title").Text(), "Diagrams")
	assert.Contains(t, doc.Text(), "2 diagrams")
	items := doc.Find("#diagram-history li")
	require.Equal(t, 2, items.Length())
	assert.Equal(t, "/diagrams/"+second.ID, items.Eq(0).Find("a").AttrOr("href", ""), "newest first")
	assert.Contains(t, items.Eq(0).Text(), "Login <flow>")
	assert.Equal(t, "/diagrams/"+second.ID+"/image.png", items.Eq(0).Find("img").AttrOr("src", ""))
	assert.Contains(t, items.Eq(1).Text(), "flowchart LR", "untitled diagrams use their type line")
	assert.Equal(t, "/diagrams/"+first.ID, items.Eq(1).Find("a").AttrOr("href", ""))

	_, daysChecked := doc.Find(`input[name="retention"][value="days"]`).Attr("checked")
	assert.True(t, daysChecked)
	assert.Equal(t, "30", doc.Find("#retention_days").AttrOr("value", ""))
	assert.Equal(t, "", doc.Find("#open_command").AttrOr("value", "x"))
	assert.Contains(t, doc.Find("#open_command").AttrOr("placeholder", ""), "System default")
	assert.Equal(t, "/diagrams", doc.Find(`[aria-current="page"]`).AttrOr("href", ""))
}

func TestDiagramsPage_EmptyWithoutService(t *testing.T) {
	w, _, _ := setupTestWeb()
	rr := httptest.NewRecorder()
	w.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/diagrams", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "No diagrams yet")

	for _, path := range []string{"/diagrams/0190b3c2-0000-7000-8000-000000000000", "/diagrams/0190b3c2-0000-7000-8000-000000000000/image.png"} {
		rr := httptest.NewRecorder()
		w.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusNotFound, rr.Code, path)
	}
}

func TestDiagramSettings_SavePersistsAndPrunes(t *testing.T) {
	f := newDiagramWebFixture(t)
	old := f.display(t, "graph TD", "old")
	*f.now = f.now.Add(10 * 24 * time.Hour)
	recent := f.display(t, "graph LR", "recent")

	rr := f.serve(localForm("/diagrams/settings", url.Values{
		"retention":      {"days"},
		"retention_days": {"7"},
		"open_command":   {"  open -a Preview  "},
	}))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "success=")
	assert.Contains(t, rr.Header().Get("Location"), url.QueryEscape("Removed 1 older diagram(s)."))

	require.NoError(t, f.cfg.Load())
	assert.Equal(t, mcp.DiagramsConfig{RetentionDays: 7, OpenCommand: "open -a Preview"}, f.cfg.Get().Diagrams)
	_, err := f.svc.Store().Get(old.ID)
	assert.ErrorIs(t, err, diagram.ErrNotFound)
	_, err = f.svc.Store().Get(recent.ID)
	assert.NoError(t, err)

	rr = f.serve(localForm("/diagrams/settings", url.Values{
		"retention":      {"forever"},
		"retention_days": {"7"},
		"open_command":   {"open -a Preview"},
	}))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.NoError(t, f.cfg.Load())
	assert.True(t, f.cfg.Get().Diagrams.KeepForever)
	assert.Zero(t, f.cfg.Get().Diagrams.EffectiveRetentionDays())

	rr = f.serve(httptest.NewRequest(http.MethodGet, "/diagrams", nil))
	doc, err := goquery.NewDocumentFromReader(rr.Body)
	require.NoError(t, err)
	_, foreverChecked := doc.Find(`input[name="retention"][value="forever"]`).Attr("checked")
	assert.True(t, foreverChecked)
	assert.Equal(t, "open -a Preview", doc.Find("#open_command").AttrOr("value", ""))
}

func TestDiagramSettings_RejectsBadInput(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(r *http.Request)
		form   url.Values
		status int
		want   string
	}{
		{name: "zero days", form: url.Values{"retention": {"days"}, "retention_days": {"0"}}, status: http.StatusSeeOther, want: "Days+must"},
		{name: "text days", form: url.Values{"retention": {"days"}, "retention_days": {"week"}}, status: http.StatusSeeOther, want: "Days+must"},
		{name: "unterminated quote", form: url.Values{"retention_days": {"30"}, "open_command": {`"eog`}}, status: http.StatusSeeOther, want: "Open+command"},
		{name: "cross site", form: url.Values{"retention_days": {"5"}}, mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, status: http.StatusForbidden},
		{
			name:   "command from another computer",
			form:   url.Values{"retention_days": {"30"}, "open_command": {"evil"}},
			mutate: func(r *http.Request) { r.RemoteAddr = "192.168.1.20:5000" },
			status: http.StatusSeeOther,
			want:   "this+computer",
		},
		{
			name:   "command through rebound DNS name",
			form:   url.Values{"retention_days": {"30"}, "open_command": {"evil"}},
			mutate: func(r *http.Request) { r.Host = "attacker.example:3847" },
			status: http.StatusSeeOther,
			want:   "this+computer",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newDiagramWebFixture(t)
			r := localForm("/diagrams/settings", tt.form)
			if tt.mutate != nil {
				tt.mutate(r)
			}
			rr := f.serve(r)
			require.Equal(t, tt.status, rr.Code)
			if tt.want != "" {
				assert.Contains(t, rr.Header().Get("Location"), "error=")
				assert.Contains(t, rr.Header().Get("Location"), tt.want)
			}
			assert.Equal(t, mcp.DiagramsConfig{}, f.cfg.Get().Diagrams, "nothing is saved")
		})
	}
}

func TestDiagramSettings_RemoteMayChangeRetentionKeepingCommand(t *testing.T) {
	f := newDiagramWebFixture(t)
	require.NoError(t, mcp.UpdateConfig(f.cfg, func(c *mcp.Config) error {
		c.Diagrams.OpenCommand = "eog"
		return nil
	}))
	r := localForm("/diagrams/settings", url.Values{"retention_days": {"9"}, "open_command": {"eog"}})
	r.RemoteAddr = "10.0.0.5:4000"
	rr := f.serve(r)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "success=")
	assert.Equal(t, mcp.DiagramsConfig{RetentionDays: 9, OpenCommand: "eog"}, f.cfg.Get().Diagrams)
}

func TestDiagramDetail_ImageOpenDelete(t *testing.T) {
	f := newDiagramWebFixture(t)
	rec := f.display(t, "flowchart TD\n  A --> B", "Pipeline")

	rr := f.serve(httptest.NewRequest(http.MethodGet, "/diagrams/"+rec.ID, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	doc, err := goquery.NewDocumentFromReader(rr.Body)
	require.NoError(t, err)
	assert.Contains(t, doc.Find(".page-title").Text(), "Pipeline")
	assert.Equal(t, "flowchart TD\n  A --> B", doc.Find("#diagram-source").Text())
	assert.Equal(t, "/diagrams/"+rec.ID+"/image.png", doc.Find("#diagram-image").AttrOr("src", ""))
	assert.Contains(t, doc.Text(), "320 × 200 px")

	rr = f.serve(httptest.NewRequest(http.MethodGet, "/diagrams/"+rec.ID+"/image.png", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "image/png", rr.Header().Get("Content-Type"))
	assert.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "\x89PNG\r\n\x1a\nstub", rr.Body.String())

	remote := localForm("/diagrams/"+rec.ID+"/open", nil)
	remote.RemoteAddr = "10.1.1.1:1234"
	assert.Equal(t, http.StatusForbidden, f.serve(remote).Code)
	assert.Empty(t, f.opener.paths)

	rr = f.serve(localForm("/diagrams/"+rec.ID+"/open", nil))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Contains(t, rr.Header().Get("Location"), "success=")
	require.Len(t, f.opener.paths, 1)

	crossSite := localForm("/diagrams/"+rec.ID+"/delete", nil)
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	assert.Equal(t, http.StatusForbidden, f.serve(crossSite).Code)

	rr = f.serve(localForm("/diagrams/"+rec.ID+"/delete", nil))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/diagrams?success="))
	assert.Equal(t, http.StatusNotFound, f.serve(httptest.NewRequest(http.MethodGet, "/diagrams/"+rec.ID, nil)).Code)
	assert.Equal(t, http.StatusNotFound, f.serve(httptest.NewRequest(http.MethodGet, "/diagrams/"+rec.ID+"/image.png", nil)).Code)
}

func TestDiagramKind(t *testing.T) {
	tests := map[string]string{
		"%%{init: {\n  \"theme\": \"dark\"\n}}%%\nflowchart LR": "flowchart LR",
		"flowchart LR\nA-->B":                             "flowchart LR",
		"---\ntitle: Hi\n---\n%% note\n\nsequenceDiagram": "sequenceDiagram",
		"   ":                         "Mermaid diagram",
		strings.Repeat("x", 80):       strings.Repeat("x", 60) + "…",
		"A" + strings.Repeat("界", 60): "A" + strings.Repeat("界", 59) + "…",
	}
	for source, want := range tests {
		assert.Equal(t, want, diagramKind(source))
	}
}

type viewerChangedBeforeUpdate struct {
	mcp.ConfigService
}

func (c viewerChangedBeforeUpdate) UpdateConfig(update func(*mcp.Config) error) error {
	if err := mcp.UpdateConfig(c.ConfigService, func(cfg *mcp.Config) error {
		cfg.Diagrams.OpenCommand = "new-viewer"
		return nil
	}); err != nil {
		return err
	}
	return mcp.UpdateConfig(c.ConfigService, update)
}

func TestDiagramSettings_RemoteCannotRestoreStaleViewer(t *testing.T) {
	fixture := newDiagramWebFixture(t)
	require.NoError(t, mcp.UpdateConfig(fixture.cfg, func(cfg *mcp.Config) error {
		cfg.Diagrams.OpenCommand = "old-viewer"
		return nil
	}))
	fixture.web.services.Config = viewerChangedBeforeUpdate{fixture.cfg}
	request := localForm("/diagrams/settings", url.Values{"retention_days": {"9"}, "open_command": {"old-viewer"}})
	request.RemoteAddr = "10.0.0.5:4000"
	response := fixture.serve(request)
	assert.Contains(t, response.Header().Get("Location"), "error=")
	assert.Equal(t, "new-viewer", fixture.cfg.Get().Diagrams.OpenCommand)
}

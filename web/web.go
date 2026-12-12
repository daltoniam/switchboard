package web

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/awm"
	"github.com/daltoniam/switchboard/diagram"
	"github.com/daltoniam/switchboard/googleoauth"
	"github.com/daltoniam/switchboard/integrations/ashby"
	"github.com/daltoniam/switchboard/integrations/figma"
	"github.com/daltoniam/switchboard/integrations/gcal"
	"github.com/daltoniam/switchboard/integrations/gchat"
	"github.com/daltoniam/switchboard/integrations/gdocs"
	"github.com/daltoniam/switchboard/integrations/gdrive"
	"github.com/daltoniam/switchboard/integrations/gforms"
	ghInt "github.com/daltoniam/switchboard/integrations/github"
	"github.com/daltoniam/switchboard/integrations/gmail"
	"github.com/daltoniam/switchboard/integrations/gmeet"
	"github.com/daltoniam/switchboard/integrations/gpeople"
	"github.com/daltoniam/switchboard/integrations/gsheets"
	"github.com/daltoniam/switchboard/integrations/gslides"
	"github.com/daltoniam/switchboard/integrations/gtasks"
	"github.com/daltoniam/switchboard/integrations/higgsfield"
	linearInt "github.com/daltoniam/switchboard/integrations/linear"
	"github.com/daltoniam/switchboard/integrations/microsoft365"
	"github.com/daltoniam/switchboard/integrations/mobbin"
	notionInt "github.com/daltoniam/switchboard/integrations/notion"
	sentryInt "github.com/daltoniam/switchboard/integrations/sentry"
	slackInt "github.com/daltoniam/switchboard/integrations/slack"
	xInt "github.com/daltoniam/switchboard/integrations/x"
	"github.com/daltoniam/switchboard/marketplace"
	"github.com/daltoniam/switchboard/project"
	"github.com/daltoniam/switchboard/remotemcp"
	wasmmod "github.com/daltoniam/switchboard/wasm"
	"github.com/daltoniam/switchboard/web/templates/layouts"
	"github.com/daltoniam/switchboard/web/templates/pages"
)

// WebServer serves the configuration web UI using templ templates.
type WebServer struct {
	services        *mcp.Services
	port            int
	health          *healthCache
	marketplace     *marketplace.Manager
	wasmLoader      pluginLoader
	catalog         project.Catalog
	awmStore        *awm.Store
	diagrams        *diagram.Service
	onConfigChange  func()
	configMu        sync.Mutex
	oauthRandReader io.Reader
}

type Option func(*WebServer)

type navigationResult struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

//go:embed static/*.mjs static/*.css
var uiAssets embed.FS

func WithConfigChangeHook(fn func()) Option {
	return func(w *WebServer) { w.onConfigChange = fn }
}

// New returns a WebServer that provides a browser-based config UI.
func New(services *mcp.Services, port int, mp *marketplace.Manager, wl *wasmmod.Loader, opts ...Option) *WebServer {
	ws := &WebServer{
		services:        services,
		port:            port,
		health:          newHealthCache(services),
		marketplace:     mp,
		oauthRandReader: rand.Reader,
	}
	if wl != nil {
		ws.wasmLoader = wl
	}
	for _, opt := range opts {
		opt(ws)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws.health.refreshAll(ctx)
	return ws
}

func serveUIAsset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	http.FileServerFS(uiAssets).ServeHTTP(w, r)
}

// Handler returns an http.Handler that serves the web UI routes.
func (w *WebServer) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /static/{name}", serveUIAsset)
	mux.HandleFunc("GET /api/navigation", w.handleNavigationSearch)

	mux.HandleFunc("GET /", w.handleDashboard)
	mux.HandleFunc("GET /styleguide", w.handleStyleGuide)
	mux.HandleFunc("GET /integrations", w.handleIntegrationsList)
	mux.HandleFunc("GET /integrations/{name}", w.handleIntegrationDetail)
	mux.HandleFunc("POST /integrations/{name}", w.handleIntegrationSave)
	mux.HandleFunc("POST /api/integrations/{name}/oauth/start", w.handlePluginOAuthStart)
	mux.HandleFunc("GET /api/integrations/{name}/oauth/start", w.handlePluginOAuthStart)
	mux.HandleFunc("GET /api/integrations/{name}/oauth/callback", w.handlePluginOAuthCallback)
	mux.HandleFunc("POST /integrations/{name}/identities", w.handleIntegrationIdentitySave)
	mux.HandleFunc("POST /integrations/{name}/identities/{identity}/delete", w.handleIntegrationIdentityDelete)

	mux.HandleFunc("GET /spec-imports", w.handleSpecImports)
	mux.HandleFunc("POST /api/spec-imports/save", w.handleSpecImportSave)
	mux.HandleFunc("POST /api/spec-imports/delete", w.handleSpecImportDelete)

	mux.HandleFunc("GET /integrations/slack/setup", w.handleSlackSetup)
	mux.HandleFunc("GET /api/slack/list-workspaces", w.handleSlackListWorkspaces)
	mux.HandleFunc("POST /api/slack/extract-browser", w.handleSlackExtractBrowser)
	mux.HandleFunc("POST /api/slack/save-tokens", w.handleSlackSaveTokens)
	mux.HandleFunc("POST /api/slack/set-default", w.handleSlackSetDefault)
	mux.HandleFunc("POST /api/slack/set-enabled", w.handleSlackSetEnabled)
	mux.HandleFunc("POST /api/slack/add-user-token", w.handleSlackAddUserToken)

	mux.HandleFunc("GET /integrations/github/setup", w.handleGitHubSetup)
	mux.HandleFunc("POST /api/github/oauth/start", w.handleGitHubOAuthStart)
	mux.HandleFunc("GET /api/github/oauth/poll", w.handleGitHubOAuthPoll)
	mux.HandleFunc("POST /api/github/oauth/save", w.handleGitHubOAuthSave)
	mux.HandleFunc("POST /api/github/save-token", w.handleGitHubSaveToken)

	mux.HandleFunc("GET /integrations/linear/setup", w.handleLinearSetup)
	mux.HandleFunc("POST /api/linear/save-token", w.handleLinearSaveToken)
	mux.HandleFunc("GET /integrations/figma/setup", w.handleFigmaSetup)
	mux.HandleFunc("GET /integrations/mobbin/setup", w.handleMobbinSetup)
	mux.HandleFunc("GET /integrations/higgsfield/setup", w.handleHiggsfieldSetup)
	mux.HandleFunc("GET /integrations/ashby/setup", w.handleAshbySetup)
	mux.HandleFunc("POST /integrations/ashby/api-key", w.handleAshbyAPIKeySave)
	mux.HandleFunc("GET /integrations/panther/setup", w.handlePantherSetup)
	mux.HandleFunc("POST /integrations/panther/instance", w.handlePantherInstanceSave)
	mux.HandleFunc("POST /integrations/panther/api-token", w.handlePantherAPITokenSave)
	mux.HandleFunc("POST /api/remote/panther/oauth/start", w.handlePantherOAuthStart)
	mux.HandleFunc("GET /integrations/metabase/setup", w.handleMetabaseSetup)
	mux.HandleFunc("POST /integrations/metabase/instance", w.handleMetabaseInstanceSave)
	mux.HandleFunc("POST /integrations/metabase/api-key", w.handleMetabaseAPIKeySave)
	mux.HandleFunc("POST /api/remote/metabase/oauth/start", w.handleMetabaseOAuthStart)

	mux.HandleFunc("POST /api/remote/{name}/oauth/start", w.handleRemoteMCPOAuthStart)
	mux.HandleFunc("GET /api/remote/{name}/oauth/callback", w.handleRemoteMCPOAuthCallback)
	mux.HandleFunc("GET /api/remote/{name}/oauth/poll", w.handleRemoteMCPOAuthPoll)
	mux.HandleFunc("GET /callback", w.handleFigmaOAuthCallback)

	mux.HandleFunc("GET /integrations/sentry/setup", w.handleSentrySetup)
	mux.HandleFunc("POST /api/sentry/oauth/start", w.handleSentryOAuthStart)
	mux.HandleFunc("GET /api/sentry/oauth/poll", w.handleSentryOAuthPoll)
	mux.HandleFunc("POST /api/sentry/oauth/save", w.handleSentryOAuthSave)
	mux.HandleFunc("POST /api/sentry/save-token", w.handleSentrySaveToken)

	mux.HandleFunc("GET /integrations/google/setup", w.handleGoogleSetup)
	mux.HandleFunc("POST /api/google/save-oauth-credentials", w.handleGoogleSaveOAuthCredentials)
	mux.HandleFunc("POST /api/google/oauth/start", w.handleGoogleOAuthStart)
	mux.HandleFunc("GET /api/google/oauth/callback", w.handleGoogleOAuthCallback)
	mux.HandleFunc("POST /api/google/accounts/{id}/delete", w.handleGoogleAccountDelete)

	mux.HandleFunc("GET /integrations/gmail/setup", w.handleGmailSetup)
	mux.HandleFunc("POST /api/gmail/oauth/start", w.handleGmailOAuthStart)
	mux.HandleFunc("GET /api/gmail/oauth/callback", w.handleGmailOAuthCallback)
	mux.HandleFunc("GET /api/gmail/oauth/poll", w.handleGmailOAuthPoll)
	mux.HandleFunc("POST /api/gmail/save-token", w.handleGmailSaveToken)
	mux.HandleFunc("POST /api/gmail/save-oauth-credentials", w.handleGmailSaveOAuthCredentials)

	mux.HandleFunc("GET /integrations/gcal/setup", w.handleGcalSetup)
	mux.HandleFunc("POST /api/gcal/oauth/start", w.handleGcalOAuthStart)
	mux.HandleFunc("GET /api/gcal/oauth/callback", w.handleGcalOAuthCallback)
	mux.HandleFunc("GET /api/gcal/oauth/poll", w.handleGcalOAuthPoll)
	mux.HandleFunc("POST /api/gcal/save-token", w.handleGcalSaveToken)
	mux.HandleFunc("POST /api/gcal/save-oauth-credentials", w.handleGcalSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gdrive/setup", w.handleGdriveSetup)
	mux.HandleFunc("POST /api/gdrive/oauth/start", w.handleGdriveOAuthStart)
	mux.HandleFunc("GET /api/gdrive/oauth/callback", w.handleGdriveOAuthCallback)
	mux.HandleFunc("GET /api/gdrive/oauth/poll", w.handleGdriveOAuthPoll)
	mux.HandleFunc("POST /api/gdrive/save-token", w.handleGdriveSaveToken)
	mux.HandleFunc("POST /api/gdrive/save-oauth-credentials", w.handleGdriveSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gdocs/setup", w.handleGdocsSetup)
	mux.HandleFunc("POST /api/gdocs/oauth/start", w.handleGdocsOAuthStart)
	mux.HandleFunc("GET /api/gdocs/oauth/callback", w.handleGdocsOAuthCallback)
	mux.HandleFunc("GET /api/gdocs/oauth/poll", w.handleGdocsOAuthPoll)
	mux.HandleFunc("POST /api/gdocs/save-token", w.handleGdocsSaveToken)
	mux.HandleFunc("POST /api/gdocs/save-oauth-credentials", w.handleGdocsSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gsheets/setup", w.handleGsheetsSetup)
	mux.HandleFunc("POST /api/gsheets/oauth/start", w.handleGsheetsOAuthStart)
	mux.HandleFunc("GET /api/gsheets/oauth/callback", w.handleGsheetsOAuthCallback)
	mux.HandleFunc("GET /api/gsheets/oauth/poll", w.handleGsheetsOAuthPoll)
	mux.HandleFunc("POST /api/gsheets/save-token", w.handleGsheetsSaveToken)
	mux.HandleFunc("POST /api/gsheets/save-oauth-credentials", w.handleGsheetsSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gslides/setup", w.handleGslidesSetup)
	mux.HandleFunc("POST /api/gslides/oauth/start", w.handleGslidesOAuthStart)
	mux.HandleFunc("GET /api/gslides/oauth/callback", w.handleGslidesOAuthCallback)
	mux.HandleFunc("GET /api/gslides/oauth/poll", w.handleGslidesOAuthPoll)
	mux.HandleFunc("POST /api/gslides/save-token", w.handleGslidesSaveToken)
	mux.HandleFunc("POST /api/gslides/save-oauth-credentials", w.handleGslidesSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gforms/setup", w.handleGformsSetup)
	mux.HandleFunc("POST /api/gforms/oauth/start", w.handleGformsOAuthStart)
	mux.HandleFunc("GET /api/gforms/oauth/callback", w.handleGformsOAuthCallback)
	mux.HandleFunc("GET /api/gforms/oauth/poll", w.handleGformsOAuthPoll)
	mux.HandleFunc("POST /api/gforms/save-token", w.handleGformsSaveToken)
	mux.HandleFunc("POST /api/gforms/save-oauth-credentials", w.handleGformsSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gtasks/setup", w.handleGtasksSetup)
	mux.HandleFunc("POST /api/gtasks/oauth/start", w.handleGtasksOAuthStart)
	mux.HandleFunc("GET /api/gtasks/oauth/callback", w.handleGtasksOAuthCallback)
	mux.HandleFunc("GET /api/gtasks/oauth/poll", w.handleGtasksOAuthPoll)
	mux.HandleFunc("POST /api/gtasks/save-token", w.handleGtasksSaveToken)
	mux.HandleFunc("POST /api/gtasks/save-oauth-credentials", w.handleGtasksSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gchat/setup", w.handleGchatSetup)
	mux.HandleFunc("POST /api/gchat/oauth/start", w.handleGchatOAuthStart)
	mux.HandleFunc("GET /api/gchat/oauth/callback", w.handleGchatOAuthCallback)
	mux.HandleFunc("GET /api/gchat/oauth/poll", w.handleGchatOAuthPoll)
	mux.HandleFunc("POST /api/gchat/save-token", w.handleGchatSaveToken)
	mux.HandleFunc("POST /api/gchat/save-oauth-credentials", w.handleGchatSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gpeople/setup", w.handleGpeopleSetup)
	mux.HandleFunc("POST /api/gpeople/oauth/start", w.handleGpeopleOAuthStart)
	mux.HandleFunc("GET /api/gpeople/oauth/callback", w.handleGpeopleOAuthCallback)
	mux.HandleFunc("GET /api/gpeople/oauth/poll", w.handleGpeopleOAuthPoll)
	mux.HandleFunc("POST /api/gpeople/save-token", w.handleGpeopleSaveToken)
	mux.HandleFunc("POST /api/gpeople/save-oauth-credentials", w.handleGpeopleSaveOAuthCredentials)
	mux.HandleFunc("GET /integrations/gmeet/setup", w.handleGmeetSetup)
	mux.HandleFunc("POST /api/gmeet/oauth/start", w.handleGmeetOAuthStart)
	mux.HandleFunc("GET /api/gmeet/oauth/callback", w.handleGmeetOAuthCallback)
	mux.HandleFunc("GET /api/gmeet/oauth/poll", w.handleGmeetOAuthPoll)
	mux.HandleFunc("POST /api/gmeet/save-token", w.handleGmeetSaveToken)
	mux.HandleFunc("POST /api/gmeet/save-oauth-credentials", w.handleGmeetSaveOAuthCredentials)

	mux.HandleFunc("GET /integrations/notion/setup", w.handleNotionSetup)
	mux.HandleFunc("POST /api/notion/save-token", w.handleNotionSaveToken)

	mux.HandleFunc("GET /integrations/x/setup", w.handleXSetup)
	mux.HandleFunc("POST /api/x/oauth/start", w.handleXOAuthStart)
	mux.HandleFunc("GET /api/x/oauth/callback", w.handleXOAuthCallback)
	mux.HandleFunc("POST /api/x/save-token", w.handleXSaveToken)
	mux.HandleFunc("POST /api/x/save-oauth-credentials", w.handleXSaveOAuthCredentials)

	mux.HandleFunc("GET /integrations/microsoft365/setup", w.handleMicrosoft365Setup)
	mux.HandleFunc("POST /api/microsoft365/oauth/start", w.handleMicrosoft365OAuthStart)
	mux.HandleFunc("GET /api/microsoft365/oauth/callback", w.handleMicrosoft365OAuthCallback)
	mux.HandleFunc("POST /api/microsoft365/save-token", w.handleMicrosoft365SaveToken)
	mux.HandleFunc("POST /api/microsoft365/save-oauth-credentials", w.handleMicrosoft365SaveOAuthCredentials)

	mux.HandleFunc("GET /integrations/postgres/setup", w.handlePostgresSetup)
	mux.HandleFunc("GET /integrations/clickhouse/setup", w.handleClickHouseSetup)
	mux.HandleFunc("GET /integrations/onepassword/setup", w.handleOnePasswordSetup)

	mux.HandleFunc("PUT /api/integrations/{name}/credentials", w.handleUpdateCredentials)

	mux.HandleFunc("GET /api/health", w.handleHealthAPI)
	mux.HandleFunc("POST /api/health/refresh", w.handleHealthRefresh)
	mux.HandleFunc("GET /api/metrics", w.handleMetricsAPI)

	mux.HandleFunc("GET /projects", w.handleProjectsList)
	mux.HandleFunc("GET /projects/{id}", w.handleProjectDetail)
	mux.HandleFunc("GET /projects/{id}/work", w.handleProjectWorkHub)
	mux.HandleFunc("GET /projects/{id}/work/profiles", w.handleProjectWorkProfilesList)
	mux.HandleFunc("GET /projects/{id}/work/profiles/{profileID}", w.handleProjectWorkProfileDetail)
	mux.HandleFunc("GET /projects/{id}/work/agents", w.handleProjectAgentProfilesList)
	mux.HandleFunc("GET /projects/{id}/work/agents/{agentID}", w.handleProjectAgentProfileDetail)
	mux.HandleFunc("GET /projects/{id}/work/sessions", w.handleProjectWorkSessionsList)
	mux.HandleFunc("GET /projects/{id}/work/sessions/{sessionID}", w.handleProjectWorkSessionDetail)

	w.registerDiagramRoutes(mux)

	mux.HandleFunc("GET /settings", w.handleSettings)
	mux.HandleFunc("POST /settings", w.handleSettingsSave)

	mux.HandleFunc("GET /plugins", w.handlePluginMarketplace)
	mux.HandleFunc("POST /plugins/install", w.handlePluginInstall)
	mux.HandleFunc("POST /plugins/install-url", w.handlePluginInstallURL)
	mux.HandleFunc("POST /plugins/upload", w.handlePluginUpload)
	mux.HandleFunc("POST /plugins/uninstall", w.handlePluginUninstall)
	mux.HandleFunc("POST /plugins/update", w.handlePluginUpdate)
	mux.HandleFunc("POST /plugins/check-updates", w.handlePluginCheckUpdates)
	mux.HandleFunc("POST /plugins/auto-update", w.handlePluginAutoUpdate)
	mux.HandleFunc("POST /plugins/add-manifest", w.handlePluginAddManifest)
	mux.HandleFunc("POST /plugins/remove-manifest", w.handlePluginRemoveManifest)
	mux.HandleFunc("POST /plugins/load-path", w.handlePluginLoadPath)

	return mux
}

func (w *WebServer) handleNavigationSearch(rw http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > 200 {
		http.Error(rw, "Search is too long", http.StatusBadRequest)
		return
	}
	results := w.integrationNavigation(query)
	projects, err := w.projectNavigation(r.Context(), query)
	if err != nil {
		http.Error(rw, "Search is unavailable", http.StatusServiceUnavailable)
		return
	}
	results = append(results, projects...)
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(rw).Encode(results)
}

func (w *WebServer) integrationNavigation(query string) []navigationResult {
	results := []navigationResult{}
	query = strings.ToLower(query)
	for _, integration := range w.services.Registry.All() {
		name := integration.Name()
		label := "Integration: " + name
		if !strings.Contains(strings.ToLower(label), query) {
			continue
		}
		path := "/integrations/" + url.PathEscape(name)
		results = append(results, navigationResult{Label: label, Path: path})
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Label < results[j].Label })
	return results
}

func (w *WebServer) projectNavigation(ctx context.Context, query string) ([]navigationResult, error) {
	results := []navigationResult{}
	if w.catalog == nil {
		return results, nil
	}
	page, err := w.catalog.Search(ctx, project.SearchRequest{Query: query})
	if err != nil {
		return nil, err
	}
	for _, item := range page.Projects {
		label := "Project: " + item.Title
		path := "/projects/" + url.PathEscape(string(item.ProjectID))
		results = append(results, navigationResult{Label: label, Path: path})
	}
	return results, nil
}

func (w *WebServer) pageData(r *http.Request, title string, path string) layouts.PageData {
	data := layouts.PageData{
		Title:       title,
		CurrentPath: path,
	}
	if flash := r.URL.Query().Get("success"); flash != "" {
		data.FlashSuccess = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}
	return data
}

func (w *WebServer) integrationSummaries(_ context.Context) []pages.IntegrationSummary {
	var summaries []pages.IntegrationSummary
	for _, a := range w.services.Registry.All() {
		ic, exists := w.services.Config.GetIntegration(a.Name())
		enabled := exists && ic.Enabled
		isRemote := exists && ic.Credentials["mcp_access_token"] != "" && linearInt.MCPServerURL(a) != ""

		var healthy bool
		var lastCheck time.Time
		if entry, ok := w.health.get(a.Name()); ok && enabled && entry.Enabled {
			healthy = entry.Healthy
			lastCheck = entry.CheckedAt
		}

		summaries = append(summaries, pages.IntegrationSummary{
			Name:      a.Name(),
			Enabled:   enabled,
			Healthy:   healthy,
			ToolCount: len(a.Tools()),
			LastCheck: lastCheck,
			IsRemote:  isRemote,
		})
	}
	return summaries
}

func (w *WebServer) handleStyleGuide(rw http.ResponseWriter, r *http.Request) {
	page := w.pageData(r, "Style guide", "/styleguide")
	pages.StyleGuide(page).Render(r.Context(), rw)
}

func (w *WebServer) handleDashboard(rw http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(rw, r)
		return
	}

	summaries := w.integrationSummaries(r.Context())

	var connectedCount, disabledCount, erroredCount int
	var errored []pages.IntegrationSummary
	for _, s := range summaries {
		if !s.Enabled {
			disabledCount++
		} else if s.Healthy {
			connectedCount++
		} else {
			erroredCount++
			errored = append(errored, s)
		}
	}

	page := w.pageData(r, "Dashboard", "/")
	data := pages.DashboardData{
		ConnectedCount:      connectedCount,
		DisabledCount:       disabledCount,
		ErroredCount:        erroredCount,
		ErroredIntegrations: errored,
	}

	if w.services.Metrics != nil {
		cfg := w.services.Config.Get()
		rate := cfg.DollarsPerMTokInput
		if rate <= 0 {
			rate = mcp.DefaultInputDollarsPerMTok
		}
		snap := w.services.Metrics.SnapshotWithPricing(rate, cfg.ShowDollarEstimate)
		data.Metrics = &snap
		data.TopTools = w.services.Metrics.TopTools(5)
	}

	pages.Dashboard(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleIntegrationsList(rw http.ResponseWriter, r *http.Request) {
	page := w.pageData(r, "Integrations", "/integrations")
	data := w.integrationsListData(r.Context())
	pages.IntegrationsList(page, data).Render(r.Context(), rw)
}

func (w *WebServer) integrationsListData(ctx context.Context) pages.IntegrationsListData {
	integrations := w.integrationSummaries(ctx)
	data := pages.IntegrationsListData{Integrations: integrations}
	return data
}

const notionExtractionSnippet = `(function(){var c=document.cookie.split(';').find(function(c){return c.trim().startsWith('token_v2=')});if(!c){alert('token_v2 cookie not found. Make sure you are on notion.so and signed in.');return;}var t=c.split('=').slice(1).join('=').trim();prompt('Copy this token_v2 value:',t);})()`

// googleWorkspaceServices is the set of integration names managed by the
// unified Google Workspace setup page. Derived from googleoauth.Services() so
// it stays in sync with the single source of truth for Google scopes.
var googleWorkspaceServices = func() map[string]bool {
	m := make(map[string]bool)
	for _, s := range googleoauth.Services() {
		m[s.Name] = true
	}
	return m
}()

var setupIntegrations = map[string]bool{
	"slack":        true,
	"github":       true,
	"linear":       true,
	"figma":        true,
	"mobbin":       true,
	"higgsfield":   true,
	"ashby":        true,
	"panther":      true,
	"metabase":     true,
	"sentry":       true,
	"gmail":        true,
	"gcal":         true,
	"gdrive":       true,
	"gdocs":        true,
	"gsheets":      true,
	"gslides":      true,
	"gforms":       true,
	"gtasks":       true,
	"gchat":        true,
	"gpeople":      true,
	"gmeet":        true,
	"notion":       true,
	"x":            true,
	"microsoft365": true,
	"postgres":     true,
	"clickhouse":   true,
	"onepassword":  true,
}

func (w *WebServer) handleIntegrationDetail(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	integration, ok := w.services.Registry.Get(name)
	if !ok {
		http.NotFound(rw, r)
		return
	}

	if setupIntegrations[name] {
		setupPath := "/integrations/" + name + "/setup"
		if googleWorkspaceServices[name] {
			setupPath = googleSetupPath
		}
		http.Redirect(rw, r, setupPath, http.StatusSeeOther)
		return
	}

	ic, exists := w.services.Config.GetIntegration(name)
	enabled := exists && ic.Enabled

	var healthy bool
	if exists && enabled {
		if err := mcp.ConfigureIntegration(r.Context(), integration, ic); err == nil {
			healthy = integration.Healthy(r.Context())
		}
	}

	creds := mcp.Credentials{}
	for _, key := range w.services.Config.DefaultCredentialKeys(name) {
		creds[key] = ""
	}
	if exists {
		for k, v := range ic.Credentials {
			creds[k] = v
		}
	}

	plainTextKeys := map[string]bool{}
	if ptc, ok := integration.(mcp.PlainTextCredentials); ok {
		for _, k := range ptc.PlainTextKeys() {
			plainTextKeys[k] = true
		}
	}

	placeholders := map[string]string{}
	if ph, ok := integration.(mcp.PlaceholderHints); ok {
		placeholders = ph.Placeholders()
	}

	var setupSteps []string
	if guide, ok := integration.(mcp.SetupGuide); ok {
		setupSteps = guide.SetupSteps()
	}

	optionalKeys := map[string]bool{}
	if oc, ok := integration.(mcp.OptionalCredentials); ok {
		for _, k := range oc.OptionalKeys() {
			optionalKeys[k] = true
		}
	}

	supportsIdentities := false
	var identityCredentialKeys []string
	var identityMetadataKeys []string
	var identities []pages.IdentityView
	if _, ok := integration.(mcp.MultiIdentityIntegration); ok {
		if hints, ok := integration.(mcp.IdentityConfigHints); ok {
			supportsIdentities = true
			identityCredentialKeys = sortedUnique(hints.IdentityCredentialKeys())
			identityMetadataKeys = sortedUnique(hints.IdentityMetadataKeys())
			if exists {
				identities, identityCredentialKeys, identityMetadataKeys = buildIdentityViews(
					ic.Identities,
					identityCredentialKeys,
					identityMetadataKeys,
				)
			}
		}
	}

	var tools []pages.ToolInfo
	for _, t := range integration.Tools() {
		tools = append(tools, pages.ToolInfo{
			Name:        string(t.Name),
			Description: t.Description,
		})
	}

	_, supportsOAuth := integration.(mcp.OAuthIntegration)
	connectOAuth := supportsOAuth && creds["oauth_issuer"] != ""
	if supportsOAuth {
		for key := range creds {
			if managedOAuthCredential(key, creds) {
				delete(creds, key)
			}
		}
	}

	page := w.pageData(r, integration.Name(), "/integrations")
	data := pages.IntegrationDetailData{
		Name:                   name,
		Enabled:                enabled,
		Healthy:                healthy,
		Credentials:            pages.SortedCredentials(creds),
		PlainTextKeys:          plainTextKeys,
		Placeholders:           placeholders,
		SetupSteps:             setupSteps,
		OptionalKeys:           optionalKeys,
		SupportsIdentities:     supportsIdentities,
		ConnectOAuth:           connectOAuth,
		IdentityCredentialKeys: identityCredentialKeys,
		IdentityMetadataKeys:   identityMetadataKeys,
		Identities:             identities,
		Tools:                  tools,
	}

	pages.IntegrationDetail(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleIntegrationSave(rw http.ResponseWriter, r *http.Request) {
	w.configMu.Lock()
	defer w.configMu.Unlock()

	name := r.PathValue("name")

	_, ok := w.services.Registry.Get(name)
	if !ok {
		http.NotFound(rw, r)
		return
	}

	_, oauth := w.oauthIntegration(name)
	if oauth && !w.localOAuthRequest(r, true) {
		http.Error(rw, "Local same-origin request required", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/"+name+"?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	enabled := r.FormValue("enabled") == "true"

	creds := mcp.Credentials{}
	for key, values := range r.Form {
		if credKey, ok := strings.CutPrefix(key, "cred_"); ok {
			if len(values) > 0 {
				creds[credKey] = values[0]
			}
		}
	}

	ic := &mcp.IntegrationConfig{
		Enabled:     enabled,
		Credentials: creds,
	}
	if existingIC, ok := w.services.Config.GetIntegration(name); ok {
		ic.ToolGlobs = existingIC.ToolGlobs
		ic.Identities = existingIC.Identities
	}

	var err error
	if oauth {
		err = w.editPluginCredentials(r, name, creds, enabled)
	} else {
		err = w.services.Config.SetIntegration(name, ic)
	}
	if err != nil {
		redirect := "/integrations/" + name
		if setupIntegrations[name] {
			redirect += "/setup"
		}
		http.Redirect(rw, r, redirect+"?error=Failed+to+save:+"+err.Error(), http.StatusSeeOther)
		return
	}
	// Setup pages skip Configure on load to stay fast, so apply saved
	// credentials here. A failure shows up as an unhealthy badge.
	if setupIntegrations[name] && !oauth && enabled {
		if integration, ok := w.services.Registry.Get(name); ok {
			_ = mcp.ConfigureIntegration(r.Context(), integration, ic)
		}
	}
	w.notifyConfigChanged()

	redirect := "/integrations/" + name
	if setupIntegrations[name] {
		redirect += "/setup"
	}
	http.Redirect(rw, r, redirect+"?success=Configuration+saved", http.StatusSeeOther)
}

func sortedUnique(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func buildIdentityViews(
	identities map[string]mcp.IntegrationIdentity,
	credentialKeys []string,
	metadataKeys []string,
) ([]pages.IdentityView, []string, []string) {
	allCredentialKeys := append([]string(nil), credentialKeys...)
	allMetadataKeys := append([]string(nil), metadataKeys...)
	for _, identity := range identities {
		for key := range identity.Credentials {
			allCredentialKeys = append(allCredentialKeys, key)
		}
		for key := range identity.Metadata {
			allMetadataKeys = append(allMetadataKeys, key)
		}
	}
	allCredentialKeys = sortedUnique(allCredentialKeys)
	allMetadataKeys = sortedUnique(allMetadataKeys)

	ids := make([]string, 0, len(identities))
	for id := range identities {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	views := make([]pages.IdentityView, 0, len(ids))
	for _, id := range ids {
		identity := identities[id]
		view := pages.IdentityView{
			ID:    id,
			Label: identity.Metadata["label"],
		}
		for _, key := range allCredentialKeys {
			view.Credentials = append(view.Credentials, pages.IdentityCredentialField{
				Key:        key,
				Configured: identity.Credentials[key] != "",
			})
		}
		for _, key := range allMetadataKeys {
			view.Metadata = append(view.Metadata, pages.CredentialField{Key: key, Value: identity.Metadata[key]})
		}
		views = append(views, view)
	}
	return views, allCredentialKeys, allMetadataKeys
}

func cloneIntegrationConfig(source *mcp.IntegrationConfig) *mcp.IntegrationConfig {
	clone := &mcp.IntegrationConfig{
		Credentials: mcp.Credentials{},
		Identities:  map[string]mcp.IntegrationIdentity{},
	}
	if source == nil {
		return clone
	}
	clone.Enabled = source.Enabled
	clone.ToolGlobs = append([]string(nil), source.ToolGlobs...)
	for key, value := range source.Credentials {
		clone.Credentials[key] = value
	}
	for id, identity := range source.Identities {
		identityCopy := mcp.IntegrationIdentity{
			Credentials: mcp.Credentials{},
			Metadata:    map[string]string{},
		}
		for key, value := range identity.Credentials {
			identityCopy.Credentials[key] = value
		}
		for key, value := range identity.Metadata {
			identityCopy.Metadata[key] = value
		}
		clone.Identities[id] = identityCopy
	}
	return clone
}

func validIdentityID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i, char := range id {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') {
			continue
		}
		if i > 0 && (char == '-' || char == '_' || char == '.') {
			continue
		}
		return false
	}
	return true
}

func identityConfigTarget(
	w *WebServer,
	name string,
) (mcp.Integration, mcp.IdentityConfigHints, *mcp.IntegrationConfig, error) {
	integration, ok := w.services.Registry.Get(name)
	if !ok {
		return nil, nil, nil, fmt.Errorf("integration not found: %s", name)
	}
	if _, ok := integration.(mcp.MultiIdentityIntegration); !ok {
		return nil, nil, nil, fmt.Errorf("integration %s does not support named identities", name)
	}
	hints, ok := integration.(mcp.IdentityConfigHints)
	if !ok {
		return nil, nil, nil, fmt.Errorf("integration %s does not expose identity configuration fields", name)
	}
	existing, _ := w.services.Config.GetIntegration(name)
	return integration, hints, cloneIntegrationConfig(existing), nil
}

// redirectIdentityResult returns to the page that edits identities: the
// setup page when the integration has one, since the detail page redirects
// there without the result.
func redirectIdentityResult(rw http.ResponseWriter, r *http.Request, name, kind, message string) {
	page := "/integrations/" + name
	if setupIntegrations[name] {
		page += "/setup"
		if googleWorkspaceServices[name] {
			page = googleSetupPath
		}
	}
	location := page + "?" + kind + "=" + url.QueryEscape(message)
	http.Redirect(rw, r, location, http.StatusSeeOther)
}

func (w *WebServer) handleIntegrationIdentitySave(rw http.ResponseWriter, r *http.Request) {
	w.configMu.Lock()
	defer w.configMu.Unlock()

	name := r.PathValue("name")
	integration, hints, ic, err := identityConfigTarget(w, name)
	if err != nil {
		redirectIdentityResult(rw, r, name, "error", err.Error())
		return
	}
	if err := r.ParseForm(); err != nil {
		redirectIdentityResult(rw, r, name, "error", "Invalid identity form data")
		return
	}
	id := strings.TrimSpace(r.FormValue("identity_id"))
	if !validIdentityID(id) {
		redirectIdentityResult(rw, r, name, "error", "Identity ID must use 1-64 letters, numbers, dots, underscores, or hyphens")
		return
	}

	identity := ic.Identities[id]
	if identity.Credentials == nil {
		identity.Credentials = mcp.Credentials{}
	}
	if identity.Metadata == nil {
		identity.Metadata = map[string]string{}
	}
	credentialKeys := append(hints.IdentityCredentialKeys(), mapKeys(identity.Credentials)...)
	for _, key := range sortedUnique(credentialKeys) {
		if value := r.FormValue("identity_cred_" + key); value != "" {
			identity.Credentials[key] = value
		}
	}
	metadataKeys := append(hints.IdentityMetadataKeys(), mapKeys(identity.Metadata)...)
	for _, key := range sortedUnique(metadataKeys) {
		formKey := "identity_meta_" + key
		if !r.Form.Has(formKey) {
			continue
		}
		if value := strings.TrimSpace(r.FormValue(formKey)); value != "" {
			identity.Metadata[key] = value
		} else {
			delete(identity.Metadata, key)
		}
	}
	ic.Identities[id] = identity

	previous, _ := w.services.Config.GetIntegration(name)
	previous = cloneIntegrationConfig(previous)
	if err := mcp.ConfigureIntegration(r.Context(), integration, ic); err != nil {
		redirectIdentityResult(rw, r, name, "error", "Identity validation failed: "+err.Error())
		return
	}
	if err := w.services.Config.SetIntegration(name, ic); err != nil {
		_ = mcp.ConfigureIntegration(r.Context(), integration, previous)
		redirectIdentityResult(rw, r, name, "error", "Failed to save identity: "+err.Error())
		return
	}
	w.notifyConfigChanged()
	redirectIdentityResult(rw, r, name, "success", "Identity saved")
}

func (w *WebServer) handleIntegrationIdentityDelete(rw http.ResponseWriter, r *http.Request) {
	w.configMu.Lock()
	defer w.configMu.Unlock()

	name := r.PathValue("name")
	id := r.PathValue("identity")
	integration, _, ic, err := identityConfigTarget(w, name)
	if err != nil {
		redirectIdentityResult(rw, r, name, "error", err.Error())
		return
	}
	if !validIdentityID(id) {
		redirectIdentityResult(rw, r, name, "error", "Invalid identity ID")
		return
	}
	if _, exists := ic.Identities[id]; !exists {
		redirectIdentityResult(rw, r, name, "error", "Identity not found")
		return
	}
	delete(ic.Identities, id)
	previous, _ := w.services.Config.GetIntegration(name)
	previous = cloneIntegrationConfig(previous)
	if err := mcp.ConfigureIntegration(r.Context(), integration, ic); err != nil {
		redirectIdentityResult(rw, r, name, "error", "Identity removal failed: "+err.Error())
		return
	}
	if err := w.services.Config.SetIntegration(name, ic); err != nil {
		_ = mcp.ConfigureIntegration(r.Context(), integration, previous)
		redirectIdentityResult(rw, r, name, "error", "Failed to delete identity: "+err.Error())
		return
	}
	w.notifyConfigChanged()
	redirectIdentityResult(rw, r, name, "success", "Identity deleted")
}

func mapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}

// handleUpdateCredentials is a JSON API for hot-reloading integration credentials
// without restarting Switchboard. The agent supervisor calls this when a token
// is refreshed (e.g. GitHub App installation token rotation).
//
//	PUT /api/integrations/{name}/credentials
//	Body: {"token": "ghp_...", "other_key": "..."}
//	Response: 200 {"ok": true} or 4xx/5xx {"error": "..."}
func (w *WebServer) handleUpdateCredentials(rw http.ResponseWriter, r *http.Request) {
	w.configMu.Lock()
	defer w.configMu.Unlock()

	name := r.PathValue("name")

	integration, ok := w.services.Registry.Get(name)
	if !ok {
		writeJSON(rw, http.StatusNotFound, map[string]string{"error": "unknown integration: " + name})
		return
	}

	_, oauth := w.oauthIntegration(name)
	if oauth && !w.localOAuthRequest(r, true) {
		http.Error(rw, "Local same-origin request required", http.StatusForbidden)
		return
	}
	var creds mcp.Credentials
	if err := json.NewDecoder(r.Body).Decode(&creds); err != nil {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}

	if oauth {
		ic, _ := w.services.Config.GetIntegration(name)
		enabled := ic != nil && ic.Enabled
		if err := w.editPluginCredentials(r, name, creds, enabled); err != nil {
			writeJSON(rw, http.StatusInternalServerError, map[string]string{"error": "OAuth credential update failed"})
			return
		}
		w.notifyConfigChanged()
		writeJSON(rw, http.StatusOK, map[string]string{"ok": "true"})
		return
	}

	// Merge with existing credentials so callers can send partial updates
	// (e.g. only the rotated token, keeping client_id etc.).
	ic, exists := w.services.Config.GetIntegration(name)
	previous := cloneIntegrationConfig(ic)
	var identities map[string]mcp.IntegrationIdentity
	if exists {
		merged := mcp.Credentials{}
		for k, v := range ic.Credentials {
			merged[k] = v
		}
		for k, v := range creds {
			merged[k] = v
		}
		creds = merged
		identities = ic.Identities
	}

	if err := mcp.ConfigureIntegration(r.Context(), integration, &mcp.IntegrationConfig{
		Credentials: creds,
		Identities:  identities,
	}); err != nil {
		writeJSON(rw, http.StatusInternalServerError, map[string]string{"error": "configure failed: " + err.Error()})
		return
	}

	// Persist so the config file stays in sync without mutating the live
	// config object until the write succeeds.
	next := cloneIntegrationConfig(ic)
	if next == nil {
		next = &mcp.IntegrationConfig{}
	}
	next.Enabled = true
	next.Credentials = creds
	if err := w.services.Config.SetIntegration(name, next); err != nil {
		_ = mcp.ConfigureIntegration(r.Context(), integration, previous)
		writeJSON(rw, http.StatusInternalServerError, map[string]string{"error": "save failed: " + err.Error()})
		return
	}
	w.notifyConfigChanged()

	writeJSON(rw, http.StatusOK, map[string]string{"ok": "true"})
}

func (w *WebServer) notifyConfigChanged() {
	if w.onConfigChange != nil {
		w.onConfigChange()
	}
}

func writeJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(v)
}

func (w *WebServer) handleHealthAPI(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	rw.Write([]byte(`{"status":"healthy"}`))
}

func (w *WebServer) handleHealthRefresh(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Add("Vary", "HX-Request")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	w.health.refreshAll(ctx)
	if r.Header.Get("HX-Request") == "true" {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		data := w.integrationsListData(ctx)
		pages.IntegrationsListResults(data).Render(r.Context(), rw)
		return
	}
	http.Redirect(rw, r, r.Referer(), http.StatusSeeOther)
}

// slackLocalOnly refuses requests that did not come from this machine's own
// config UI. The UI has no login, so without it any website the user visits
// could add tokens or change the default workspace (cross-site request
// forgery), or read workspace names through DNS rebinding.
func (w *WebServer) slackLocalOnly(rw http.ResponseWriter, r *http.Request, mutation bool) bool {
	if w.localRequest(r, mutation, true) {
		return true
	}
	http.Error(rw, "Local same-origin request required", http.StatusForbidden)
	return false
}

func (w *WebServer) handleSlackSetup(rw http.ResponseWriter, r *http.Request) {
	info := slackInt.GetTokenInfoForWeb()

	ic, exists := w.services.Config.GetIntegration("slack")

	// Read health from the running integration. Re-running Configure here raced
	// in-flight tool calls and resent every workspace's credentials on each load.
	var healthy bool
	if info.HasToken && exists && ic.Enabled {
		if integration, ok := w.services.Registry.Get("slack"); ok {
			ctx, cancel := context.WithTimeout(r.Context(), 1*time.Second)
			healthy = integration.Healthy(ctx)
			cancel()
		}
	}

	tokenSource := ""
	if exists {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}
	if tokenSource == "" && info.Source != "" {
		tokenSource = info.Source
	}

	tokenStatus := info.Status
	if healthy && tokenStatus != "healthy" {
		tokenStatus = "healthy"
	}

	page := w.pageData(r, "Slack Setup", "/integrations")
	data := pages.SlackSetupData{
		Enabled:           exists && ic.Enabled,
		UserTokenManifest: slackInt.UserTokenManifest,
		HasToken:          info.HasToken,
		HasCookie:         info.HasCookie,
		TokenStatus:       tokenStatus,
		TokenAge:          info.AgeHours,
		TokenSource:       tokenSource,
		CanAutoExtract:    slackInt.CanExtractFromBrowser(),
		ExtractSnippet:    slackInt.ExtractionSnippet(),
		Healthy:           healthy,
		WorkspaceCount:    info.WorkspaceCount,
		DefaultTeamID:     info.TeamID,
	}

	// Populate workspace list for the default workspace selector.
	cwsList, _ := slackInt.GetConfiguredWorkspacesForWeb()
	for _, cws := range cwsList {
		data.Workspaces = append(data.Workspaces, pages.SlackWorkspaceItem{
			TeamID:    cws.TeamID,
			TeamName:  cws.TeamName,
			IsDefault: cws.IsDefault,
		})
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.SlackSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleSlackListWorkspaces(rw http.ResponseWriter, r *http.Request) {
	if !w.slackLocalOnly(rw, r, false) {
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	workspaces, err := slackInt.ListWorkspacesFromBrowsers()
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]any{"error": err.Error()})
		return
	}
	json.NewEncoder(rw).Encode(map[string]any{"workspaces": workspaces})
}

func (w *WebServer) handleSlackExtractBrowser(rw http.ResponseWriter, r *http.Request) {
	if !w.slackLocalOnly(rw, r, true) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	count, err := slackExtractAll()
	if err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	// Enable the integration in config.
	ic, _ := w.services.Config.GetIntegration("slack")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials[mcp.CredKeyTokenSource] = "browser"
	_ = w.services.Config.SetIntegration("slack", ic)

	w.applySlackAndRedirect(rw, r, fmt.Sprintf("Extracted %d workspaces from browser", count))
}

func (w *WebServer) handleGitHubSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("github")
	hasToken := exists && ic.Credentials["token"] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("github")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	page := w.pageData(r, "GitHub Setup", "/integrations")
	data := pages.GitHubSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		ClientID:    clientID,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GitHubSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGitHubOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("github")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "GitHub OAuth client_id is not configured"})
		return
	}

	dcr, err := ghInt.StartOAuthFlow(ic.Credentials[mcp.CredKeyClientID])
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(dcr)
}

func (w *WebServer) handleGitHubOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := ghInt.PollOAuthFlow(r.Context())
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGitHubOAuthSave(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Token == "" {
		rw.WriteHeader(400)
		json.NewEncoder(rw).Encode(map[string]string{"error": "Invalid token"})
		return
	}

	ic, _ := w.services.Config.GetIntegration("github")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["token"] = body.Token
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("github", ic)

	json.NewEncoder(rw).Encode(map[string]string{"status": "ok"})
}

func (w *WebServer) handleGitHubSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/github/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	token := strings.TrimSpace(r.FormValue("token"))
	if token == "" {
		http.Redirect(rw, r, "/integrations/github/setup?error=Token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("github")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["token"] = token
	ic.Credentials[mcp.CredKeyTokenSource] = "pat"
	_ = w.services.Config.SetIntegration("github", ic)

	http.Redirect(rw, r, "/integrations/github/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleLinearSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("linear")

	integration, integrationOK := w.services.Registry.Get("linear")
	mcpServerURL := ""
	if integrationOK {
		mcpServerURL = linearInt.MCPServerURL(integration)
	}
	hasRemoteMCP := mcpServerURL != ""

	hasAPIKey := exists && ic.Credentials["api_key"] != ""
	hasMCPToken := exists && ic.Credentials["mcp_access_token"] != ""

	var apiKeyHealthy, remoteMCPHealthy bool

	if hasAPIKey && integrationOK {
		apiKeyCreds := mcp.Credentials{"api_key": ic.Credentials["api_key"]}
		if err := integration.Configure(r.Context(), apiKeyCreds); err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			apiKeyHealthy = integration.Healthy(ctx)
			cancel()
		}
	}

	if hasMCPToken && hasRemoteMCP {
		mcpCreds := mcp.Credentials{"mcp_access_token": ic.Credentials["mcp_access_token"]}
		if err := integration.Configure(r.Context(), mcpCreds); err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			remoteMCPHealthy = integration.Healthy(ctx)
			cancel()
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	page := w.pageData(r, "Linear Setup", "/integrations")
	data := pages.LinearSetupData{
		HasRemoteMCP:     hasRemoteMCP,
		RemoteMCPHealthy: remoteMCPHealthy,
		HasAPIKey:        hasAPIKey,
		APIKeyHealthy:    apiKeyHealthy,
		TokenSource:      tokenSource,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.LinearSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleLinearSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/linear/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	apiKey := strings.TrimSpace(r.FormValue("api_key"))
	if apiKey == "" {
		http.Redirect(rw, r, "/integrations/linear/setup?error=API+key+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("linear")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["api_key"] = apiKey
	ic.Credentials["mcp_access_token"] = ""
	ic.Credentials[mcp.CredKeyTokenSource] = "api_key"
	_ = w.services.Config.SetIntegration("linear", ic)

	http.Redirect(rw, r, "/integrations/linear/setup?result=API+key+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleFigmaSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("figma")
	hasToken := exists && ic.Credentials["mcp_access_token"] != ""
	integration, ok := w.services.Registry.Get("figma")

	var healthy bool
	if hasToken && ok {
		if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			healthy = integration.Healthy(ctx)
			cancel()
		}
	}

	data := pages.FigmaSetupData{HasToken: hasToken, Healthy: healthy}
	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}
	page := w.pageData(r, "Figma and FigJam Setup", "/integrations")
	pages.FigmaSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleSentrySetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("sentry")
	hasToken := exists && ic.Credentials["auth_token"] != ""
	clientID := ""
	organization := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
		organization = ic.Credentials["organization"]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("sentry")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	page := w.pageData(r, "Sentry Setup", "/integrations")
	data := pages.SentrySetupData{
		HasToken:     hasToken,
		Healthy:      healthy,
		TokenSource:  tokenSource,
		Organization: organization,
		ClientID:     clientID,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.SentrySetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleSentryOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("sentry")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Sentry OAuth client_id is not configured"})
		return
	}

	dcr, err := sentryInt.StartOAuthFlow(ic.Credentials[mcp.CredKeyClientID])
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(dcr)
}

func (w *WebServer) handleSentryOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := sentryInt.PollOAuthFlow()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleSentryOAuthSave(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	var body struct {
		Token        string `json:"token"`
		Organization string `json:"organization"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Token == "" || body.Organization == "" {
		rw.WriteHeader(400)
		json.NewEncoder(rw).Encode(map[string]string{"error": "Token and organization are required"})
		return
	}

	ic, _ := w.services.Config.GetIntegration("sentry")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["auth_token"] = body.Token
	ic.Credentials["organization"] = body.Organization
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("sentry", ic)

	json.NewEncoder(rw).Encode(map[string]string{"status": "ok"})
}

func (w *WebServer) handleSentrySaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/sentry/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	authToken := strings.TrimSpace(r.FormValue("auth_token"))
	organization := strings.TrimSpace(r.FormValue("organization"))
	if authToken == "" {
		http.Redirect(rw, r, "/integrations/sentry/setup?error=Auth+token+is+required", http.StatusSeeOther)
		return
	}
	if organization == "" {
		http.Redirect(rw, r, "/integrations/sentry/setup?error=Organization+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("sentry")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["auth_token"] = authToken
	ic.Credentials["organization"] = organization
	ic.Credentials[mcp.CredKeyTokenSource] = "token"
	_ = w.services.Config.SetIntegration("sentry", ic)

	http.Redirect(rw, r, "/integrations/sentry/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleSlackSaveTokens(rw http.ResponseWriter, r *http.Request) {
	if !w.slackLocalOnly(rw, r, true) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	token := strings.TrimSpace(r.FormValue("token"))
	cookie := strings.TrimSpace(r.FormValue("cookie"))
	extractedJSON := strings.TrimSpace(r.FormValue("extracted_json"))

	// If user pasted the JSON blob from the browser snippet, parse it.
	if extractedJSON != "" {
		var parsed struct {
			Token  string `json:"token"`
			Cookie string `json:"cookie"`
		}
		if err := json.Unmarshal([]byte(extractedJSON), &parsed); err != nil {
			http.Redirect(rw, r, "/integrations/slack/setup?error=Invalid+JSON.+Make+sure+you+copied+the+entire+value+from+the+prompt.", http.StatusSeeOther)
			return
		}
		token = parsed.Token
		cookie = parsed.Cookie
	}

	if token == "" {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Token+is+required", http.StatusSeeOther)
		return
	}

	_, err := slackSaveTokens(token, cookie, "")
	if err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Failed+to+save:+"+err.Error(), http.StatusSeeOther)
		return
	}

	// Also update config.
	ic, _ := w.services.Config.GetIntegration("slack")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["token"] = token
	ic.Credentials["cookie"] = cookie
	ic.Credentials[mcp.CredKeyTokenSource] = "browser"
	_ = w.services.Config.SetIntegration("slack", ic)

	w.applySlackAndRedirect(rw, r, "Tokens saved successfully")
}

func (w *WebServer) handleSlackSetDefault(rw http.ResponseWriter, r *http.Request) {
	if !w.slackLocalOnly(rw, r, true) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	teamID := strings.TrimSpace(r.FormValue("team_id"))
	if teamID == "" {
		http.Redirect(rw, r, "/integrations/slack/setup?error=No+workspace+selected", http.StatusSeeOther)
		return
	}

	if err := slackSetDefault(teamID); err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	// Also update config.
	ic, _ := w.services.Config.GetIntegration("slack")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials["team_id"] = teamID
	_ = w.services.Config.SetIntegration("slack", ic)

	w.applySlackAndRedirect(rw, r, "Default workspace updated")
}

// handleSlackSetEnabled flips only the enabled flag. The Slack setup page has
// no cred_* fields, so the generic integration save would wipe credentials.
func (w *WebServer) handleSlackSetEnabled(rw http.ResponseWriter, r *http.Request) {
	if !w.slackLocalOnly(rw, r, true) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	w.configMu.Lock()
	ic, _ := w.services.Config.GetIntegration("slack")
	ic = cloneIntegrationConfig(ic)
	ic.Enabled = r.FormValue("enabled") == "true"
	err := w.services.Config.SetIntegration("slack", ic)
	w.configMu.Unlock()
	if err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Failed+to+save:+"+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	applyErr := w.applySlackToRunning(r.Context())
	w.notifyConfigChanged()
	if applyErr != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+url.QueryEscape("Saved, but Slack did not start: "+applyErr.Error()), http.StatusSeeOther)
		return
	}

	http.Redirect(rw, r, "/integrations/slack/setup?result=Configuration+saved", http.StatusSeeOther)
}

// applySlackAndRedirect applies the saved Slack state to the running
// integration, refreshes search visibility, and reports the outcome.
func (w *WebServer) applySlackAndRedirect(rw http.ResponseWriter, r *http.Request, result string) {
	applyErr := w.applySlackToRunning(r.Context())
	w.notifyConfigChanged()
	if applyErr != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+url.QueryEscape(result+", but Slack did not reload: "+applyErr.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(rw, r, "/integrations/slack/setup?result="+url.QueryEscape(result), http.StatusSeeOther)
}

// applySlackToRunning pushes the saved Slack config into the registered
// integration. Rebuilding the search index alone leaves the running client on
// its old credentials and its cookie refresh running after a disable.
func (w *WebServer) applySlackToRunning(ctx context.Context) error {
	integration, ok := w.services.Registry.Get("slack")
	if !ok {
		return nil
	}
	ic, _ := w.services.Config.GetIntegration("slack")
	if ic == nil || !ic.Enabled {
		if s, ok := integration.(interface{ Stop() }); ok {
			s.Stop()
		}
		return nil
	}
	return mcp.ConfigureIntegration(ctx, integration, cloneIntegrationConfig(ic))
}

// Replaced in tests so no test contacts Slack or writes the real token file.
var (
	slackVerifyUserToken  = slackInt.VerifyUserToken
	slackSaveUserToken    = slackInt.SaveUserTokenForWeb
	slackUserTokenRevoked = slackInt.UserTokenRevoked
	slackExtractAll       = slackInt.ExtractAllFromBrowsersForWeb
	slackSaveTokens       = slackInt.SaveTokensForWeb
	slackSetDefault       = slackInt.SetDefaultWorkspaceForWeb
)

// handleSlackAddUserToken verifies a pasted user OAuth token (xoxp-) and saves
// it under the workspace auth.test reports. It never writes config.json
// credentials or changes Enabled.
func (w *WebServer) handleSlackAddUserToken(rw http.ResponseWriter, r *http.Request) {
	if !w.slackLocalOnly(rw, r, true) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}
	token := strings.TrimSpace(r.FormValue("user_token"))
	if token == "" {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+url.QueryEscape("Paste a user token (xoxp-…)"), http.StatusSeeOther)
		return
	}

	if dead, err := slackUserTokenRevoked(token); err != nil || dead {
		msg := "Token not added: Slack already rejected this token. Create a new one in the app's OAuth & Permissions page."
		if err != nil {
			msg = "Token not added: " + err.Error()
		}
		http.Redirect(rw, r, "/integrations/slack/setup?error="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}

	verified, err := slackVerifyUserToken(r.Context(), token)
	if err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+url.QueryEscape("Token not added: "+err.Error()), http.StatusSeeOther)
		return
	}
	if err := slackSaveUserToken(verified); err != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+url.QueryEscape("Failed to save: "+err.Error()), http.StatusSeeOther)
		return
	}
	applyErr := w.applySlackToRunning(r.Context())
	w.notifyConfigChanged()
	if applyErr != nil {
		http.Redirect(rw, r, "/integrations/slack/setup?error="+url.QueryEscape("Added "+verified.TeamName+", but Slack did not reload: "+applyErr.Error()), http.StatusSeeOther)
		return
	}

	http.Redirect(rw, r, "/integrations/slack/setup?result="+url.QueryEscape("Added "+verified.TeamName), http.StatusSeeOther)
}

func (w *WebServer) handleNotionSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("notion")
	signedIn := exists && ic.Credentials["mcp_access_token"] != ""
	hasToken := exists && (signedIn || ic.Credentials["token_v2"] != "" || ic.Credentials["access_token"] != "")

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("notion")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	page := w.pageData(r, "Notion Setup", "/integrations")
	data := pages.NotionSetupData{
		HasToken:       hasToken,
		SignedIn:       signedIn,
		Healthy:        healthy,
		ExtractSnippet: notionExtractionSnippet,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.NotionSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleNotionSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/notion/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	tokenV2 := strings.TrimSpace(r.FormValue("token_v2"))
	if tokenV2 == "" {
		http.Redirect(rw, r, "/integrations/notion/setup?error=token_v2+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("notion")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["token_v2"] = tokenV2
	// The hosted MCP sign-in takes precedence, so it must be cleared for the
	// browser token the user just chose to take effect.
	ic.Credentials["mcp_access_token"] = ""
	if ic.Credentials[mcp.CredKeyTokenSource] == "oauth" {
		ic.Credentials[mcp.CredKeyTokenSource] = ""
	}
	_ = w.services.Config.SetIntegration("notion", ic)

	http.Redirect(rw, r, "/integrations/notion/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handlePostgresSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("postgres")
	enabled := exists && ic.Enabled

	// Avoid calling Configure() on every page load — with multi-postgres each
	// invocation re-opens connections to all configured databases and pings them
	// (5s timeout each), which can hang the setup page noticeably. The integration
	// is already configured at startup; just probe the existing connection's health.
	var healthy bool
	if enabled {
		integration, ok := w.services.Registry.Get("postgres")
		if ok {
			ctx, cancel := context.WithTimeout(r.Context(), 1*time.Second)
			healthy = integration.Healthy(ctx)
			cancel()
		}
	}

	data := pages.PostgresSetupData{
		Enabled: enabled,
		Healthy: healthy,
	}

	if exists && ic.Credentials != nil {
		data.Default = pages.PostgresConnection{
			ConnectionString: ic.Credentials["connection_string"],
			Host:             ic.Credentials["host"],
			Port:             ic.Credentials["port"],
			User:             ic.Credentials["user"],
			Password:         ic.Credentials["password"],
			Database:         ic.Credentials["database"],
			SSLMode:          ic.Credentials["sslmode"],
			ReadOnly:         ic.Credentials["read_only"],
		}
		if raw := ic.Credentials["connections"]; raw != "" {
			var conns []pages.PostgresConnection
			if err := json.Unmarshal([]byte(raw), &conns); err == nil {
				data.Connections = conns
			}
		}
	}

	integration, ok := w.services.Registry.Get("postgres")
	if ok {
		for _, t := range integration.Tools() {
			data.Tools = append(data.Tools, pages.ToolInfo{
				Name:        string(t.Name),
				Description: t.Description,
			})
		}
	}

	page := w.pageData(r, "Postgres Setup", "/integrations")
	pages.PostgresSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleClickHouseSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("clickhouse")
	enabled := exists && ic.Enabled

	var healthy bool
	if enabled {
		integration, ok := w.services.Registry.Get("clickhouse")
		if ok {
			ctx, cancel := context.WithTimeout(r.Context(), 1*time.Second)
			healthy = integration.Healthy(ctx)
			cancel()
		}
	}

	data := pages.ClickHouseSetupData{
		Enabled: enabled,
		Healthy: healthy,
	}

	if exists && ic.Credentials != nil {
		data.Default = pages.ClickHouseConnection{
			Host:       ic.Credentials["host"],
			Port:       ic.Credentials["port"],
			Username:   ic.Credentials["username"],
			Password:   ic.Credentials["password"],
			Database:   ic.Credentials["database"],
			Secure:     ic.Credentials["secure"],
			SkipVerify: ic.Credentials["skip_verify"],
		}
		if raw := ic.Credentials["connections"]; raw != "" {
			var conns []pages.ClickHouseConnection
			if err := json.Unmarshal([]byte(raw), &conns); err == nil {
				data.Connections = conns
			}
		}
	}

	integration, ok := w.services.Registry.Get("clickhouse")
	if ok {
		for _, t := range integration.Tools() {
			data.Tools = append(data.Tools, pages.ToolInfo{
				Name:        string(t.Name),
				Description: t.Description,
			})
		}
	}

	page := w.pageData(r, "ClickHouse Setup", "/integrations")
	pages.ClickHouseSetup(page, data).Render(r.Context(), rw)
}

type remoteOAuthProfile struct {
	CallbackPath       string
	ResourcePath       string
	Options            remotemcp.OAuthOptions
	CredentialKey      string
	ClearCredentialKey string
	// Renewable saves the refresh token, expiry and OAuth client with the
	// access token, for adapters that renew the login with
	// remotemcp.TokenRenewal.
	Renewable bool
}

var remoteOAuthProfiles = map[string]remoteOAuthProfile{
	"linear": {
		CallbackPath:       "/api/remote/linear/oauth/callback",
		Options:            remotemcp.OAuthOptions{Scope: "read,write"},
		CredentialKey:      "mcp_access_token",
		ClearCredentialKey: "api_key",
	},
	"figma": {
		CallbackPath:  "/callback",
		ResourcePath:  "/mcp",
		Options:       remotemcp.OAuthOptions{Scope: "mcp:connect", ClientName: "Codex"},
		CredentialKey: "mcp_access_token",
	},
	"notion": {
		CallbackPath:  "/api/remote/notion/oauth/callback",
		ResourcePath:  "/mcp",
		Options:       remotemcp.OAuthOptions{Scope: "default"},
		CredentialKey: "mcp_access_token",
	},
	// Mobbin's authorization server is a separate Supabase issuer found
	// through protected resource metadata; it advertises only openid.
	"mobbin": {
		CallbackPath:  "/api/remote/mobbin/oauth/callback",
		ResourcePath:  "/mcp",
		Options:       remotemcp.OAuthOptions{Scope: "openid"},
		CredentialKey: "mcp_access_token",
	},
	"higgsfield": {
		CallbackPath:  "/api/remote/higgsfield/oauth/callback",
		ResourcePath:  "/mcp",
		Options:       remotemcp.OAuthOptions{Scope: "openid email offline_access"},
		CredentialKey: "mcp_access_token",
		Renewable:     true,
	},
	// Ashby's MCP endpoint is /mcp/v1 and its OpenID provider issues a
	// refresh token for offline_access only with prompt=consent. Signing in
	// clears a saved API key, which would otherwise select API key mode.
	"ashby": {
		CallbackPath:       "/api/remote/ashby/oauth/callback",
		ResourcePath:       "/mcp/v1",
		Options:            remotemcp.OAuthOptions{Scope: "openid mcp offline_access", Prompt: "consent"},
		CredentialKey:      "mcp_access_token",
		ClearCredentialKey: "api_key",
		Renewable:          true,
	},
	// Panther Remote MCP lives on each instance's api. subdomain, so sign-in
	// starts from handlePantherOAuthStart with the saved instance. Panther
	// does not document scope strings (its consent screen picks the
	// permissions), so the advertised scopes are requested. Signing in
	// clears a saved API token, which would otherwise select API token mode.
	"panther": {
		CallbackPath:       "/api/remote/panther/oauth/callback",
		Options:            remotemcp.OAuthOptions{AdvertisedScope: true, ClientName: "Switchboard"},
		CredentialKey:      "mcp_access_token",
		ClearCredentialKey: "api_token",
		Renewable:          true,
	},
	// Metabase's built-in MCP server lives on each instance, so sign-in
	// starts from handleMetabaseOAuthStart with the saved URL and resource
	// <instance>/api/metabase-mcp. The protected resource advertises the five
	// coarse MCP scopes (agent:content:read, agent:query:run,
	// agent:content:write, agent:sql:run, agent:delivery:write), which are
	// what its tools check; the authorization server's longer list holds
	// scopes no MCP tool accepts. Signing in clears a saved API key, which
	// would otherwise select API key mode.
	"metabase": {
		CallbackPath:       "/api/remote/metabase/oauth/callback",
		Options:            remotemcp.OAuthOptions{AdvertisedScope: true, ClientName: "Switchboard"},
		CredentialKey:      "mcp_access_token",
		ClearCredentialKey: "api_key",
		Renewable:          true,
	},
}

func (w *WebServer) handleRemoteMCPOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	name := r.PathValue("name")

	integration, ok := w.services.Registry.Get(name)
	if !ok {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Unknown integration: " + name})
		return
	}

	serverURL := remotemcp.ServerURL(integration)
	if serverURL == "" {
		serverURL = linearInt.MCPServerURL(integration)
	}
	if serverURL == "" {
		serverURL = figma.MCPServerURL(integration)
	}
	if serverURL == "" {
		serverURL = notionInt.MCPServerURL(integration)
	}
	if serverURL == "" {
		serverURL = mobbin.MCPServerURL(integration)
	}
	if serverURL == "" {
		serverURL = higgsfield.MCPServerURL(integration)
	}
	if serverURL == "" {
		serverURL = ashby.MCPServerURL(integration)
	}
	if serverURL == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Not a remote MCP integration"})
		return
	}

	profile, ok := remoteOAuthProfiles[name]
	if !ok {
		profile = remoteOAuthProfile{
			CallbackPath:  "/api/remote/" + name + "/oauth/callback",
			Options:       remotemcp.OAuthOptions{Scope: "read,write"},
			CredentialKey: "mcp_access_token",
		}
	}
	if profile.ResourcePath != "" {
		profile.Options.Resource = serverURL + profile.ResourcePath
	}
	redirectURI := fmt.Sprintf("http://localhost:%d%s", w.port, profile.CallbackPath)
	authorizeURL, err := remotemcp.StartOAuth(name, serverURL, redirectURI, profile.Options)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(map[string]string{"authorize_url": authorizeURL})
}

func (w *WebServer) handleFigmaOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	r.SetPathValue("name", "figma")
	w.handleRemoteMCPOAuthCallback(rw, r)
}

func (w *WebServer) handleRemoteMCPOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	setupPath := "/integrations/" + name + "/setup"

	if code == "" || r.URL.Query().Has("error") {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, setupPath+"?error="+url.QueryEscape(errMsg), http.StatusSeeOther)
		return
	}

	if err := remotemcp.HandleOAuthCallback(name, code, state); err != nil {
		http.Redirect(rw, r, setupPath+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}

	status, token, errStr := remotemcp.PollOAuth(name)
	if status != "complete" || token == "" {
		msg := "Failed to get access token"
		if errStr != "" {
			msg = errStr
		}
		http.Redirect(rw, r, setupPath+"?error="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}

	login, _ := remotemcp.LoginCredentials(name)
	if err := w.saveRemoteMCPOAuth(r.Context(), name, token, login); err != nil {
		http.Redirect(rw, r, setupPath+"?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}

	w.notifyConfigChanged()
	http.Redirect(rw, r, setupPath+"?result=Connected+via+MCP+OAuth", http.StatusSeeOther)
}

func (w *WebServer) saveRemoteMCPOAuth(ctx context.Context, name, token string, login mcp.Credentials) error {
	w.configMu.Lock()
	defer w.configMu.Unlock()

	integration, ok := w.services.Registry.Get(name)
	if !ok {
		return fmt.Errorf("unknown integration: %s", name)
	}
	previous, _ := w.services.Config.GetIntegration(name)
	next := cloneIntegrationConfig(previous)
	profile, ok := remoteOAuthProfiles[name]
	if !ok {
		profile = remoteOAuthProfile{CredentialKey: "mcp_access_token"}
	}
	next.Enabled = true
	next.Credentials[profile.CredentialKey] = token
	if profile.Renewable {
		for _, key := range []string{remotemcp.CredKeyRefreshToken, remotemcp.CredKeyTokenExpiry, remotemcp.CredKeyTokenIssued, remotemcp.CredKeyClientID, remotemcp.CredKeyClientSecret} {
			next.Credentials[key] = login[key]
		}
	}
	if profile.ClearCredentialKey != "" {
		next.Credentials[profile.ClearCredentialKey] = ""
	}
	next.Credentials[mcp.CredKeyTokenSource] = "oauth"
	if err := w.services.Config.SetIntegration(name, next); err != nil {
		return fmt.Errorf("failed to save OAuth credentials: %w", err)
	}
	w.health.mu.Lock()
	delete(w.health.entries, name)
	w.health.mu.Unlock()
	if err := mcp.ConfigureIntegration(ctx, integration, next); err != nil {
		return fmt.Errorf("credentials saved, but failed to configure integration: %w", err)
	}
	return nil
}

func (w *WebServer) handleRemoteMCPOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	name := r.PathValue("name")
	status, token, errStr := remotemcp.PollOAuth(name)
	json.NewEncoder(rw).Encode(map[string]string{"status": status, "token": token, "error": errStr})
}

func (w *WebServer) handleGmailSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gmail")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gmail")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gmail/oauth/callback", w.port)

	page := w.pageData(r, "Gmail Setup", "/integrations")
	data := pages.GmailSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GmailSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGmailOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gmail")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Gmail OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gmail/oauth/callback", w.port)
	result, err := gmail.StartGmailOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGmailOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gmail/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gmail.HandleGmailCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gmail/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gmail.PollGmailOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gmail/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gmail")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gmail", ic)

	http.Redirect(rw, r, "/integrations/gmail/setup?result=Connected+to+Gmail+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGmailOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gmail.PollGmailOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGmailSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gmail/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gmail/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gmail")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gmail", ic)

	http.Redirect(rw, r, "/integrations/gmail/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGmailSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gmail/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gmail/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gmail")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gmail", ic)

	http.Redirect(rw, r, "/integrations/gmail/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGcalSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gcal")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gcal")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gcal/oauth/callback", w.port)

	page := w.pageData(r, "Google Calendar Setup", "/integrations")
	data := pages.GcalSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GcalSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGcalOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gcal")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Calendar OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gcal/oauth/callback", w.port)
	result, err := gcal.StartGcalOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGcalOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gcal/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gcal.HandleGcalCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gcal/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gcal.PollGcalOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gcal/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gcal")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gcal", ic)

	http.Redirect(rw, r, "/integrations/gcal/setup?result=Connected+to+Google+Calendar+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGcalOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gcal.PollGcalOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGcalSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gcal/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gcal/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gcal")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gcal", ic)

	http.Redirect(rw, r, "/integrations/gcal/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGcalSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gcal/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gcal/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gcal")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gcal", ic)

	http.Redirect(rw, r, "/integrations/gcal/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGdriveSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gdrive")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gdrive")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gdrive/oauth/callback", w.port)

	page := w.pageData(r, "Google Drive Setup", "/integrations")
	data := pages.GdriveSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GdriveSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGdriveOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gdrive")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Drive OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gdrive/oauth/callback", w.port)
	result, err := gdrive.StartGdriveOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGdriveOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gdrive/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gdrive.HandleGdriveCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gdrive/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gdrive.PollGdriveOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gdrive/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gdrive")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gdrive", ic)

	http.Redirect(rw, r, "/integrations/gdrive/setup?result=Connected+to+Google+Drive+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGdriveOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gdrive.PollGdriveOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGdriveSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gdrive/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gdrive/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gdrive")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gdrive", ic)

	http.Redirect(rw, r, "/integrations/gdrive/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGdriveSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gdrive/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gdrive/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gdrive")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gdrive", ic)

	http.Redirect(rw, r, "/integrations/gdrive/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGdocsSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gdocs")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gdocs")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gdocs/oauth/callback", w.port)

	page := w.pageData(r, "Google Docs Setup", "/integrations")
	data := pages.GdocsSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GdocsSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGdocsOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gdocs")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Docs OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gdocs/oauth/callback", w.port)
	result, err := gdocs.StartGdocsOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGdocsOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gdocs/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gdocs.HandleGdocsCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gdocs/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gdocs.PollGdocsOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gdocs/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gdocs")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gdocs", ic)

	http.Redirect(rw, r, "/integrations/gdocs/setup?result=Connected+to+Google+Docs+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGdocsOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gdocs.PollGdocsOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGdocsSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gdocs/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gdocs/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gdocs")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gdocs", ic)

	http.Redirect(rw, r, "/integrations/gdocs/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGdocsSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gdocs/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gdocs/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gdocs")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gdocs", ic)

	http.Redirect(rw, r, "/integrations/gdocs/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGsheetsSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gsheets")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gsheets")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gsheets/oauth/callback", w.port)

	page := w.pageData(r, "Google Sheets Setup", "/integrations")
	data := pages.GsheetsSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GsheetsSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGsheetsOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gsheets")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Sheets OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gsheets/oauth/callback", w.port)
	result, err := gsheets.StartGsheetsOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGsheetsOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gsheets/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gsheets.HandleGsheetsCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gsheets/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gsheets.PollGsheetsOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gsheets/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gsheets")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gsheets", ic)

	http.Redirect(rw, r, "/integrations/gsheets/setup?result=Connected+to+Google+Sheets+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGsheetsOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gsheets.PollGsheetsOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGsheetsSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gsheets/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gsheets/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gsheets")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gsheets", ic)

	http.Redirect(rw, r, "/integrations/gsheets/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGsheetsSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gsheets/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gsheets/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gsheets")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gsheets", ic)

	http.Redirect(rw, r, "/integrations/gsheets/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGslidesSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gslides")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gslides")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gslides/oauth/callback", w.port)

	page := w.pageData(r, "Google Slides Setup", "/integrations")
	data := pages.GslidesSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GslidesSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGslidesOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gslides")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Slides OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gslides/oauth/callback", w.port)
	result, err := gslides.StartGslidesOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGslidesOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gslides/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gslides.HandleGslidesCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gslides/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gslides.PollGslidesOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gslides/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gslides")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gslides", ic)

	http.Redirect(rw, r, "/integrations/gslides/setup?result=Connected+to+Google+Slides+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGslidesOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gslides.PollGslidesOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGslidesSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gslides/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gslides/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gslides")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gslides", ic)

	http.Redirect(rw, r, "/integrations/gslides/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGslidesSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gslides/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gslides/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gslides")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gslides", ic)

	http.Redirect(rw, r, "/integrations/gslides/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGformsSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gforms")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gforms")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gforms/oauth/callback", w.port)

	page := w.pageData(r, "Google Forms Setup", "/integrations")
	data := pages.GformsSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GformsSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGformsOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gforms")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Forms OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gforms/oauth/callback", w.port)
	result, err := gforms.StartGformsOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGformsOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gforms/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gforms.HandleGformsCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gforms/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gforms.PollGformsOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gforms/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gforms")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gforms", ic)

	http.Redirect(rw, r, "/integrations/gforms/setup?result=Connected+to+Google+Forms+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGformsOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gforms.PollGformsOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGformsSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gforms/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gforms/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gforms")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gforms", ic)

	http.Redirect(rw, r, "/integrations/gforms/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGformsSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gforms/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gforms/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gforms")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gforms", ic)

	http.Redirect(rw, r, "/integrations/gforms/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGtasksSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gtasks")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gtasks")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gtasks/oauth/callback", w.port)

	page := w.pageData(r, "Google Tasks Setup", "/integrations")
	data := pages.GtasksSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GtasksSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGtasksOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gtasks")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Tasks OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gtasks/oauth/callback", w.port)
	result, err := gtasks.StartGtasksOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGtasksOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gtasks/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gtasks.HandleGtasksCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gtasks/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gtasks.PollGtasksOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gtasks/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gtasks")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gtasks", ic)

	http.Redirect(rw, r, "/integrations/gtasks/setup?result=Connected+to+Google+Tasks+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGtasksOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gtasks.PollGtasksOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGtasksSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gtasks/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gtasks/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gtasks")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gtasks", ic)

	http.Redirect(rw, r, "/integrations/gtasks/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGtasksSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gtasks/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gtasks/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gtasks")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gtasks", ic)

	http.Redirect(rw, r, "/integrations/gtasks/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGchatSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gchat")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gchat")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gchat/oauth/callback", w.port)

	page := w.pageData(r, "Google Chat Setup", "/integrations")
	data := pages.GchatSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GchatSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGchatOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gchat")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Chat OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gchat/oauth/callback", w.port)
	result, err := gchat.StartGchatOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGchatOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gchat/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gchat.HandleGchatCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gchat/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gchat.PollGchatOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gchat/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gchat")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gchat", ic)

	http.Redirect(rw, r, "/integrations/gchat/setup?result=Connected+to+Google+Chat+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGchatOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gchat.PollGchatOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGchatSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gchat/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gchat/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gchat")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gchat", ic)

	http.Redirect(rw, r, "/integrations/gchat/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGchatSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gchat/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gchat/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gchat")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gchat", ic)

	http.Redirect(rw, r, "/integrations/gchat/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGpeopleSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gpeople")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gpeople")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gpeople/oauth/callback", w.port)

	page := w.pageData(r, "Google People Setup", "/integrations")
	data := pages.GpeopleSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GpeopleSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGpeopleOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gpeople")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google People OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gpeople/oauth/callback", w.port)
	result, err := gpeople.StartGpeopleOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGpeopleOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gpeople/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gpeople.HandleGpeopleCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gpeople/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gpeople.PollGpeopleOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gpeople/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gpeople")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gpeople", ic)

	http.Redirect(rw, r, "/integrations/gpeople/setup?result=Connected+to+Google+People+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGpeopleOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gpeople.PollGpeopleOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGpeopleSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gpeople/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gpeople/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gpeople")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gpeople", ic)

	http.Redirect(rw, r, "/integrations/gpeople/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGpeopleSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gpeople/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gpeople/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gpeople")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gpeople", ic)

	http.Redirect(rw, r, "/integrations/gpeople/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

func (w *WebServer) handleGmeetSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("gmeet")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("gmeet")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gmeet/oauth/callback", w.port)

	page := w.pageData(r, "Google Meet Setup", "/integrations")
	data := pages.GmeetSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.GmeetSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGmeetOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("gmeet")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google Meet OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/gmeet/oauth/callback", w.port)
	result, err := gmeet.StartGmeetOAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGmeetOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/gmeet/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := gmeet.HandleGmeetCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/gmeet/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := gmeet.PollGmeetOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/gmeet/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gmeet")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	_ = w.services.Config.SetIntegration("gmeet", ic)

	http.Redirect(rw, r, "/integrations/gmeet/setup?result=Connected+to+Google+Meet+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleGmeetOAuthPoll(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	result := gmeet.PollGmeetOAuth()
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGmeetSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gmeet/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/gmeet/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gmeet")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	_ = w.services.Config.SetIntegration("gmeet", ic)

	http.Redirect(rw, r, "/integrations/gmeet/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleGmeetSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/gmeet/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/gmeet/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("gmeet")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	_ = w.services.Config.SetIntegration("gmeet", ic)

	http.Redirect(rw, r, "/integrations/gmeet/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Google.", http.StatusSeeOther)
}

// --- Unified Google Workspace setup ---------------------------------------
//
// One OAuth client, one consent screen, N services. The client_id/secret is
// written to every Google service's config; a single token is fanned out to
// each service the user authorizes so the existing per-adapter refresh path
// works unchanged.

const googleSetupPath = "/integrations/google/setup"

func googleFlash(result, errMsg string) string {
	if errMsg != "" {
		return googleSetupPath + "?error=" + strings.ReplaceAll(errMsg, " ", "+")
	}
	return googleSetupPath + "?result=" + strings.ReplaceAll(result, " ", "+")
}

func (w *WebServer) handleGoogleSetup(rw http.ResponseWriter, r *http.Request) {
	svcDefs := googleoauth.Services()
	var hasOAuth bool
	var clientID string
	var sharedToken string
	statuses := make([]pages.GoogleServiceStatus, 0, len(svcDefs))

	type probe struct {
		hasToken bool
		healthy  bool
	}
	probes := make([]probe, len(svcDefs))
	anyUnhealthyWithToken := false

	for i, def := range svcDefs {
		ic, exists := w.services.Config.GetIntegration(def.Name)
		hasToken := exists && ic.Credentials["access_token"] != ""
		if exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != "" {
			hasOAuth = true
			if clientID == "" {
				clientID = ic.Credentials[mcp.CredKeyClientID]
			}
		}

		var healthy bool
		if hasToken {
			if sharedToken == "" {
				sharedToken = ic.Credentials["access_token"]
			}
			if integration, ok := w.services.Registry.Get(def.Name); ok {
				if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
					healthy = integration.Healthy(r.Context())
				}
			}
			if !healthy {
				anyUnhealthyWithToken = true
			}
		}
		probes[i] = probe{hasToken: hasToken, healthy: healthy}
	}

	// A service can hold a perfectly valid token yet still report unhealthy
	// when its Google API has not been enabled in the Cloud project (a 403
	// "API has not been used ... or it is disabled"). Probe the shared token
	// once so the UI can show an actionable "Enable the API" hint instead of
	// a misleading "Invalid token" badge. The token is shared across every
	// service, so a single probe is authoritative for all of them.
	tokenValid := false
	if anyUnhealthyWithToken && sharedToken != "" {
		tokenValid = googleoauth.TokenValid(r.Context(), sharedToken)
	}

	healthyCount := 0
	anyAPIDisabled := false
	for i, def := range svcDefs {
		p := probes[i]
		apiDisabled := p.hasToken && !p.healthy && tokenValid
		if apiDisabled {
			anyAPIDisabled = true
		}
		statuses = append(statuses, pages.GoogleServiceStatus{
			Name:        def.Name,
			DisplayName: def.DisplayName,
			Connected:   p.hasToken,
			Healthy:     p.healthy,
			// APIDisabled is true when the token works but this service's
			// API call still fails — almost always because the API is not
			// enabled in the Google Cloud project.
			APIDisabled: apiDisabled,
		})
		if p.healthy {
			healthyCount++
		}
	}

	data := pages.GoogleSetupData{
		HasOAuth:       hasOAuth,
		ClientID:       clientID,
		RedirectURI:    fmt.Sprintf("http://localhost:%d/api/google/oauth/callback", w.port),
		Services:       statuses,
		ConnectedCount: healthyCount,
		TotalCount:     len(svcDefs),
		AnyAPIDisabled: anyAPIDisabled,
		Accounts:       w.googleAdditionalAccounts(svcDefs),
	}
	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	page := w.pageData(r, "Google Workspace Setup", "/integrations")
	pages.GoogleSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleGoogleSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, googleFlash("", "Invalid form data"), http.StatusSeeOther)
		return
	}
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, googleFlash("", "Client ID and Client Secret are required"), http.StatusSeeOther)
		return
	}
	for _, def := range googleoauth.Services() {
		ic, _ := w.services.Config.GetIntegration(def.Name)
		if ic == nil {
			ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
		}
		ic.Credentials[mcp.CredKeyClientID] = clientID
		ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
		_ = w.services.Config.SetIntegration(def.Name, ic)
	}
	http.Redirect(rw, r, googleFlash("OAuth credentials saved. Choose services and sign in with Google.", ""), http.StatusSeeOther)
}

func (w *WebServer) handleGoogleOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	var body struct {
		Services []string `json:"services"`
		// Account, when set, connects an additional named Google account
		// instead of replacing the default one.
		Account string `json:"account"`
		Label   string `json:"label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Services) == 0 {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Select at least one service to connect"})
		return
	}
	body.Account = strings.TrimSpace(body.Account)
	body.Label = strings.TrimSpace(body.Label)
	if body.Account != "" {
		if errMsg := w.validateGoogleAdditionalAccount(body.Account, body.Services); errMsg != "" {
			json.NewEncoder(rw).Encode(map[string]string{"error": errMsg})
			return
		}
	}

	// Client credentials are shared across all Google services; read them
	// from the first selected service that has them configured.
	var clientID, clientSecret string
	for _, name := range body.Services {
		if ic, ok := w.services.Config.GetIntegration(name); ok {
			if ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != "" {
				clientID = ic.Credentials[mcp.CredKeyClientID]
				clientSecret = ic.Credentials[mcp.CredKeyClientSecret]
				break
			}
		}
	}
	if clientID == "" || clientSecret == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Google OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/google/oauth/callback", w.port)
	result, err := googleoauth.StartGroupForAccount(clientID, clientSecret, redirectURI, body.Services, body.Account, body.Label)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleGoogleOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, googleFlash("", errMsg), http.StatusSeeOther)
		return
	}

	if err := googleoauth.HandleGroupCallback(code, state); err != nil {
		http.Redirect(rw, r, googleFlash("", err.Error()), http.StatusSeeOther)
		return
	}

	result := googleoauth.PollGroup()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, googleFlash("", "Failed to get access token"), http.StatusSeeOther)
		return
	}

	// Only enable services whose scopes Google actually granted. If Google
	// did not echo a scope string, fall back to enabling all services the
	// flow requested (older token responses omit scope on refresh).
	requested := make([]string, 0, len(googleoauth.Services()))
	for _, def := range googleoauth.Services() {
		requested = append(requested, def.Name)
	}
	granted := googleoauth.GrantedServices(requested, result.Scope)
	if len(granted) == 0 && result.Scope == "" {
		granted = requested
	}
	if len(granted) == 0 {
		http.Redirect(rw, r, googleFlash("", "Google did not grant access to any selected service"), http.StatusSeeOther)
		return
	}

	if result.Account != "" {
		w.saveGoogleAdditionalAccount(rw, r, result, granted)
		return
	}

	for _, name := range granted {
		ic, _ := w.services.Config.GetIntegration(name)
		if ic == nil {
			ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
		}
		ic.Enabled = true
		ic.Credentials["access_token"] = result.AccessToken
		if result.RefreshToken != "" {
			ic.Credentials["refresh_token"] = result.RefreshToken
		}
		if result.Scope != "" {
			ic.Credentials["scope"] = result.Scope
		}
		ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
		_ = w.services.Config.SetIntegration(name, ic)
	}

	http.Redirect(rw, r, googleFlash(fmt.Sprintf("Connected %d Google service(s) via OAuth", len(granted)), ""), http.StatusSeeOther)
}

// googleAdditionalAccounts gathers the named Google accounts across every
// service, with only their non-secret metadata.
func (w *WebServer) googleAdditionalAccounts(svcDefs []googleoauth.Service) []pages.GoogleAccountStatus {
	byID := map[string]*pages.GoogleAccountStatus{}
	for _, def := range svcDefs {
		ic, ok := w.services.Config.GetIntegration(def.Name)
		if !ok || ic == nil {
			continue
		}
		for id, ident := range ic.Identities {
			acct := byID[id]
			if acct == nil {
				acct = &pages.GoogleAccountStatus{ID: id}
				byID[id] = acct
			}
			if acct.Label == "" {
				acct.Label = ident.Metadata["label"]
			}
			acct.Services = append(acct.Services, def.DisplayName)
		}
	}
	out := make([]pages.GoogleAccountStatus, 0, len(byID))
	for _, acct := range byID {
		out = append(out, *acct)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// validateGoogleAdditionalAccount checks a request to connect a named
// (non-default) Google account. Named accounts inherit the OAuth client and
// sit beside the default account, so every selected service must already
// have its default account connected. It returns a user-facing error message,
// or "" when the request is valid.
func (w *WebServer) validateGoogleAdditionalAccount(account string, services []string) string {
	if account == googleoauth.DefaultAccountID {
		return fmt.Sprintf("Account ID %q is reserved for the main Google account", account)
	}
	if !validIdentityID(account) {
		return "Account ID must use 1-64 letters, numbers, dots, underscores, or hyphens"
	}
	var missing []string
	for _, name := range services {
		ic, ok := w.services.Config.GetIntegration(name)
		if ok && ic != nil && ic.Credentials["access_token"] != "" {
			continue
		}
		display := name
		for _, def := range googleoauth.Services() {
			if def.Name == name {
				display = def.DisplayName
			}
		}
		missing = append(missing, display)
	}
	if len(missing) > 0 {
		return "Sign in with your main Google account first for: " + strings.Join(missing, ", ")
	}
	return ""
}

// saveGoogleAdditionalAccount stores a completed sign-in as the named
// identity result.Account on every granted service that already has a
// default account. The default (top-level) credentials are left untouched.
func (w *WebServer) saveGoogleAdditionalAccount(rw http.ResponseWriter, r *http.Request, result googleoauth.PollResult, granted []string) {
	w.configMu.Lock()
	defer w.configMu.Unlock()
	saved := 0
	for _, name := range granted {
		ic, ok := w.services.Config.GetIntegration(name)
		if !ok || ic == nil || ic.Credentials["access_token"] == "" {
			continue
		}
		creds := mcp.Credentials{"access_token": result.AccessToken}
		if result.RefreshToken != "" {
			creds["refresh_token"] = result.RefreshToken
		}
		ident := mcp.IntegrationIdentity{Credentials: creds}
		if result.AccountLabel != "" {
			ident.Metadata = map[string]string{"label": result.AccountLabel}
		}
		if ic.Identities == nil {
			ic.Identities = map[string]mcp.IntegrationIdentity{}
		}
		ic.Identities[result.Account] = ident
		if w.applyGoogleAccounts(r.Context(), name, ic) {
			saved++
		}
	}
	if saved > 0 {
		w.notifyConfigChanged()
	}
	if saved == 0 {
		http.Redirect(rw, r, googleFlash("", "Google did not grant access to any service with a connected main account"), http.StatusSeeOther)
		return
	}
	http.Redirect(rw, r, googleFlash(fmt.Sprintf("Added Google account %s to %d service(s)", result.Account, saved), ""), http.StatusSeeOther)
}

// removeGoogleDefaultAccount removes the default (top-level) Google account
// and promotes a named account in its place. The promoted account is the
// first named account by ID; a service without it promotes its own first
// named account, and a service with no named account is disconnected. The
// OAuth client is kept. Callers hold configMu.
func (w *WebServer) removeGoogleDefaultAccount(rw http.ResponseWriter, r *http.Request) {
	svcDefs := googleoauth.Services()
	promoted := ""
	for _, def := range svcDefs {
		ic, ok := w.services.Config.GetIntegration(def.Name)
		if !ok || ic == nil {
			continue
		}
		for id := range ic.Identities {
			if promoted == "" || id < promoted {
				promoted = id
			}
		}
	}
	if promoted == "" {
		http.Redirect(rw, r, googleFlash("", "Add another Google account before removing the default one"), http.StatusSeeOther)
		return
	}

	changed := 0
	for _, def := range svcDefs {
		ic, ok := w.services.Config.GetIntegration(def.Name)
		if !ok || ic == nil || ic.Credentials["access_token"] == "" {
			continue
		}
		next := promoted
		if _, has := ic.Identities[next]; !has {
			next = ""
			for id := range ic.Identities {
				if next == "" || id < next {
					next = id
				}
			}
		}
		for _, key := range []string{"access_token", "refresh_token", "scope"} {
			delete(ic.Credentials, key)
		}
		if next == "" {
			ic.Enabled = false
		} else {
			for _, key := range []string{"access_token", "refresh_token"} {
				if v := ic.Identities[next].Credentials[key]; v != "" {
					ic.Credentials[key] = v
				}
			}
			delete(ic.Identities, next)
		}
		if w.applyGoogleAccounts(r.Context(), def.Name, ic) {
			changed++
		}
	}
	if changed > 0 {
		w.notifyConfigChanged()
	}
	http.Redirect(rw, r, googleFlash(fmt.Sprintf("Removed the default Google account; %s is now the default", promoted), ""), http.StatusSeeOther)
}

// applyGoogleAccounts applies ic to the running adapter, so account changes
// take effect without a restart, then saves it. A config the adapter rejects
// is not saved and reports false.
func (w *WebServer) applyGoogleAccounts(ctx context.Context, name string, ic *mcp.IntegrationConfig) bool {
	if integration, ok := w.services.Registry.Get(name); ok && ic.Enabled {
		if err := mcp.ConfigureIntegration(ctx, integration, ic); err != nil {
			return false
		}
	}
	return w.services.Config.SetIntegration(name, ic) == nil
}

// handleGoogleAccountDelete removes a named Google account from every Google
// Workspace service. The default account cannot be removed here.
func (w *WebServer) handleGoogleAccountDelete(rw http.ResponseWriter, r *http.Request) {
	// The config UI has no login, so refuse cross-site and DNS-rebound
	// requests before removing any account.
	if !w.localRequest(r, true, true) {
		http.Error(rw, "Local same-origin request required", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	w.configMu.Lock()
	defer w.configMu.Unlock()
	if id == googleoauth.DefaultAccountID {
		w.removeGoogleDefaultAccount(rw, r)
		return
	}
	if !validIdentityID(id) {
		http.Redirect(rw, r, googleFlash("", "Unknown Google account"), http.StatusSeeOther)
		return
	}
	removed := 0
	for _, def := range googleoauth.Services() {
		ic, ok := w.services.Config.GetIntegration(def.Name)
		if !ok || ic == nil {
			continue
		}
		if _, has := ic.Identities[id]; !has {
			continue
		}
		delete(ic.Identities, id)
		if w.applyGoogleAccounts(r.Context(), def.Name, ic) {
			removed++
		}
	}
	if removed > 0 {
		w.notifyConfigChanged()
	}
	if removed == 0 {
		http.Redirect(rw, r, googleFlash("", "Unknown Google account"), http.StatusSeeOther)
		return
	}
	http.Redirect(rw, r, googleFlash("Removed Google account "+id, ""), http.StatusSeeOther)
}

func (w *WebServer) handleMetricsAPI(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	if w.services.Metrics == nil {
		rw.WriteHeader(http.StatusServiceUnavailable)
		_, _ = rw.Write([]byte(`{"error":"metrics not initialized"}`))
		return
	}
	cfg := w.services.Config.Get()
	rate := cfg.DollarsPerMTokInput
	if rate <= 0 {
		rate = mcp.DefaultInputDollarsPerMTok
	}
	snap := w.services.Metrics.SnapshotWithPricing(rate, cfg.ShowDollarEstimate)
	json.NewEncoder(rw).Encode(snap)
}

func (w *WebServer) handleSettings(rw http.ResponseWriter, r *http.Request) {
	cfg := w.services.Config.Get()
	page := w.pageData(r, "Settings", "/settings")
	data := pages.SettingsData{
		SessionStore:        cfg.SessionStore,
		ShowDollarEstimate:  cfg.ShowDollarEstimate,
		DollarsPerMTokInput: cfg.DollarsPerMTokInput,
	}
	if data.SessionStore == "" {
		data.SessionStore = "memory"
	}
	pages.Settings(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleSettingsSave(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/settings?error=Invalid+form+data", http.StatusSeeOther)
		return
	}
	sessionStore := r.FormValue("session_store")
	if sessionStore != "memory" && sessionStore != "file" {
		sessionStore = "memory"
	}
	showDollar := r.FormValue("show_dollar_estimate") == "true"
	var dollarsPerMTok float64
	if raw := strings.TrimSpace(r.FormValue("dollars_per_mtok_input")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= 0 {
			dollarsPerMTok = v
		}
	}
	if err := mcp.UpdateConfig(w.services.Config, func(cfg *mcp.Config) error {
		cfg.SessionStore = sessionStore
		cfg.ShowDollarEstimate = showDollar
		cfg.DollarsPerMTokInput = dollarsPerMTok
		return nil
	}); err != nil {
		http.Redirect(rw, r, "/settings?error=Failed+to+save:+"+err.Error(), http.StatusSeeOther)
		return
	}
	http.Redirect(rw, r, "/settings?success=Settings+saved.", http.StatusSeeOther)
}

func (w *WebServer) handleXSetup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("x")
	hasToken := exists && ic.Credentials["bearer_token"] != ""
	hasOAuth := exists && ic.Credentials["client_id"] != "" && ic.Credentials["client_secret"] != ""
	clientID := ""
	if exists {
		clientID = ic.Credentials["client_id"]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("x")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials["token_source"] != "" {
		tokenSource = ic.Credentials["token_source"]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/x/oauth/callback", w.port)

	var tools []pages.ToolInfo
	if integration, ok := w.services.Registry.Get("x"); ok {
		for _, t := range integration.Tools() {
			tools = append(tools, pages.ToolInfo{
				Name:        string(t.Name),
				Description: t.Description,
			})
		}
	}

	page := w.pageData(r, "X Setup", "/integrations")
	data := pages.XSetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		RedirectURI: redirectURI,
		Tools:       tools,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.XSetup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleXOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("x")
	if !exists || ic.Credentials["client_id"] == "" || ic.Credentials["client_secret"] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "X OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/x/oauth/callback", w.port)
	result, err := xInt.StartXOAuth(ic.Credentials["client_id"], ic.Credentials["client_secret"], redirectURI)
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleXOAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/x/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := xInt.HandleXCallback(code, state); err != nil {
		http.Redirect(rw, r, "/integrations/x/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := xInt.PollXOAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/x/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("x")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["bearer_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials["token_source"] = "oauth"
	_ = w.services.Config.SetIntegration("x", ic)

	http.Redirect(rw, r, "/integrations/x/setup?result=Connected+to+X+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleXSaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/x/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	bearerToken := strings.TrimSpace(r.FormValue("bearer_token"))
	if bearerToken == "" {
		http.Redirect(rw, r, "/integrations/x/setup?error=Bearer+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("x")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["bearer_token"] = bearerToken
	ic.Credentials["token_source"] = "manual"
	_ = w.services.Config.SetIntegration("x", ic)

	http.Redirect(rw, r, "/integrations/x/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) handleXSaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/x/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/x/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("x")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials["client_id"] = clientID
	ic.Credentials["client_secret"] = clientSecret
	_ = w.services.Config.SetIntegration("x", ic)

	http.Redirect(rw, r, "/integrations/x/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+X.", http.StatusSeeOther)
}

func (w *WebServer) handleMicrosoft365Setup(rw http.ResponseWriter, r *http.Request) {
	ic, exists := w.services.Config.GetIntegration("microsoft365")
	hasToken := exists && ic.Credentials["access_token"] != ""
	hasOAuth := exists && ic.Credentials[mcp.CredKeyClientID] != "" && ic.Credentials[mcp.CredKeyClientSecret] != ""
	clientID := ""
	tenantID := ""
	if exists {
		clientID = ic.Credentials[mcp.CredKeyClientID]
		tenantID = ic.Credentials["tenant_id"]
	}

	var healthy bool
	if hasToken {
		integration, ok := w.services.Registry.Get("microsoft365")
		if ok {
			if err := integration.Configure(r.Context(), ic.Credentials); err == nil {
				healthy = integration.Healthy(r.Context())
			}
		}
	}

	tokenSource := ""
	if exists && ic.Credentials[mcp.CredKeyTokenSource] != "" {
		tokenSource = ic.Credentials[mcp.CredKeyTokenSource]
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/microsoft365/oauth/callback", w.port)

	var tools []pages.ToolInfo
	if integration, ok := w.services.Registry.Get("microsoft365"); ok {
		for _, t := range integration.Tools() {
			tools = append(tools, pages.ToolInfo{
				Name:        string(t.Name),
				Description: t.Description,
			})
		}
	}

	page := w.pageData(r, "Microsoft 365 Setup", "/integrations")
	data := pages.Microsoft365SetupData{
		HasToken:    hasToken,
		Healthy:     healthy,
		TokenSource: tokenSource,
		HasOAuth:    hasOAuth,
		ClientID:    clientID,
		TenantID:    tenantID,
		RedirectURI: redirectURI,
		Tools:       tools,
	}

	if flash := r.URL.Query().Get("result"); flash != "" {
		data.FlashResult = flash
	}
	if flash := r.URL.Query().Get("error"); flash != "" {
		data.FlashError = flash
	}

	pages.Microsoft365Setup(page, data).Render(r.Context(), rw)
}

func (w *WebServer) handleMicrosoft365OAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")

	ic, exists := w.services.Config.GetIntegration("microsoft365")
	if !exists || ic.Credentials[mcp.CredKeyClientID] == "" || ic.Credentials[mcp.CredKeyClientSecret] == "" {
		json.NewEncoder(rw).Encode(map[string]string{"error": "Microsoft 365 OAuth client_id/client_secret not configured"})
		return
	}

	redirectURI := fmt.Sprintf("http://localhost:%d/api/microsoft365/oauth/callback", w.port)
	result, err := microsoft365.StartM365OAuth(ic.Credentials[mcp.CredKeyClientID], ic.Credentials[mcp.CredKeyClientSecret], redirectURI, ic.Credentials["tenant_id"])
	if err != nil {
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(rw).Encode(result)
}

func (w *WebServer) handleMicrosoft365OAuthCallback(rw http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" {
		errMsg := r.URL.Query().Get("error")
		if errMsg == "" {
			errMsg = "No authorization code received"
		}
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error="+strings.ReplaceAll(errMsg, " ", "+"), http.StatusSeeOther)
		return
	}

	if err := microsoft365.HandleM365Callback(r.Context(), code, state); err != nil {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	result := microsoft365.PollM365OAuth()
	if result.Status != "complete" || result.AccessToken == "" {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error=Failed+to+get+access+token", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("microsoft365")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = result.AccessToken
	if result.RefreshToken != "" {
		ic.Credentials["refresh_token"] = result.RefreshToken
	}
	ic.Credentials[mcp.CredKeyTokenSource] = "oauth"
	if err := w.applyMicrosoft365Config(r.Context(), ic); err != nil {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	http.Redirect(rw, r, "/integrations/microsoft365/setup?result=Connected+to+Microsoft+365+via+OAuth", http.StatusSeeOther)
}

func (w *WebServer) handleMicrosoft365SaveToken(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	accessToken := strings.TrimSpace(r.FormValue("access_token"))
	if accessToken == "" {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error=Access+token+is+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("microsoft365")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Enabled = true
	ic.Credentials["access_token"] = accessToken
	ic.Credentials[mcp.CredKeyTokenSource] = "manual"
	if err := w.applyMicrosoft365Config(r.Context(), ic); err != nil {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error="+strings.ReplaceAll(err.Error(), " ", "+"), http.StatusSeeOther)
		return
	}

	http.Redirect(rw, r, "/integrations/microsoft365/setup?result=Token+saved+successfully", http.StatusSeeOther)
}

func (w *WebServer) applyMicrosoft365Config(ctx context.Context, ic *mcp.IntegrationConfig) error {
	integration, ok := w.services.Registry.Get("microsoft365")
	previous, _ := w.services.Config.GetIntegration("microsoft365")
	previous = cloneIntegrationConfig(previous)
	if ok {
		if err := mcp.ConfigureIntegration(ctx, integration, ic); err != nil {
			return fmt.Errorf("configure microsoft365: %w", err)
		}
	}
	if err := w.services.Config.SetIntegration("microsoft365", ic); err != nil {
		if ok {
			_ = mcp.ConfigureIntegration(ctx, integration, previous)
		}
		return err
	}
	w.notifyConfigChanged()
	return nil
}

func (w *WebServer) handleMicrosoft365SaveOAuthCredentials(rw http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	clientID := strings.TrimSpace(r.FormValue("client_id"))
	clientSecret := strings.TrimSpace(r.FormValue("client_secret"))
	tenantID := strings.TrimSpace(r.FormValue("tenant_id"))
	if clientID == "" || clientSecret == "" {
		http.Redirect(rw, r, "/integrations/microsoft365/setup?error=Client+ID+and+Client+Secret+are+required", http.StatusSeeOther)
		return
	}

	ic, _ := w.services.Config.GetIntegration("microsoft365")
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	ic.Credentials[mcp.CredKeyClientID] = clientID
	ic.Credentials[mcp.CredKeyClientSecret] = clientSecret
	if tenantID != "" {
		ic.Credentials["tenant_id"] = tenantID
	}
	_ = w.services.Config.SetIntegration("microsoft365", ic)

	http.Redirect(rw, r, "/integrations/microsoft365/setup?result=OAuth+credentials+saved.+You+can+now+sign+in+with+Microsoft.", http.StatusSeeOther)
}

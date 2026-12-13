package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/integrations/panther"
	"github.com/daltoniam/switchboard/remotemcp"
	"github.com/daltoniam/switchboard/web/templates/pages"
)

const pantherSetupPath = "/integrations/panther/setup"

// pantherSignInKeys are the Remote MCP sign-in credentials. Saving an API
// token clears them so exactly one Panther mode stays configured.
var pantherSignInKeys = remoteSignInKeys

var pantherModes = instanceModes{
	name:          "panther",
	setupPath:     pantherSetupPath,
	instanceKey:   "instance_url",
	secretKey:     "api_token",
	normalize:     panther.NormalizeInstanceURL,
	errPrefix:     "panther: ",
	needInstance:  "Save your Panther instance URL first",
	needSecret:    "API token is required",
	instanceSaved: "Instance URL saved. Sign in with Panther or save an API token to connect.",
	rejected:      "Configuration saved, but the API token was rejected: ",
	unhealthy:     "Configuration saved, but Panther did not accept the API token. Check the instance URL and the token under Settings → Developer Tools → API Tokens.",
}

func (w *WebServer) handlePantherSetup(rw http.ResponseWriter, r *http.Request) {
	ic, _ := w.services.Config.GetIntegration("panther")
	data := pages.PantherSetupData{
		FlashResult: r.URL.Query().Get("result"),
		FlashError:  r.URL.Query().Get("error"),
	}
	if ic != nil {
		data.Enabled = ic.Enabled
		data.InstanceURL = strings.TrimSpace(ic.Credentials["instance_url"])
		data.HasToken = ic.Credentials[remotemcp.CredKeyAccessToken] != ""
		data.HasAPIToken = strings.TrimSpace(ic.Credentials["api_token"]) != ""
	}
	if entry, ok := w.health.get("panther"); ok && entry.Enabled && !entry.CheckedAt.IsZero() {
		data.HealthChecked = true
		data.Healthy = entry.Healthy
	}
	page := w.pageData(r, "Panther Setup", "/integrations")
	page.FlashError = ""
	pages.PantherSetup(page, data).Render(r.Context(), rw)
}

// handlePantherInstanceSave saves the instance URL both modes use.
func (w *WebServer) handlePantherInstanceSave(rw http.ResponseWriter, r *http.Request) {
	w.saveInstance(rw, r, pantherModes)
}

// handlePantherAPITokenSave switches Panther to API token mode.
func (w *WebServer) handlePantherAPITokenSave(rw http.ResponseWriter, r *http.Request) {
	w.saveSecret(rw, r, pantherModes)
}

func (w *WebServer) publishPantherHealth(checked *mcp.IntegrationConfig, entry healthEntry) {
	w.publishModeHealth("panther", checked, entry)
}

// handlePantherOAuthStart begins Sign in with Panther against the saved
// instance's Remote MCP server. It reads the instance from the saved
// configuration, because a disabled or never-configured adapter has none.
func (w *WebServer) handlePantherOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	reply := func(key, value string) { _ = json.NewEncoder(rw).Encode(map[string]string{key: value}) }
	if !sameOriginForm(r) {
		rw.WriteHeader(http.StatusForbidden)
		reply("error", "Same-origin request required")
		return
	}
	instance := w.savedInstance(pantherModes)
	if instance == "" {
		reply("error", "Save your Panther instance URL first")
		return
	}
	origin, resource, err := panther.SignInTarget(instance)
	if err != nil {
		reply("error", err.Error())
		return
	}
	profile := remoteOAuthProfiles["panther"]
	profile.Options.Resource = resource
	redirectURI := fmt.Sprintf("http://localhost:%d%s", w.port, profile.CallbackPath)
	authorizeURL, err := remotemcp.StartOAuth("panther", origin, redirectURI, profile.Options)
	if err != nil {
		reply("error", "Could not start Sign in with Panther at "+origin+": "+err.Error()+". Remote MCP needs Panther 1.124 or later and an api. subdomain; otherwise use an API token.")
		return
	}
	reply("authorize_url", authorizeURL)
}

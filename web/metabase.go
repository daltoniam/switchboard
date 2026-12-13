package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/daltoniam/switchboard/integrations/metabase"
	"github.com/daltoniam/switchboard/remotemcp"
	"github.com/daltoniam/switchboard/web/templates/pages"
)

const metabaseSetupPath = "/integrations/metabase/setup"

var metabaseModes = instanceModes{
	name:          "metabase",
	setupPath:     metabaseSetupPath,
	instanceKey:   "url",
	secretKey:     "api_key",
	normalize:     metabase.NormalizeInstanceURL,
	errPrefix:     "metabase: ",
	needInstance:  "Save your Metabase URL first",
	needSecret:    "API key is required",
	instanceSaved: "Metabase URL saved. Sign in with Metabase or save an API key to connect.",
	rejected:      "Configuration saved, but the API key was rejected: ",
	unhealthy:     "Configuration saved, but Metabase did not accept the API key. Check the URL and the key under Admin > Settings > Authentication > API keys.",
}

func (w *WebServer) handleMetabaseSetup(rw http.ResponseWriter, r *http.Request) {
	ic, _ := w.services.Config.GetIntegration("metabase")
	data := pages.MetabaseSetupData{
		FlashResult: r.URL.Query().Get("result"),
		FlashError:  r.URL.Query().Get("error"),
	}
	if ic != nil {
		data.Enabled = ic.Enabled
		data.InstanceURL = strings.TrimSpace(ic.Credentials["url"])
		data.HasToken = ic.Credentials[remotemcp.CredKeyAccessToken] != ""
		data.HasAPIKey = ic.Credentials["api_key"] != ""
	}
	if entry, ok := w.health.get("metabase"); ok && entry.Enabled && !entry.CheckedAt.IsZero() {
		data.HealthChecked = true
		data.Healthy = entry.Healthy
		if integration, ok := w.services.Registry.Get("metabase"); ok && !entry.Healthy && data.HasToken && !data.HasAPIKey {
			if err := metabase.HealthError(integration); err != nil {
				data.HealthError = strings.TrimPrefix(err.Error(), "metabase: ")
			}
		}
	}
	page := w.pageData(r, "Metabase Setup", "/integrations")
	page.FlashError = ""
	pages.MetabaseSetup(page, data).Render(r.Context(), rw)
}

// handleMetabaseInstanceSave saves the Metabase URL both modes use.
func (w *WebServer) handleMetabaseInstanceSave(rw http.ResponseWriter, r *http.Request) {
	w.saveInstance(rw, r, metabaseModes)
}

// handleMetabaseAPIKeySave switches Metabase to API key mode.
func (w *WebServer) handleMetabaseAPIKeySave(rw http.ResponseWriter, r *http.Request) {
	w.saveSecret(rw, r, metabaseModes)
}

// handleMetabaseOAuthStart begins Sign in with Metabase against the saved
// instance's built-in MCP server. It first checks that the endpoint answers
// with Metabase's OAuth challenge, so a disabled MCP server or a proxy in
// front of Metabase is reported plainly instead of as a discovery failure.
// Only Switchboard and the user's browser talk to Metabase: the browser is
// sent back to a localhost callback, so Metabase never connects to
// Switchboard.
func (w *WebServer) handleMetabaseOAuthStart(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	reply := func(key, value string) { _ = json.NewEncoder(rw).Encode(map[string]string{key: value}) }
	if !sameOriginForm(r) {
		rw.WriteHeader(http.StatusForbidden)
		reply("error", "Same-origin request required")
		return
	}
	instance := w.savedInstance(metabaseModes)
	if instance == "" {
		reply("error", metabaseModes.needInstance)
		return
	}
	origin, resource, err := metabase.SignInTarget(instance)
	if err != nil {
		reply("error", strings.TrimPrefix(err.Error(), "metabase: "))
		return
	}
	if err := metabase.Probe(r.Context(), origin, ""); err != nil {
		reply("error", strings.TrimPrefix(err.Error(), "metabase: "))
		return
	}
	profile := remoteOAuthProfiles["metabase"]
	profile.Options.Resource = resource
	redirectURI := fmt.Sprintf("http://localhost:%d%s", w.port, profile.CallbackPath)
	authorizeURL, err := remotemcp.StartOAuth("metabase", origin, redirectURI, profile.Options)
	if err != nil {
		reply("error", metabaseSignInError(origin, err))
		return
	}
	reply("authorize_url", authorizeURL)
}

// metabaseSignInError explains the discovery failures Metabase settings
// cause.
func metabaseSignInError(origin string, err error) string {
	message := "Could not start Sign in with Metabase at " + origin + ": " + err.Error() + "."
	switch {
	case strings.Contains(err.Error(), "protected resource metadata is for"):
		message += " Metabase advertises a different address as its Site URL (Admin > Settings > General); save that address as the Metabase URL, or ask an admin to correct the Site URL."
	case strings.Contains(err.Error(), "dynamic client registration"):
		message += " Metabase turns off client registration when its MCP server is off; ask a Metabase admin to turn it on under Admin > AI > MCP, or use the API key option."
	}
	return message
}

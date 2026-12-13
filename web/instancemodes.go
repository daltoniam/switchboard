package web

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/remotemcp"
)

// remoteSignInKeys are the Remote MCP sign-in credentials. Saving a secret
// on a two-mode setup page clears them so exactly one mode stays configured.
var remoteSignInKeys = []string{
	remotemcp.CredKeyAccessToken,
	remotemcp.CredKeyRefreshToken,
	remotemcp.CredKeyTokenExpiry,
	remotemcp.CredKeyTokenIssued,
	remotemcp.CredKeyClientID,
	remotemcp.CredKeyClientSecret,
}

// instanceModes describes a setup page with one instance URL and two
// mutually exclusive modes: Remote MCP sign-in, and a pasted secret such as
// an API token. Panther and Metabase use it.
type instanceModes struct {
	name        string
	setupPath   string
	instanceKey string
	secretKey   string
	normalize   func(string) (string, error)
	// errPrefix is trimmed from normalize errors shown on the page.
	errPrefix     string
	needInstance  string
	needSecret    string
	instanceSaved string
	// rejected prefixes the adapter's Configure error.
	rejected string
	// unhealthy replaces the result when the health check fails.
	unhealthy string
}

func (p instanceModes) redirect(rw http.ResponseWriter, r *http.Request, key, message string) {
	http.Redirect(rw, r, p.setupPath+"?"+key+"="+url.QueryEscape(message), http.StatusSeeOther)
}

func (p instanceModes) normalized(raw string) (string, error) {
	instance, err := p.normalize(raw)
	if err != nil {
		return "", errors.New(strings.TrimPrefix(err.Error(), p.errPrefix))
	}
	return instance, nil
}

func (p instanceModes) clearSignIn(creds mcp.Credentials) {
	for _, key := range remoteSignInKeys {
		creds[key] = ""
	}
}

// saveInstance saves the instance URL both modes use. A new instance
// clears both modes' credentials, which belong to the old one.
func (w *WebServer) saveInstance(rw http.ResponseWriter, r *http.Request, p instanceModes) {
	if !sameOriginForm(r) {
		http.Error(rw, "Same-origin request required", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		p.redirect(rw, r, "error", "Invalid form data")
		return
	}
	instance, err := p.normalized(r.FormValue("cred_" + p.instanceKey))
	if err != nil {
		p.redirect(rw, r, "error", err.Error())
		return
	}

	w.configMu.Lock()
	previous, _ := w.services.Config.GetIntegration(p.name)
	next := cloneIntegrationConfig(previous)
	changed := strings.TrimSpace(next.Credentials[p.instanceKey]) != instance
	next.Credentials[p.instanceKey] = instance
	if changed {
		next.Credentials[p.secretKey] = ""
		p.clearSignIn(next.Credentials)
		next.Credentials[mcp.CredKeyTokenSource] = ""
	}
	if err := w.services.Config.SetIntegration(p.name, next); err != nil {
		w.configMu.Unlock()
		p.redirect(rw, r, "error", "Failed to save: "+err.Error())
		return
	}
	if changed {
		// The adapter still holds the old instance's session or secret; it
		// is released under the lock so a concurrent save cannot interleave.
		if integration, ok := w.services.Registry.Get(p.name); ok {
			if closer, ok := integration.(io.Closer); ok {
				_ = closer.Close()
			}
		}
		w.health.mu.Lock()
		delete(w.health.entries, p.name)
		w.health.mu.Unlock()
	}
	w.configMu.Unlock()
	if changed {
		w.notifyConfigChanged()
		p.redirect(rw, r, "result", p.instanceSaved)
		return
	}
	p.redirect(rw, r, "result", "Instance URL unchanged")
}

// saveSecret switches the integration to its secret mode. A blank secret
// keeps the saved one, so the enabled toggle can change without re-entering
// it.
func (w *WebServer) saveSecret(rw http.ResponseWriter, r *http.Request, p instanceModes) {
	if !sameOriginForm(r) {
		http.Error(rw, "Same-origin request required", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		p.redirect(rw, r, "error", "Invalid form data")
		return
	}
	secret := strings.TrimSpace(r.FormValue("cred_" + p.secretKey))
	enabled := r.FormValue("enabled") == "true"
	instance := ""
	if raw := strings.TrimSpace(r.FormValue("cred_" + p.instanceKey)); raw != "" {
		normalized, err := p.normalized(raw)
		if err != nil {
			p.redirect(rw, r, "error", err.Error())
			return
		}
		instance = normalized
	}

	w.configMu.Lock()
	previous, _ := w.services.Config.GetIntegration(p.name)
	next := cloneIntegrationConfig(previous)
	saved := strings.TrimSpace(next.Credentials[p.instanceKey])
	if instance == "" {
		instance = saved
	}
	if instance == "" {
		w.configMu.Unlock()
		p.redirect(rw, r, "error", p.needInstance)
		return
	}
	// The instance field is part of this form, so a new instance and its
	// secret save together; a secret kept from the old instance would not
	// work.
	if instance != saved {
		next.Credentials[p.secretKey] = ""
	}
	next.Credentials[p.instanceKey] = instance
	if secret == "" {
		secret = strings.TrimSpace(next.Credentials[p.secretKey])
	}
	if secret == "" {
		w.configMu.Unlock()
		p.redirect(rw, r, "error", p.needSecret)
		return
	}
	next.Enabled = enabled
	next.Credentials[p.secretKey] = secret
	p.clearSignIn(next.Credentials)
	next.Credentials[mcp.CredKeyTokenSource] = p.secretKey
	if err := w.services.Config.SetIntegration(p.name, next); err != nil {
		w.configMu.Unlock()
		p.redirect(rw, r, "error", "Failed to save: "+err.Error())
		return
	}
	// The adapter is configured before the lock is released, so concurrent
	// saves reach it in the order they were persisted. Secret mode does no
	// network I/O here; the health check runs after unlocking.
	result := "Configuration saved"
	integration, registered := w.services.Registry.Get(p.name)
	configured := false
	switch {
	case registered && enabled:
		if err := mcp.ConfigureIntegration(r.Context(), integration, next); err != nil {
			result = p.rejected + err.Error()
		} else {
			configured = true
		}
	case registered:
		// A disabled save must not leave the adapter holding the replaced
		// sign-in session or secret.
		if closer, ok := integration.(io.Closer); ok {
			_ = closer.Close()
		}
	}
	w.configMu.Unlock()

	if registered {
		entry := healthEntry{Enabled: enabled, CheckedAt: time.Now()}
		if configured {
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			if entry.Healthy = integration.Healthy(ctx); !entry.Healthy {
				result = p.unhealthy
			}
			cancel()
		}
		w.publishModeHealth(p.name, next, entry)
	}
	w.notifyConfigChanged()
	p.redirect(rw, r, "result", result)
}

// publishModeHealth records a health result only while the saved
// configuration is still the one that was checked, so a slow check cannot
// overwrite the status of a newer save or a cleared instance.
func (w *WebServer) publishModeHealth(name string, checked *mcp.IntegrationConfig, entry healthEntry) {
	w.configMu.Lock()
	defer w.configMu.Unlock()
	current, ok := w.services.Config.GetIntegration(name)
	if !ok || current.Enabled != checked.Enabled || !maps.Equal(current.Credentials, checked.Credentials) {
		return
	}
	w.health.mu.Lock()
	w.health.entries[name] = entry
	w.health.mu.Unlock()
}

// savedInstance reads the instance URL from the saved configuration, which
// sign-in starts from because a disabled adapter is never configured.
func (w *WebServer) savedInstance(p instanceModes) string {
	ic, _ := w.services.Config.GetIntegration(p.name)
	if ic == nil {
		return ""
	}
	return strings.TrimSpace(ic.Credentials[p.instanceKey])
}

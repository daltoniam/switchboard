package glpi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/compact"
)

//go:embed compact.yaml
var compactYAML []byte

var fieldCompactionSpecs = compact.MustLoadWithOverlay("glpi", compactYAML, compact.Options{Strict: false}).Specs

var (
	_                 mcp.Integration                = (*glpi)(nil)
	_                 mcp.FieldCompactionIntegration = (*glpi)(nil)
	_                 mcp.PlainTextCredentials       = (*glpi)(nil)
	_                 mcp.OptionalCredentials        = (*glpi)(nil)
	_                 mcp.PlaceholderHints           = (*glpi)(nil)
	_                 io.Closer                      = (*glpi)(nil)
	errExpiredSession                                = errors.New("glpi: session expired")
)

type glpi struct {
	mu                                    sync.Mutex
	client                                *http.Client
	baseURL, userToken, appToken, session string
	profileID, entityID                   int
	sessionCreated                        time.Time
}

func New() mcp.Integration   { return &glpi{} }
func (g *glpi) Name() string { return "glpi" }
func (g *glpi) PlainTextKeys() []string {
	return []string{"base_url", "profile_id", "entity_id", "ca_cert"}
}
func (g *glpi) OptionalKeys() []string { return []string{"app_token", "ca_cert"} }
func (g *glpi) Placeholders() map[string]string {
	return map[string]string{
		"base_url":   "Trusted HTTPS GLPI 12.0.0 installation URL, including subpath",
		"user_token": "Dedicated single-entity Computer Read-only user token",
		"app_token":  "Optional API client App-Token; not a permission scope",
		"profile_id": "Sole custom standard-interface Computer Read profile ID",
		"entity_id":  "One nonrecursive entity ID; root 0 allowed",
		"ca_cert":    `Optional PEM CA certificate; literal \n accepted`,
	}
}

func (g *glpi) Configure(_ context.Context, creds mcp.Credentials) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.clear()
	raw := creds["base_url"]
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Opaque != "" || strings.ContainsAny(raw, "?#%\\") || strings.ContainsFunc(raw, unicode.IsSpace) {
		return fmt.Errorf("glpi: base_url must be a trusted HTTPS installation URL without userinfo, query, fragment or encoded paths")
	}
	if strings.HasSuffix(endpoint.Host, ":") {
		return fmt.Errorf("glpi: invalid base_url port")
	}
	if port := endpoint.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return fmt.Errorf("glpi: invalid base_url port")
		}
	}
	for _, segment := range strings.Split(endpoint.Path, "/") {
		if segment == "." || segment == ".." {
			return fmt.Errorf("glpi: invalid installation prefix")
		}
	}
	profile, err := configID(creds["profile_id"], false)
	if err != nil {
		return fmt.Errorf("glpi: profile_id must be a positive decimal ID")
	}
	entity, err := configID(creds["entity_id"], true)
	if err != nil {
		return fmt.Errorf("glpi: entity_id must be a nonnegative decimal ID")
	}
	for _, key := range []string{"user_token", "app_token"} {
		if (key == "user_token" && creds[key] == "") || len(creds[key]) > 4096 || strings.ContainsFunc(creds[key], func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return fmt.Errorf("glpi: invalid %s", key)
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if ca := creds["ca_cert"]; ca != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(strings.ReplaceAll(ca, `\n`, "\n"))) {
			return fmt.Errorf("glpi: ca_cert must contain a PEM CA certificate")
		}
		transport.TLSClientConfig.RootCAs = pool
	}
	g.client = &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	g.baseURL, g.userToken, g.appToken = strings.TrimRight(endpoint.String(), "/")+"/apirest.php/", creds["user_token"], creds["app_token"]
	g.profileID, g.entityID = profile, entity
	return nil
}

func configID(value string, zero bool) (int, error) {
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0, fmt.Errorf("invalid decimal ID")
	}
	id, err := strconv.ParseInt(value, 10, 32)
	if err != nil || (!zero && id == 0) {
		return 0, fmt.Errorf("invalid decimal ID")
	}
	return int(id), nil
}

func (g *glpi) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.clear()
	return nil
}

func (g *glpi) retire() {
	if g.session != "" && g.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = g.get(ctx, "killSession", nil, nil)
		cancel()
	}
	g.session = ""
	g.sessionCreated = time.Time{}
}

func (g *glpi) clear() {
	g.retire()
	if g.client != nil {
		g.client.CloseIdleConnections()
	}
	g.client, g.baseURL, g.userToken, g.appToken = nil, "", "", ""
	g.profileID, g.entityID = 0, 0
}

func (g *glpi) Healthy(ctx context.Context) bool {
	result, err := g.Execute(ctx, "glpi_list_computers", map[string]any{"limit": 1})
	return err == nil && result != nil && !result.IsError
}

var tools = []mcp.ToolDefinition{
	{Name: "glpi_list_computers", Access: mcp.AccessRead, Description: "List one bounded page of GLPI 12.0.0 computer inventory in the configured entity. Start here to find computers, asset identity, serial and inventory tag, status, location and model IDs. name_search is GLPI name text search, not exact matching. Unknown pagination is explicit; no tickets, personnel or management writes.", Parameters: map[string]string{"name_search": "Optional GLPI name text search, at most 128 characters", "offset": "Page offset, 0-10000, default 0", "limit": "Page size, 1-50, default 20"}},
	{Name: "glpi_get_computer", Access: mcp.AccessRead, Description: "Get one GLPI computer inventory identity and status by positive numeric computer_id from glpi_list_computers. Returns only approved asset fields in the configured entity, not personnel, network data, tickets, notes or relationships. A denied or hidden asset is an error, not proof of absence.", Parameters: map[string]string{"computer_id": "Positive numeric computer ID from glpi_list_computers"}, Required: []string{"computer_id"}},
}

func (g *glpi) Tools() []mcp.ToolDefinition { return tools }
func (g *glpi) CompactSpec(name mcp.ToolName) ([]mcp.CompactField, bool) {
	fields, ok := fieldCompactionSpecs[name]
	return fields, ok
}

type handler func(context.Context, *glpi, map[string]any) (any, error)

var dispatch = map[mcp.ToolName]handler{"glpi_list_computers": listComputers, "glpi_get_computer": getComputer}

func (g *glpi) Execute(ctx context.Context, name mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	fn, ok := dispatch[name]
	if !ok {
		return mcp.ErrResult(fmt.Errorf("glpi: unknown tool: %s", name))
	}
	for _, tool := range tools {
		if tool.Name != name {
			continue
		}
		for key := range args {
			if _, ok := tool.Parameters[key]; !ok {
				return mcp.ErrResult(fmt.Errorf("glpi: unsupported argument"))
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for !g.mu.TryLock() {
		select {
		case <-ctx.Done():
			return mcp.ErrResult(fmt.Errorf("glpi: call deadline exceeded waiting for session"))
		case <-time.After(time.Millisecond):
		}
	}
	defer g.mu.Unlock()
	if g.client == nil {
		return mcp.ErrResult(mcp.ErrNotConfigured)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := g.ensureSession(ctx); err != nil {
			return mcp.ErrResult(err)
		}
		value, err := fn(ctx, g, args)
		if errors.Is(err, errExpiredSession) && attempt == 0 {
			g.session = ""
			continue
		}
		if err != nil {
			return mcp.ErrResult(err)
		}
		result, err := mcp.JSONResult(value)
		if err == nil && len(result.Data) >= 40*1024 {
			return mcp.ErrResult(fmt.Errorf("glpi: projected output exceeds 40 KiB"))
		}
		return result, err
	}
	return mcp.ErrResult(errExpiredSession)
}

func (g *glpi) get(ctx context.Context, path string, query url.Values, target any) (http.Header, error) {
	endpoint := g.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("glpi: invalid request")
	}
	request.Header.Set("Accept", "application/json")
	if g.appToken != "" {
		request.Header.Set("App-Token", g.appToken)
	}
	if path == "initSession" {
		request.Header.Set("Authorization", "user_token "+g.userToken)
	} else {
		request.Header.Set("Session-Token", g.session)
	}
	response, err := g.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("glpi: request failed (check TLS, connectivity and deadline)")
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(response.Body, 2*1024*1024+1))
	if err != nil {
		return nil, fmt.Errorf("glpi: response read failed")
	}
	if len(data) > 2*1024*1024 {
		return nil, fmt.Errorf("glpi: decoded response exceeds 2 MiB")
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		var problem []json.RawMessage
		if json.Unmarshal(data, &problem) == nil && len(problem) > 0 {
			var code string
			if json.Unmarshal(problem[0], &code) == nil && code == "ERROR_SESSION_TOKEN_INVALID" {
				return nil, errExpiredSession
			}
		}
		if response.StatusCode == http.StatusTooManyRequests {
			return nil, fmt.Errorf("glpi: HTTP 429 rate limited; retry after %s", mcp.ParseRetryAfter(response.Header.Get("Retry-After")))
		}
		return nil, fmt.Errorf("glpi: HTTP %d (check account permissions, API client and entity visibility)", response.StatusCode)
	}
	if target != nil && json.Unmarshal(data, target) != nil {
		return nil, fmt.Errorf("glpi: malformed JSON response")
	}
	return response.Header, nil
}

func (g *glpi) ensureSession(ctx context.Context) error {
	if g.session != "" && time.Since(g.sessionCreated) < 5*time.Minute {
		return nil
	}
	g.retire()
	var auth struct {
		Session string `json:"session_token"`
	}
	if _, err := g.get(ctx, "initSession", url.Values{"get_full_session": {"false"}}, &auth); err != nil {
		return err
	}
	if auth.Session == "" || len(auth.Session) > 4096 || strings.ContainsFunc(auth.Session, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("glpi: invalid session response")
	}
	g.session = auth.Session
	if err := g.checkContext(ctx); err != nil {
		g.retire()
		return err
	}
	g.sessionCreated = time.Now()
	return nil
}

type entityAssignment struct {
	ID        *int `json:"id"`
	Recursive *int `json:"is_recursive"`
}

func (g *glpi) checkContext(ctx context.Context) error {
	var profiles struct {
		Profiles []struct {
			ID       int                `json:"id"`
			Entities []entityAssignment `json:"entities"`
		} `json:"myprofiles"`
	}
	if _, err := g.get(ctx, "getMyProfiles", nil, &profiles); err != nil {
		return err
	}
	if len(profiles.Profiles) != 1 || profiles.Profiles[0].ID != g.profileID || !g.soleEntity(profiles.Profiles[0].Entities) {
		return fmt.Errorf("glpi: require exactly the configured profile and nonrecursive entity assignment")
	}
	var profile struct {
		Active map[string]json.RawMessage `json:"active_profile"`
	}
	if _, err := g.get(ctx, "getActiveProfile", nil, &profile); err != nil {
		return err
	}
	var id, computer int
	var iface string
	if json.Unmarshal(profile.Active["id"], &id) != nil || id != g.profileID || json.Unmarshal(profile.Active["computer"], &computer) != nil || computer != 1 || json.Unmarshal(profile.Active["interface"], &iface) != nil || iface != "central" {
		return fmt.Errorf("glpi: require configured standard-interface profile with only Computer Read")
	}
	metadata := map[string]bool{"id": true, "name": true, "interface": true, "is_default": true, "helpdesk_hardware": true, "helpdesk_item_type": true, "use_mentions": true, "ticket_status": true, "date_mod": true, "comment": true, "problem_status": true, "create_ticket_on_login": true, "tickettemplates_id": true, "changetemplates_id": true, "problemtemplates_id": true, "change_status": true, "managed_domainrecordtypes": true, "excluded_searchoptions": true, "show_map": true, "date_creation": true, "2fa_enforced": true, "last_rights_update": true, "entities": true, "computer": true}
	for key, value := range profile.Active {
		if metadata[key] {
			continue
		}
		var grant int
		if json.Unmarshal(value, &grant) != nil || grant != 0 {
			return fmt.Errorf("glpi: additional or unknown profile permission; remove all grants except Computer Read")
		}
	}
	var assignments []entityAssignment
	if json.Unmarshal(profile.Active["entities"], &assignments) != nil {
		var indexed map[string]entityAssignment
		if json.Unmarshal(profile.Active["entities"], &indexed) != nil {
			return fmt.Errorf("glpi: invalid active profile entity binding")
		}
		for _, entity := range indexed {
			assignments = append(assignments, entity)
		}
	}
	if !g.soleEntity(assignments) {
		return fmt.Errorf("glpi: invalid active profile entity binding")
	}
	var entities struct {
		Active struct {
			ID        *int            `json:"id"`
			Recursive json.RawMessage `json:"active_entity_recursive"`
			Entities  []struct {
				ID *int `json:"id"`
			} `json:"active_entities"`
		} `json:"active_entity"`
	}
	if _, err := g.get(ctx, "getActiveEntities", nil, &entities); err != nil {
		return err
	}
	active := entities.Active
	if active.ID == nil || *active.ID != g.entityID || (string(active.Recursive) != "false" && string(active.Recursive) != "0") || len(active.Entities) != 1 || active.Entities[0].ID == nil || *active.Entities[0].ID != g.entityID {
		return fmt.Errorf("glpi: require exactly the configured nonrecursive active entity")
	}
	return nil
}

func (g *glpi) soleEntity(entities []entityAssignment) bool {
	return len(entities) == 1 && entities[0].ID != nil && *entities[0].ID == g.entityID && entities[0].Recursive != nil && *entities[0].Recursive == 0
}

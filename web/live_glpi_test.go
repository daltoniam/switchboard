package web

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/integrations/glpi"
	"github.com/stretchr/testify/require"
)

const liveGLPIImage = "glpi/glpi:12.0.0@sha256:ab9f66ad0e2fa03d0670df14fb7e71d35e13d985efca34c341702fe92261eaa7"
const liveGLPIDatabaseImage = "mariadb:11.8@sha256:2b25eed044d8a905fc485627cd479a424b44561ae5f5a39b63cc3e89edbb20d8"

func init() {
	registerLiveSpec(liveSpec{
		Integration: "glpi", Tier: liveContainer, Adapter: glpi.New(), Provision: liveGLPIProvision,
		Cases: []liveCase{
			{Tool: "glpi_list_computers", Args: map[string]any{"limit": 1}, Expect: []string{"Switchboard Live Computer", "LIVE-SERIAL", "LIVE-TAG", `"next_offset":1`, `"has_more":true`, `"pagination_known":true`, `"returned_count":1`}, Absent: []string{"Second Live Computer", "SECRET_SENTINEL", "PII_SENTINEL", "OUTSIDE_ENTITY_SENTINEL"}},
			{Tool: "glpi_list_computers", Args: map[string]any{"limit": 1, "offset": 1}, Expect: []string{"Second Live Computer", `"has_more":false`, `"pagination_known":true`, `"returned_count":1`}, Absent: []string{"Switchboard Live Computer", "SECRET_SENTINEL", "PII_SENTINEL", "OUTSIDE_ENTITY_SENTINEL"}},
			{Tool: "glpi_list_computers", Args: map[string]any{"name_search": "Switchboard Live"}, Expect: []string{"Switchboard Live Computer"}, Absent: []string{"Second Live Computer", "SECRET_SENTINEL", "PII_SENTINEL", "OUTSIDE_ENTITY_SENTINEL"}},
			{Tool: "glpi_get_computer", Args: map[string]any{"computer_id": "${computer_id}"}, Expect: []string{"Switchboard Live Computer", "LIVE-SERIAL", "LIVE-TAG"}, Absent: []string{"SECRET_SENTINEL", "PII_SENTINEL", "OUTSIDE_ENTITY_SENTINEL"}},
		},
	})
}

func liveGLPIProvision(t *testing.T) liveProvision {
	db := liveStartContainer(t, liveDockerOptions{Image: liveGLPIDatabaseImage, Env: map[string]string{"MARIADB_ROOT_PASSWORD": "disposable-root", "MARIADB_DATABASE": "glpi", "MARIADB_USER": "glpi", "MARIADB_PASSWORD": "disposable-glpi"}})
	dbIP := strings.TrimSpace(liveDocker(t, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", db.id))
	product := liveStartContainer(t, liveDockerOptions{Image: liveGLPIImage, Env: map[string]string{"GLPI_DB_HOST": dbIP, "GLPI_DB_PORT": "3306", "GLPI_DB_NAME": "glpi", "GLPI_DB_USER": "glpi", "GLPI_DB_PASSWORD": "disposable-glpi"}, Ports: []string{"80/tcp"}})
	host, port := product.Address(t, "80/tcp")
	base := fmt.Sprintf("http://%s:%s", host, port)
	client := &http.Client{Timeout: 10 * time.Second}
	liveEventually(t, 150*time.Second, func() error {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/front/login.php", nil)
		if err != nil {
			return err
		}
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("GLPI not ready: HTTP %d", res.StatusCode)
		}
		return nil
	})
	for _, key := range []string{"enable_api", "enable_api_login_credentials", "enable_api_login_external_token"} {
		product.Exec(t, "", "php", "bin/console", "config:set", key, "1", "--no-interaction")
	}
	gateway := strings.TrimSpace(liveDocker(t, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}", product.id))
	product.Exec(t, "", "php", "-r", `require "vendor/autoload.php"; $kernel=new \Glpi\Kernel\Kernel(); $kernel->boot(); $client=new APIClient(); if (!$client->add(["name"=>"Switchboard disposable API client","is_active"=>1,"ipv4_range_start"=>$argv[1],"ipv4_range_end"=>$argv[1]])) { exit(1); }`, gateway)
	call := func(method, path, session string, body any, want int) json.RawMessage {
		t.Helper()
		var payload []byte
		if body != nil {
			var err error
			payload, err = json.Marshal(body)
			require.NoError(t, err)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, base+"/apirest.php/"+path, bytes.NewReader(payload))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		if session != "" {
			req.Header.Set("Session-Token", session)
		} else {
			req.SetBasicAuth("glpi", "glpi")
		}
		res, err := client.Do(req)
		require.NoError(t, err)
		defer func() { require.NoError(t, res.Body.Close()) }()
		data, err := io.ReadAll(io.LimitReader(res.Body, 2*1024*1024))
		require.NoError(t, err)
		require.Equal(t, want, res.StatusCode, "%s %s", method, path)
		return data
	}
	var auth struct {
		Session string `json:"session_token"`
	}
	require.NoError(t, json.Unmarshal(call(http.MethodGet, "initSession", "", nil, 200), &auth))
	require.NotEmpty(t, auth.Session)
	defer func() { call(http.MethodGet, "killSession", auth.Session, nil, 200) }()
	call(http.MethodPost, "changeActiveEntities", auth.Session, map[string]any{"entities_id": 0, "is_recursive": true}, 200)
	create := func(kind string, input map[string]any) int {
		t.Helper()
		var result struct {
			ID int `json:"id"`
		}
		require.NoError(t, json.Unmarshal(call(http.MethodPost, kind, auth.Session, map[string]any{"input": input}, 201), &result))
		require.Positive(t, result.ID)
		return result.ID
	}
	entity := create("Entity", map[string]any{"name": "Switchboard Live", "entities_id": 0})
	call(http.MethodPost, "changeActiveEntities", auth.Session, map[string]any{"entities_id": 0, "is_recursive": true}, 200)
	profile := create("Profile", map[string]any{"name": "Switchboard Computer Reader", "interface": "central", "computer": 1, "helpdesk_hardware": 0, "use_mentions": 0, "show_map": 0})
	user := create("User", map[string]any{"name": "switchboard-reader", "password": "disposable-reader-password", "password2": "disposable-reader-password", "is_active": 1, "profiles_id": profile, "entities_id": entity, "_profiles_id": profile, "_entities_id": entity, "_is_recursive": 0})
	token := strings.TrimSpace(product.Exec(t, "", "php", "-r", `require "vendor/autoload.php"; $kernel=new \Glpi\Kernel\Kernel(); $kernel->boot(); $user=new User(); if (!$user->getFromDB((int)$argv[1])) { exit(1); } echo $user->getAuthToken("api_token");`, strconv.Itoa(user)))
	require.NotEmpty(t, token)
	computerID := create("Computer", map[string]any{"name": "Switchboard Live Computer", "entities_id": entity, "serial": "LIVE-SERIAL", "otherserial": "LIVE-TAG", "states_id": 0, "locations_id": 0, "computermodels_id": 0, "comment": "SECRET_SENTINEL", "contact": "PII_SENTINEL"})
	create("Computer", map[string]any{"name": "Second Live Computer", "entities_id": entity, "serial": "SECOND-SERIAL", "otherserial": "SECOND-TAG", "states_id": 0, "locations_id": 0, "computermodels_id": 0})
	outside := create("Computer", map[string]any{"name": "OUTSIDE_ENTITY_SENTINEL", "entities_id": 0})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/apirest.php/initSession?get_full_session=false", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "user_token "+token)
	res, err := client.Do(req)
	require.NoError(t, err)
	require.Equal(t, 200, res.StatusCode)
	var reader struct {
		Session string `json:"session_token"`
	}
	require.NoError(t, json.NewDecoder(res.Body).Decode(&reader))
	require.NoError(t, res.Body.Close())
	for _, check := range []struct {
		method, path string
		body         any
		status       int
	}{
		{http.MethodPost, "Computer", map[string]any{"input": map[string]any{"name": "Forbidden", "entities_id": entity}}, 400},
		{http.MethodPut, "Computer/" + strconv.Itoa(computerID), map[string]any{"input": map[string]any{"id": computerID, "name": "Forbidden"}}, 400},
		{http.MethodDelete, "Computer/" + strconv.Itoa(computerID), nil, 400},
		{http.MethodPost, "Ticket", map[string]any{"input": map[string]any{"name": "Forbidden", "content": "Forbidden", "entities_id": entity}}, 400},
		{http.MethodGet, "Computer/" + strconv.Itoa(outside), nil, 403},
		{http.MethodGet, "Ticket", nil, 403},
		{http.MethodGet, "User", nil, 403},
	} {
		call(check.method, check.path, reader.Session, check.body, check.status)
	}
	call(http.MethodGet, "killSession", reader.Session, nil, 200)
	target, err := url.Parse(base)
	require.NoError(t, err)
	proxy := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(target))
	t.Cleanup(proxy.Close)
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: proxy.Certificate().Raw}))
	credentials := map[string]string{"base_url": proxy.URL, "user_token": token, "profile_id": strconv.Itoa(profile), "entity_id": strconv.Itoa(entity), "ca_cert": strings.ReplaceAll(cert, "\n", `\n`)}
	adapter := glpi.New()
	t.Cleanup(func() { require.NoError(t, adapter.(io.Closer).Close()) })
	require.NoError(t, adapter.Configure(t.Context(), credentials))
	for _, name := range []string{"glpi_list_computers", "glpi_get_computer"} {
		args := map[string]any{}
		if name == "glpi_get_computer" {
			args["computer_id"] = computerID
		}
		result, err := adapter.Execute(t.Context(), mcp.ToolName(name), args)
		require.NoError(t, err)
		require.False(t, result.IsError, result.Data)
		require.NotContains(t, result.Data, "SENTINEL")
	}
	return liveProvision{Credentials: credentials, Values: map[string]string{"computer_id": strconv.Itoa(computerID)}}
}

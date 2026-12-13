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
	"github.com/daltoniam/switchboard/integrations/redmine"
	"github.com/stretchr/testify/require"
)

const liveRedmineImage = "redmine:6.1.5@sha256:bc44bb988bd45ead03f32647f88db3fcfe1ae3c1928829ef3fcdc158ac053775"
const liveRedmineSubject = "Switchboard encoding | & + % café"

func init() {
	registerLiveSpec(liveSpec{
		Integration: "redmine", Tier: liveContainer, Adapter: redmine.New(), Provision: liveRedmineProvision,
		Cases: []liveCase{
			{Tool: "redmine_list_issues", Args: map[string]any{"subject_contains": "Switchboard live open", "limit": 1}, Expect: []string{"Switchboard live open", "${open_id}", "New"}, Absent: []string{"SECRET_SENTINEL", "Private issue", "Child issue"}},
			{Tool: "redmine_list_issues", Args: map[string]any{"status": "closed"}, Expect: []string{"Switchboard live closed", "${closed_id}", "Closed"}, Absent: []string{"Switchboard live open"}},
			{Tool: "redmine_list_issues", Args: map[string]any{"status": "all", "subject_contains": liveRedmineSubject}, Expect: []string{"Switchboard encoding", "café", "${encoded_id}"}},
			{Tool: "redmine_list_issues", Args: map[string]any{"status": "all", "limit": 1, "offset": 1}, Expect: []string{"Switchboard encoding", "next_offset"}},
			{Tool: "redmine_get_issue", Args: map[string]any{"id": "${open_id}"}, Expect: []string{"Switchboard live open", "Live description", "${open_id}"}, Absent: []string{"SECRET_SENTINEL"}},
			{Tool: "redmine_get_issue", Args: map[string]any{"id": "${long_id}"}, Expect: []string{"Switchboard live long", "Long description", "truncated"}, Absent: []string{"DESCRIPTION_TAIL_SENTINEL"}},
		},
	})
}

func TestLiveRedmineBootstrap(t *testing.T) {
	for _, test := range []struct {
		name, output string
		valid        bool
	}{
		{"plain", "SWITCHBOARD_BOOTSTRAP={\"project_id\":7}\n", true},
		{"async_logs", "loader output\nSWITCHBOARD_BOOTSTRAP={\"project_id\":7}\nI, [timestamp] INFO -- : asynchronous mailer shutdown\n", true},
		{"missing_marker", "loader output\n", false},
		{"malformed", "SWITCHBOARD_BOOTSTRAP={invalid}\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var result struct {
				ProjectID int `json:"project_id"`
			}
			err := liveRedmineDecodeBootstrap(test.output, &result)
			require.Equal(t, test.valid, err == nil)
			if test.valid {
				require.Equal(t, 7, result.ProjectID)
			}
		})
	}
}

func liveRedmineDecodeBootstrap(output string, destination any) error {
	_, encoded, found := strings.Cut(output, "SWITCHBOARD_BOOTSTRAP=")
	if !found {
		return fmt.Errorf("Redmine bootstrap did not return fixture metadata")
	}
	line, _, _ := strings.Cut(encoded, "\n")
	if json.Unmarshal([]byte(strings.TrimSpace(line)), destination) != nil {
		return fmt.Errorf("Redmine bootstrap returned invalid fixture metadata")
	}
	return nil
}

func liveRedmineProvision(t *testing.T) liveProvision {
	container := liveStartContainer(t, liveDockerOptions{Image: liveRedmineImage, Ports: []string{"3000/tcp"}, Env: map[string]string{"SECRET_KEY_BASE": "342a691048ab19e95a59610e176f859dc6646b152846f66ed6410485b7943b83"}})
	host, port := container.Address(t, "3000/tcp")
	base := fmt.Sprintf("http://%s:%s", host, port)
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	liveEventually(t, 3*time.Minute, func() error {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/login", nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("Redmine not ready: HTTP %d", response.StatusCode)
		}
		return nil
	})
	output := container.Exec(t, `
Redmine::DefaultData::Loader.load("en")
Setting.rest_api_enabled = "1"
Setting.display_subprojects_issues = "1"
[Role.non_member, Role.anonymous].each { |role| role.update!(permissions: []) }
admin = User.create!(login: "live-admin", firstname: "Live", lastname: "Admin", mail: "admin@localhost.test", password: "Live-Admin-6f9b73!", password_confirmation: "Live-Admin-6f9b73!", admin: true, status: 1)
reader = User.create!(login: "switchboard-reader", firstname: "Live", lastname: "Reader", mail: "reader@localhost.test", password: "Live-Reader-6f9b73!", password_confirmation: "Live-Reader-6f9b73!", admin: false, status: 1)
role = Role.create!(name: "Switchboard Issue Reader", permissions: [:view_issues], issues_visibility: "default")
User.current = admin
make_project = lambda do |name, identifier, parent|
  Project.create!(name: name, identifier: identifier, is_public: false, parent: parent, enabled_module_names: ["issue_tracking", "time_tracking", "files"], tracker_ids: Tracker.pluck(:id))
end
project = make_project.call("Switchboard Live", "switchboard-live", nil)
other = make_project.call("Other Private", "other-private", nil)
child = make_project.call("Child Project", "child-project", project)
Member.create!(user: reader, project: project, roles: [role])
reader.reload
raise "Reader is admin" if reader.admin?
raise "Unexpected groups" unless reader.groups.empty?
raise "Unexpected permissions" unless role.reload.permissions == [:view_issues]
raise "Unexpected membership" unless reader.members.count == 1 && reader.members.first.project_id == project.id
raise "Unexpected role union" unless reader.roles_for_project(project).map(&:id) == [role.id]
raise "Unexpected global grants" unless Role.non_member.reload.permissions.empty? && Role.anonymous.reload.permissions.empty?
puts "SWITCHBOARD_BOOTSTRAP=" + {admin_key: admin.api_key, reader_key: reader.api_key, project_id: project.id, other_id: other.id, child_id: child.id, tracker_id: Tracker.first.id, open_status_id: IssueStatus.where(is_closed: false).first.id, closed_status_id: IssueStatus.where(is_closed: true).first.id, priority_id: IssuePriority.default.id}.to_json
`, "bundle", "exec", "rails", "runner", "-")
	var bootstrap struct {
		AdminKey       string `json:"admin_key"`
		ReaderKey      string `json:"reader_key"`
		ProjectID      int    `json:"project_id"`
		OtherID        int    `json:"other_id"`
		ChildID        int    `json:"child_id"`
		TrackerID      int    `json:"tracker_id"`
		OpenStatusID   int    `json:"open_status_id"`
		ClosedStatusID int    `json:"closed_status_id"`
		PriorityID     int    `json:"priority_id"`
	}
	require.NoError(t, liveRedmineDecodeBootstrap(output, &bootstrap))
	require.NotEmpty(t, bootstrap.ReaderKey)
	target, err := url.Parse(base)
	require.NoError(t, err)
	reverse := httputil.NewSingleHostReverseProxy(target)
	director := reverse.Director
	reverse.Director = func(request *http.Request) {
		director(request)
		request.URL.Path = strings.TrimPrefix(request.URL.Path, "/redmine")
		request.URL.RawPath = ""
	}
	proxy := httptest.NewTLSServer(reverse)
	t.Cleanup(proxy.Close)
	client = proxy.Client()
	client.Timeout = 15 * time.Second
	call := func(key, method, path string, body any, want int) []byte {
		t.Helper()
		var data []byte
		if body != nil {
			var err error
			data, err = json.Marshal(body)
			require.NoError(t, err)
		}
		request, err := http.NewRequestWithContext(t.Context(), method, proxy.URL+"/redmine"+path, bytes.NewReader(data))
		require.NoError(t, err)
		request.Header.Set("X-Redmine-API-Key", key)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json")
		response, err := client.Do(request)
		require.NoError(t, err)
		defer func() { require.NoError(t, response.Body.Close()) }()
		payload, err := io.ReadAll(io.LimitReader(response.Body, 2*1024*1024+1))
		require.NoError(t, err)
		require.Equal(t, want, response.StatusCode, "%s %s: %s", method, path, payload)
		return payload
	}
	create := func(projectID int, subject, description string, statusID int, private bool) int {
		t.Helper()
		var response struct {
			Issue struct {
				ID int `json:"id"`
			} `json:"issue"`
		}
		body := map[string]any{"issue": map[string]any{"project_id": projectID, "tracker_id": bootstrap.TrackerID, "status_id": statusID, "priority_id": bootstrap.PriorityID, "subject": subject, "description": description, "is_private": private}}
		require.NoError(t, json.Unmarshal(call(bootstrap.AdminKey, http.MethodPost, "/issues.json", body, 201), &response))
		require.Positive(t, response.Issue.ID)
		if statusID != bootstrap.OpenStatusID {
			call(bootstrap.AdminKey, http.MethodPut, fmt.Sprintf("/issues/%d.json", response.Issue.ID), map[string]any{"issue": map[string]any{"status_id": statusID}}, 204)
		}
		var saved struct {
			Issue struct {
				Status struct {
					ID int `json:"id"`
				} `json:"status"`
			} `json:"issue"`
		}
		require.NoError(t, json.Unmarshal(call(bootstrap.AdminKey, http.MethodGet, fmt.Sprintf("/issues/%d.json", response.Issue.ID), nil, 200), &saved))
		require.Equal(t, statusID, saved.Issue.Status.ID)
		return response.Issue.ID
	}
	openID := create(bootstrap.ProjectID, "Switchboard live open", "Live description: **markup** and https://untrusted.invalid/ are inert data.", bootstrap.OpenStatusID, false)
	closedID := create(bootstrap.ProjectID, "Switchboard live closed", "Closed fixture", bootstrap.ClosedStatusID, false)
	encodedID := create(bootstrap.ProjectID, liveRedmineSubject, "Encoded fixture", bootstrap.OpenStatusID, false)
	longID := create(bootstrap.ProjectID, "Switchboard live long", "Long description "+strings.Repeat("界", 9000)+"DESCRIPTION_TAIL_SENTINEL", bootstrap.OpenStatusID, false)
	privateID := create(bootstrap.ProjectID, "Private issue SECRET_SENTINEL", "SECRET_SENTINEL", bootstrap.OpenStatusID, true)
	otherID := create(bootstrap.OtherID, "Other project SECRET_SENTINEL", "SECRET_SENTINEL", bootstrap.OpenStatusID, false)
	childID := create(bootstrap.ChildID, "Child issue SECRET_SENTINEL", "SECRET_SENTINEL", bootstrap.OpenStatusID, false)
	for _, id := range []int{privateID, otherID, childID} {
		call(bootstrap.ReaderKey, http.MethodGet, fmt.Sprintf("/issues/%d.json", id), nil, 403)
	}
	for _, denied := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/issues.json", map[string]any{"issue": map[string]any{"project_id": bootstrap.ProjectID, "subject": "DENIED", "tracker_id": bootstrap.TrackerID}}},
		{http.MethodPut, fmt.Sprintf("/issues/%d.json", openID), map[string]any{"issue": map[string]any{"subject": "DENIED", "notes": "DENIED"}}},
		{http.MethodDelete, fmt.Sprintf("/issues/%d.json", openID), nil},
		{http.MethodPost, "/projects.json", map[string]any{"project": map[string]any{"name": "DENIED", "identifier": "denied"}}},
		{http.MethodPut, fmt.Sprintf("/projects/%d.json", bootstrap.ProjectID), map[string]any{"project": map[string]any{"name": "DENIED"}}},
		{http.MethodDelete, fmt.Sprintf("/projects/%d.json", bootstrap.ProjectID), nil},
		{http.MethodPost, fmt.Sprintf("/projects/%d/memberships.json", bootstrap.ProjectID), map[string]any{"membership": map[string]any{"user_id": 1, "role_ids": []int{1}}}},
		{http.MethodPost, "/time_entries.json", map[string]any{"time_entry": map[string]any{"issue_id": openID, "hours": 1}}},
	} {
		call(bootstrap.ReaderKey, denied.method, denied.path, denied.body, 403)
	}
	call("invalid-key", http.MethodGet, "/issues.json", nil, 401)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: proxy.Certificate().Raw})
	credentials := map[string]string{"base_url": proxy.URL + "/redmine", "api_key": bootstrap.ReaderKey, "project_id": strconv.Itoa(bootstrap.ProjectID), "ca_cert": strings.ReplaceAll(string(cert), "\n", `\n`)}
	adapter := redmine.New()
	require.NoError(t, adapter.Configure(t.Context(), mcp.Credentials(credentials)))
	t.Cleanup(func() { require.NoError(t, adapter.(io.Closer).Close()) })
	for _, test := range []struct {
		args   map[string]any
		count  int
		absent string
	}{
		{map[string]any{}, 3, "Switchboard live closed"},
		{map[string]any{"status": "closed"}, 1, "Switchboard live open"},
		{map[string]any{"status": "all"}, 4, "SECRET_SENTINEL"},
		{map[string]any{"subject_contains": liveRedmineSubject}, 1, "SECRET_SENTINEL"},
		{map[string]any{"subject_contains": "does-not-exist"}, 0, "SECRET_SENTINEL"},
		{map[string]any{"status": "all", "offset": 3, "limit": 1}, 1, "SECRET_SENTINEL"},
		{map[string]any{"status": "all", "offset": 4, "limit": 1}, 0, "SECRET_SENTINEL"},
	} {
		result, err := adapter.Execute(t.Context(), "redmine_list_issues", test.args)
		require.NoError(t, err)
		require.False(t, result.IsError, result.Data)
		require.NotContains(t, result.Data, test.absent)
		var page struct {
			Issues []json.RawMessage `json:"issues"`
		}
		require.NoError(t, json.Unmarshal([]byte(result.Data), &page))
		require.Len(t, page.Issues, test.count)
	}
	adminCredentials := make(mcp.Credentials, len(credentials))
	for key, value := range credentials {
		adminCredentials[key] = value
	}
	adminCredentials["api_key"] = bootstrap.AdminKey
	adminAdapter := redmine.New()
	require.NoError(t, adminAdapter.Configure(t.Context(), adminCredentials))
	t.Cleanup(func() { require.NoError(t, adminAdapter.(io.Closer).Close()) })
	unfiltered := call(bootstrap.AdminKey, http.MethodGet, fmt.Sprintf("/issues.json?project_id=%d&status_id=*", bootstrap.ProjectID), nil, 200)
	require.Contains(t, string(unfiltered), "Child issue SECRET_SENTINEL", "fixture must prove the installation includes subprojects by default")
	isolated, err := adminAdapter.Execute(t.Context(), "redmine_list_issues", map[string]any{"status": "all"})
	require.NoError(t, err)
	require.False(t, isolated.IsError, isolated.Data)
	require.NotContains(t, isolated.Data, "Child issue SECRET_SENTINEL", "explicit filter must exclude even visible subproject issues")
	for _, id := range []int{otherID, childID} {
		result, err := adminAdapter.Execute(t.Context(), "redmine_get_issue", map[string]any{"id": id})
		require.NoError(t, err)
		require.True(t, result.IsError)
		require.NotContains(t, result.Data, "SECRET_SENTINEL", "project boundary must hold even for an overprivileged fixture key")
	}
	container.Exec(t, `Setting.rest_api_enabled = "0"`, "bundle", "exec", "rails", "runner", "-")
	call(bootstrap.ReaderKey, http.MethodGet, "/issues.json", nil, 403)
	container.Exec(t, `Setting.rest_api_enabled = "1"`, "bundle", "exec", "rails", "runner", "-")
	return liveProvision{Credentials: credentials, Values: map[string]string{"open_id": strconv.Itoa(openID), "closed_id": strconv.Itoa(closedID), "encoded_id": strconv.Itoa(encodedID), "long_id": strconv.Itoa(longID)}}
}

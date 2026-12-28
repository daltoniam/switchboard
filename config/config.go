package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/specimport"
)

const (
	configDir  = "switchboard"
	configFile = "config.json"
)

// envMapping maps integration credential keys to environment variable names.
// When an env var is set, it overrides the corresponding JSON config value.
// These use standard/conventional env var names where they exist.
var envMapping = map[string]map[string]string{
	"redmine": {
		"base_url":   "REDMINE_BASE_URL",
		"api_key":    "REDMINE_API_KEY",
		"project_id": "REDMINE_PROJECT_ID",
		"ca_cert":    "REDMINE_CA_CERT",
	},
	"openproject": {
		"base_url":     "OPENPROJECT_BASE_URL",
		"api_token":    "OPENPROJECT_API_TOKEN",
		"workspace_id": "OPENPROJECT_WORKSPACE_ID",
		"ca_cert":      "OPENPROJECT_CA_CERT",
	},
	"jenkins": {
		"base_url":  "JENKINS_BASE_URL",
		"username":  "JENKINS_USERNAME",
		"api_token": "JENKINS_API_TOKEN",
		"ca_cert":   "JENKINS_CA_CERT",
	},
	"ntfy": {
		"base_url":  "NTFY_BASE_URL",
		"topic":     "NTFY_TOPIC",
		"api_token": "NTFY_API_TOKEN",
		"ca_cert":   "NTFY_CA_CERT",
	},
	"authentik": {
		"base_url": "AUTHENTIK_BASE_URL",
		"token":    "AUTHENTIK_TOKEN",
		"ca_cert":  "AUTHENTIK_CA_CERT",
	},
	"growthbook": {
		"api_key":  "GROWTHBOOK_API_KEY",
		"base_url": "GROWTHBOOK_BASE_URL",
		"ca_cert":  "GROWTHBOOK_CA_CERT",
	},
	"gatus": {
		"base_url": "GATUS_BASE_URL",
		"username": "GATUS_USERNAME",
		"password": "GATUS_PASSWORD",
		"ca_cert":  "GATUS_CA_CERT",
	},
	"snipeit": {
		"base_url": "SNIPEIT_BASE_URL",
		"token":    "SNIPEIT_TOKEN",
		"ca_cert":  "SNIPEIT_CA_CERT",
	},
	"wazuh": {
		"base_url": "WAZUH_BASE_URL",
		"username": "WAZUH_USERNAME",
		"password": "WAZUH_PASSWORD",
		"ca_cert":  "WAZUH_CA_CERT",
	},
	"nexus": {
		"base_url":     "NEXUS_BASE_URL",
		"username":     "NEXUS_USERNAME",
		"password":     "NEXUS_PASSWORD",
		"repositories": "NEXUS_REPOSITORIES",
		"ca_cert":      "NEXUS_CA_CERT",
	},
	"glpi": {
		"base_url":   "GLPI_BASE_URL",
		"user_token": "GLPI_USER_TOKEN",
		"app_token":  "GLPI_APP_TOKEN",
		"profile_id": "GLPI_PROFILE_ID",
		"entity_id":  "GLPI_ENTITY_ID",
		"ca_cert":    "GLPI_CA_CERT",
	},
	"semaphoreui": {
		"base_url":   "SEMAPHOREUI_BASE_URL",
		"api_token":  "SEMAPHOREUI_API_TOKEN",
		"project_id": "SEMAPHOREUI_PROJECT_ID",
		"ca_cert":    "SEMAPHOREUI_CA_CERT",
	},
	"argoworkflows": {
		"base_url":  "ARGO_WORKFLOWS_BASE_URL",
		"namespace": "ARGO_WORKFLOWS_NAMESPACE",
		"token":     "ARGO_WORKFLOWS_TOKEN",
		"ca_cert":   "ARGO_WORKFLOWS_CA_CERT",
	},
	"github": {
		"token": "GITHUB_TOKEN",
	},
	"forgejo": {
		"base_url": "FORGEJO_BASE_URL",
		"token":    "FORGEJO_TOKEN",
	},
	"datadog": {
		"api_key": "DD_API_KEY",
		"app_key": "DD_APP_KEY",
		"site":    "DD_SITE",
	},
	"linear": {
		"api_key": "LINEAR_API_KEY",
	},
	"sentry": {
		"auth_token":   "SENTRY_AUTH_TOKEN",
		"organization": "SENTRY_ORG",
	},
	"slack": {
		"token":   "SLACK_TOKEN",
		"cookie":  "SLACK_COOKIE",
		"team_id": "SLACK_TEAM_ID",
	},
	"likec4excalidraw": {
		"base_url":  "LIKEC4_EXCALIDRAW_BASE_URL",
		"mcp_token": "LIKEC4_EXCALIDRAW_MCP_TOKEN",
	},
	"metabase": {
		"api_key":          "METABASE_API_KEY",
		"url":              "METABASE_URL",
		"mcp_access_token": "METABASE_MCP_ACCESS_TOKEN",
	},
	"paperless": {
		"token": "PAPERLESS_TOKEN",
		"url":   "PAPERLESS_URL",
	},
	"obsidian": {
		"api_key":                  "OBSIDIAN_API_KEY",
		"base_url":                 "OBSIDIAN_BASE_URL",
		"ca_cert":                  "OBSIDIAN_CA_CERT",
		"insecure_skip_tls_verify": "OBSIDIAN_INSECURE_SKIP_TLS_VERIFY",
	},
	"aikido": {
		"client_id":     "AIKIDO_CLIENT_ID",
		"client_secret": "AIKIDO_CLIENT_SECRET",
		"region":        "AIKIDO_REGION",
		"base_url":      "AIKIDO_BASE_URL",
	},
	"airflow": {
		"base_url":     "AIRFLOW_BASE_URL",
		"username":     "AIRFLOW_USERNAME",
		"password":     "AIRFLOW_PASSWORD",
		"access_token": "AIRFLOW_ACCESS_TOKEN",
	},
	"recoll": {
		"base_url": "RECOLL_URL",
	},
	"imessage": {
		"db_path":        "IMESSAGE_DB_PATH",
		"contacts_dir":   "IMESSAGE_CONTACTS_DIR",
		"allow_send":     "IMESSAGE_ALLOW_SEND",
		"send_allowlist": "IMESSAGE_SEND_ALLOWLIST",
	},
	"aws": {
		"access_key_id":     "AWS_ACCESS_KEY_ID",
		"secret_access_key": "AWS_SECRET_ACCESS_KEY",
		"session_token":     "AWS_SESSION_TOKEN",
		"region":            "AWS_REGION",
	},
	"posthog": {
		"api_key":    "POSTHOG_API_KEY",
		"project_id": "POSTHOG_PROJECT_ID",
		"base_url":   "POSTHOG_URL",
	},
	"jira": {
		"email":     "JIRA_EMAIL",
		"api_token": "JIRA_API_TOKEN",
		"domain":    "JIRA_DOMAIN",
	},
	"confluence": {
		"email":     "CONFLUENCE_EMAIL",
		"api_token": "CONFLUENCE_API_TOKEN",
		"domain":    "CONFLUENCE_DOMAIN",
	},
	"mysql": {
		"connection_string": "MYSQL_DSN",
		"host":              "MYSQL_HOST",
		"port":              "MYSQL_PORT",
		"user":              "MYSQL_USER",
		"password":          "MYSQL_PASSWORD",
		"database":          "MYSQL_DATABASE",
		"tls":               "MYSQL_TLS",
	},
	"postgres": {
		"connection_string": "DATABASE_URL",
		"host":              "PGHOST",
		"port":              "PGPORT",
		"user":              "PGUSER",
		"password":          "PGPASSWORD",
		"database":          "PGDATABASE",
		"sslmode":           "PGSSLMODE",
	},
	"rwx": {
		"access_token": "RWX_ACCESS_TOKEN",
		"org":          "RWX_ORG",
		"cli_path":     "RWX_CLI_PATH",
	},
	"elasticsearch": {
		"base_url": "ELASTICSEARCH_URL",
		"api_key":  "ELASTICSEARCH_API_KEY",
		"username": "ELASTICSEARCH_USERNAME",
		"password": "ELASTICSEARCH_PASSWORD",
	},
	"ollama": {
		"base_url": "OLLAMA_HOST",
		"api_key":  "OLLAMA_API_KEY",
	},
	"salesforce": {
		"access_token": "SALESFORCE_ACCESS_TOKEN",
		"instance_url": "SALESFORCE_INSTANCE_URL",
		"api_version":  "SALESFORCE_API_VERSION",
	},
	"servicenow": {
		"instance_url": "SERVICENOW_INSTANCE_URL",
		"username":     "SERVICENOW_USERNAME",
		"password":     "SERVICENOW_PASSWORD",
		"access_token": "SERVICENOW_ACCESS_TOKEN",
	},
	"netsuite": {
		"account_id":      "NETSUITE_ACCOUNT_ID",
		"consumer_key":    "NETSUITE_CONSUMER_KEY",
		"consumer_secret": "NETSUITE_CONSUMER_SECRET",
		"token_id":        "NETSUITE_TOKEN_ID",
		"token_secret":    "NETSUITE_TOKEN_SECRET",
		"access_token":    "NETSUITE_ACCESS_TOKEN",
		"base_url":        "NETSUITE_BASE_URL",
	},
	"cloudflare": {
		"api_token":  "CLOUDFLARE_API_TOKEN",
		"account_id": "CLOUDFLARE_ACCOUNT_ID",
	},
	"digitalocean": {
		"api_token": "DIGITALOCEAN_TOKEN",
	},
	"fly": {
		"api_token": "FLY_API_TOKEN",
	},
	"kubernetes": {
		"kubeconfig":               "KUBECONFIG_CONTENT",
		"kubeconfig_path":          "KUBECONFIG",
		"context":                  "KUBECONTEXT",
		"namespace":                "KUBENAMESPACE",
		"api_server":               "KUBERNETES_API_SERVER",
		"token":                    "KUBERNETES_TOKEN",
		"ca_cert":                  "KUBERNETES_CA_CERT",
		"insecure_skip_tls_verify": "KUBERNETES_INSECURE_SKIP_TLS_VERIFY",
		"in_cluster":               "KUBERNETES_IN_CLUSTER",
		"clusters":                 "KUBERNETES_CLUSTERS",
		"allow_mutations":          "KUBERNETES_ALLOW_MUTATIONS",
	},
	"vercel": {
		"api_token": "VERCEL_API_TOKEN",
		"team_id":   "VERCEL_TEAM_ID",
		"team_slug": "VERCEL_TEAM_SLUG",
		"base_url":  "VERCEL_BASE_URL",
	},
	"snowflake": {
		"account":       "SNOWFLAKE_ACCOUNT",
		"token":         "SNOWFLAKE_TOKEN",
		"user":          "SNOWFLAKE_USER",
		"private_key":   "SNOWFLAKE_PRIVATE_KEY",
		"warehouse":     "SNOWFLAKE_WAREHOUSE",
		"database":      "SNOWFLAKE_DATABASE",
		"schema":        "SNOWFLAKE_SCHEMA",
		"role":          "SNOWFLAKE_ROLE",
		"semantic_view": "SNOWFLAKE_SEMANTIC_VIEW",
		"account_url":   "SNOWFLAKE_ACCOUNT_URL",
	},
	"acp": {
		"config": "ACP_CONFIG",
	},
	"botidentity": {
		"github_token":        "BOTIDENTITY_GITHUB_TOKEN",
		"slack_config_token":  "BOTIDENTITY_SLACK_CONFIG_TOKEN",
		"slack_refresh_token": "BOTIDENTITY_SLACK_REFRESH_TOKEN",
	},
	"x": {
		"bearer_token": "X_BEARER_TOKEN",
	},
	"druid": {
		"base_url": "DRUID_BASE_URL",
		"username": "DRUID_USERNAME",
		"password": "DRUID_PASSWORD",
		"ca_cert":  "DRUID_CA_CERT",
	},
	"prometheus": {
		"base_url":     "PROMETHEUS_BASE_URL",
		"username":     "PROMETHEUS_USERNAME",
		"password":     "PROMETHEUS_PASSWORD",
		"bearer_token": "PROMETHEUS_BEARER_TOKEN",
		"headers":      "PROMETHEUS_HEADERS",
		"ca_cert":      "PROMETHEUS_CA_CERT",
	},
	"signoz": {
		"api_key":  "SIGNOZ_API_KEY",
		"base_url": "SIGNOZ_BASE_URL",
	},
	"nomad": {
		"address": "NOMAD_ADDR",
		"token":   "NOMAD_TOKEN",
	},
	"agents": {
		"base_url": "AGENTS_BASE_URL",
		"a2a_url":  "AGENTS_A2A_URL",
		"token":    "AGENTS_TOKEN",
	},
	"stripe": {
		"api_key":  "STRIPE_API_KEY",
		"account":  "STRIPE_ACCOUNT",
		"base_url": "STRIPE_BASE_URL",
	},
	"gong": {
		"access_key":        "GONG_ACCESS_KEY",
		"access_key_secret": "GONG_ACCESS_KEY_SECRET",
		"base_url":          "GONG_BASE_URL",
	},
	"hubspot": {
		"access_token": "HUBSPOT_ACCESS_TOKEN",
		"base_url":     "HUBSPOT_BASE_URL",
	},
	"intercom": {
		"access_token": "INTERCOM_ACCESS_TOKEN",
		"base_url":     "INTERCOM_BASE_URL",
	},
	"front": {
		"access_token": "FRONT_ACCESS_TOKEN",
		"base_url":     "FRONT_BASE_URL",
	},
	"grafana": {
		"base_url":              "GRAFANA_URL",
		"service_account_token": "GRAFANA_SERVICE_ACCOUNT_TOKEN",
	},
	"groupme": {
		"access_token": "GROUPME_ACCESS_TOKEN",
		"base_url":     "GROUPME_BASE_URL",
	},
	"onepassword": {
		"account_name":          "OP_ACCOUNT_NAME",
		"service_account_token": "OP_SERVICE_ACCOUNT_TOKEN",
	},
	"discord": {
		"bot_token": "DISCORD_BOT_TOKEN",
		"base_url":  "DISCORD_BASE_URL",
	},
	"grist": {
		"api_key":  "GRIST_API_KEY",
		"base_url": "GRIST_HOST",
	},
	"ramp": {
		"access_token": "RAMP_ACCESS_TOKEN",
		"base_url":     "RAMP_BASE_URL",
	},
	"zendesk": {
		"subdomain":    "ZENDESK_SUBDOMAIN",
		"email":        "ZENDESK_EMAIL",
		"api_token":    "ZENDESK_API_TOKEN",
		"access_token": "ZENDESK_ACCESS_TOKEN",
		"base_url":     "ZENDESK_BASE_URL",
	},
	"okta": {
		"api_token": "OKTA_API_TOKEN",
		"org_url":   "OKTA_ORG_URL",
	},
	"keycloak": {
		"base_url":      "KEYCLOAK_BASE_URL",
		"realm":         "KEYCLOAK_REALM",
		"client_id":     "KEYCLOAK_CLIENT_ID",
		"client_secret": "KEYCLOAK_CLIENT_SECRET",
	},
	"pagerduty": {
		"api_token":  "PAGERDUTY_API_TOKEN",
		"from_email": "PAGERDUTY_FROM_EMAIL",
		"base_url":   "PAGERDUTY_BASE_URL",
	},
	"launchdarkly": {
		"access_token": "LAUNCHDARKLY_ACCESS_TOKEN",
		"base_url":     "LAUNCHDARKLY_BASE_URL",
	},
	"dbt": {
		"token":       "DBT_TOKEN",
		"account_id":  "DBT_ACCOUNT_ID",
		"base_url":    "DBT_BASE_URL",
		"prod_job_id": "DBT_PROD_JOB_ID",
	},
	"tailscale": {
		"api_key":             "TAILSCALE_API_KEY",
		"oauth_client_id":     "TAILSCALE_OAUTH_CLIENT_ID",
		"oauth_client_secret": "TAILSCALE_OAUTH_CLIENT_SECRET",
		"tailnet":             "TAILSCALE_TAILNET",
		"base_url":            "TAILSCALE_BASE_URL",
	},
	"sourcebot": {
		"base_url": "SOURCEBOT_BASE_URL",
		"api_key":  "SOURCEBOT_API_KEY",
	},
	"openbao": {
		"base_url":    "OPENBAO_BASE_URL",
		"token":       "OPENBAO_TOKEN",
		"mount":       "OPENBAO_MOUNT",
		"path_prefix": "OPENBAO_PATH_PREFIX",
		"ca_cert":     "OPENBAO_CA_CERT",
	},
	"microsoft365": {
		"access_token":  "MICROSOFT365_ACCESS_TOKEN",
		"refresh_token": "MICROSOFT365_REFRESH_TOKEN",
		"client_id":     "MICROSOFT365_CLIENT_ID",
		"client_secret": "MICROSOFT365_CLIENT_SECRET",
		"tenant_id":     "MICROSOFT365_TENANT_ID",
		"base_url":      "MICROSOFT365_BASE_URL",
	},
	"figma": {
		"mcp_access_token": "FIGMA_MCP_ACCESS_TOKEN",
		"base_url":         "FIGMA_MCP_BASE_URL",
	},
	"notion": {
		"mcp_access_token": "NOTION_MCP_ACCESS_TOKEN",
		"mcp_base_url":     "NOTION_MCP_BASE_URL",
	},
	"mobbin": {
		"mcp_access_token": "MOBBIN_MCP_ACCESS_TOKEN",
		"base_url":         "MOBBIN_MCP_BASE_URL",
	},
	"higgsfield": {
		"mcp_access_token": "HIGGSFIELD_MCP_ACCESS_TOKEN",
		"base_url":         "HIGGSFIELD_MCP_BASE_URL",
	},
	"ashby": {
		"mcp_access_token": "ASHBY_MCP_ACCESS_TOKEN",
		"base_url":         "ASHBY_MCP_BASE_URL",
		"api_key":          "ASHBY_API_KEY",
		"api_base_url":     "ASHBY_API_BASE_URL",
	},
	"panther": {
		"instance_url":     "PANTHER_INSTANCE_URL",
		"api_token":        "PANTHER_API_TOKEN",
		"mcp_access_token": "PANTHER_MCP_ACCESS_TOKEN",
	},
	"render": {
		"api_key":      "RENDER_API_KEY",
		"workspace_id": "RENDER_WORKSPACE_ID",
		"base_url":     "RENDER_MCP_BASE_URL",
	},
}

// googleWorkspaceIntegrations lists the integrations that share one Google
// Cloud OAuth client. The shared GOOGLE_OAUTH_CLIENT_ID / _SECRET env vars are
// fanned out to each of them so a headless/Docker deployment can configure the
// whole Google Workspace suite with two variables. Env names match the hosted
// Switchboard product for parity.
var googleWorkspaceIntegrations = []string{
	"gmail", "gcal", "gdrive", "gdocs", "gsheets", "gslides",
	"gforms", "gtasks", "gchat", "gpeople", "gmeet",
}

func init() {
	for _, name := range googleWorkspaceIntegrations {
		envMapping[name] = map[string]string{
			mcp.CredKeyClientID:     "GOOGLE_OAUTH_CLIENT_ID",
			mcp.CredKeyClientSecret: "GOOGLE_OAUTH_CLIENT_SECRET",
		}
	}
}

// EnvMapping returns the env var mapping table. Useful for documentation and debugging.
func EnvMapping() map[string]map[string]string {
	return envMapping
}

type manager struct {
	mu        sync.RWMutex
	cfg       *mcp.Config // runtime config, including environment overrides
	persisted *mcp.Config // durable config, never containing environment overrides
	filePath  string
	envLookup func(string) string // defaults to os.Getenv; override in tests
	// base is the file as this process last read or wrote it, so a save can
	// tell its own changes from changes another process saved since.
	base         *mcp.Config
	fileLockHeld bool
}

// NewManager returns a ConfigService backed by a JSON file at ~/.config/switchboard/config.json.
// After loading the JSON config, environment variables are overlaid on top.
// Any env var that maps to an integration credential will override the JSON value.
func NewManager() (mcp.ConfigService, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	m := &manager{filePath: path, envLookup: os.Getenv}
	if err := m.Load(); err != nil {
		return nil, err
	}
	return m, nil
}

func configPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	return filepath.Join(home, ".config", configDir, configFile), nil
}

func defaultConfig() *mcp.Config {
	return &mcp.Config{
		Integrations: map[string]*mcp.IntegrationConfig{
			"redmine": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "api_key": "", "project_id": "", "ca_cert": ""},
			},
			"openproject": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "api_token": "", "workspace_id": "", "ca_cert": ""},
			},
			"jenkins": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "username": "", "api_token": "", "ca_cert": ""},
			},
			"ntfy": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "topic": "", "api_token": "", "ca_cert": ""},
			},
			"authentik": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "token": "", "ca_cert": ""},
			},
			"growthbook": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "base_url": "", "ca_cert": ""},
			},
			"gatus": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "username": "", "password": "", "ca_cert": ""},
			},
			"snipeit": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "token": "", "ca_cert": ""},
			},
			"wazuh": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "username": "", "password": "", "ca_cert": ""},
			},
			"nexus": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "username": "", "password": "", "repositories": "", "ca_cert": ""},
			},
			"glpi": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "user_token": "", "app_token": "", "profile_id": "", "entity_id": "", "ca_cert": ""},
			},
			"semaphoreui": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "api_token": "", "project_id": "", "ca_cert": ""},
			},
			"argoworkflows": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "namespace": "", "token": "", "ca_cert": ""},
			},
			"github": {
				Enabled:     false,
				Credentials: mcp.Credentials{"token": "", mcp.CredKeyClientID: "", mcp.CredKeyTokenSource: ""},
			},
			"forgejo": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "token": ""},
			},
			"datadog": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "app_key": "", "site": ""},
			},
			"linear": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "mcp_access_token": "", mcp.CredKeyTokenSource: ""},
			},
			"sentry": {
				Enabled:     false,
				Credentials: mcp.Credentials{"auth_token": "", "organization": "", mcp.CredKeyClientID: "", mcp.CredKeyTokenSource: ""},
			},
			"slack": {
				Enabled:     false,
				Credentials: mcp.Credentials{"token": "", "cookie": "", "team_id": "", mcp.CredKeyTokenSource: ""},
			},
			"likec4excalidraw": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "mcp_token": ""},
			},
			"figma": {
				Enabled:     false,
				Credentials: mcp.Credentials{"mcp_access_token": "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"mobbin": {
				Enabled:     false,
				Credentials: mcp.Credentials{"mcp_access_token": "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"higgsfield": {
				Enabled:     false,
				Credentials: mcp.Credentials{"mcp_access_token": "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"ashby": {
				Enabled:     false,
				Credentials: mcp.Credentials{"mcp_access_token": "", "base_url": "", "api_key": "", "api_base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"panther": {
				Enabled:     false,
				Credentials: mcp.Credentials{"instance_url": "", "api_token": "", "mcp_access_token": "", mcp.CredKeyTokenSource: ""},
			},
			"render": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "workspace_id": "", "base_url": ""},
			},
			"metabase": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "url": "", "mcp_access_token": "", mcp.CredKeyTokenSource: ""},
			},
			"paperless": {
				Enabled:     false,
				Credentials: mcp.Credentials{"token": "", "url": ""},
			},
			"obsidian": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "base_url": "", "ca_cert": "", "insecure_skip_tls_verify": ""},
			},
			"influxdb": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "api_token": "", "org_id": "", "ca_cert": ""},
			},
			"aikido": {
				Enabled:     false,
				Credentials: mcp.Credentials{"client_id": "", "client_secret": "", "region": "", "base_url": ""},
			},
			"airflow": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "username": "", "password": "", "access_token": ""},
			},
			"recoll": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": ""},
			},
			"imessage": {
				Enabled:     false,
				Credentials: mcp.Credentials{"db_path": "", "contacts_dir": "", "allow_send": "", "send_allowlist": ""},
			},
			"aws": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_key_id": "", "secret_access_key": "", "session_token": "", "region": ""},
			},
			"posthog": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "project_id": "", "base_url": ""},
			},
			"mysql": {
				Enabled:     false,
				Credentials: mcp.Credentials{"connection_string": "", "host": "", "port": "", "user": "", "password": "", "database": "", "tls": "", "connections": ""},
			},
			"postgres": {
				Enabled:     false,
				Credentials: mcp.Credentials{"connection_string": "", "host": "", "port": "", "user": "", "password": "", "database": "", "sslmode": "", "read_only": "", "connections": ""},
			},
			"clickhouse": {
				Enabled:     false,
				Credentials: mcp.Credentials{"host": "", "port": "", "username": "", "password": "", "database": "", "secure": "", "skip_verify": "", "connections": ""},
			},
			"elasticsearch": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "api_key": "", "username": "", "password": ""},
			},
			"pganalyze": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "base_url": ""},
			},
			"rwx": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "org": "", "cli_path": ""},
			},
			"gmail": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gcal": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gdrive": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", "upload_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gdocs": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gsheets": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gslides": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gforms": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gtasks": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gchat": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gpeople": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"gmeet": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "", "base_url": "", mcp.CredKeyTokenSource: ""},
			},
			"notion": {
				Enabled:     false,
				Credentials: mcp.Credentials{"token_v2": "", "mcp_access_token": "", mcp.CredKeyTokenSource: ""},
			},
			"ollama": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "api_key": ""},
			},
			"ynab": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": ""},
			},
			"stripe": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "account": "", "base_url": ""},
			},
			"gong": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_key": "", "access_key_secret": "", "base_url": ""},
			},
			"hubspot": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "base_url": ""},
			},
			"intercom": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "base_url": ""},
			},
			"front": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "base_url": ""},
			},
			"grafana": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "service_account_token": ""},
			},
			"groupme": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "base_url": ""},
			},
			"onepassword": {
				Enabled:     false,
				Credentials: mcp.Credentials{"account_name": "", "service_account_token": ""},
			},
			"discord": {
				Enabled:     false,
				Credentials: mcp.Credentials{"bot_token": "", "base_url": ""},
			},
			"grist": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "base_url": ""},
			},
			"ramp": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "base_url": ""},
			},
			"zendesk": {
				Enabled:     false,
				Credentials: mcp.Credentials{"subdomain": "", "email": "", "api_token": "", "access_token": "", "base_url": ""},
			},
			"okta": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_token": "", "org_url": ""},
			},
			"keycloak": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "realm": "", "client_id": "", "client_secret": ""},
			},
			"pagerduty": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_token": "", "from_email": "", "base_url": ""},
			},
			"launchdarkly": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "base_url": ""},
			},
			"dbt": {
				Enabled:     false,
				Credentials: mcp.Credentials{"token": "", "account_id": "", "base_url": "", "prod_job_id": ""},
			},
			"druid": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "username": "", "password": "", "ca_cert": ""},
			},
			"prometheus": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "username": "", "password": "", "bearer_token": "", "headers": "", "ca_cert": ""},
			},
			"tailscale": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "oauth_client_id": "", "oauth_client_secret": "", "tailnet": "", "base_url": ""},
			},
			"sourcebot": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "api_key": ""},
			},
			"openbao": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "token": "", "mount": "", "path_prefix": "", "ca_cert": ""},
			},
			"microsoft365": {
				Enabled: false,
				Credentials: mcp.Credentials{
					"access_token": "", "refresh_token": "", mcp.CredKeyClientID: "", mcp.CredKeyClientSecret: "",
					"tenant_id": "", "base_url": "", mcp.CredKeyTokenSource: "",
				},
			},
			"jira": {
				Enabled:     false,
				Credentials: mcp.Credentials{"email": "", "api_token": "", "domain": ""},
			},
			"confluence": {
				Enabled:     false,
				Credentials: mcp.Credentials{"email": "", "api_token": "", "domain": ""},
			},
			"gcp": {
				Enabled:     false,
				Credentials: mcp.Credentials{"project_id": "", "credentials_json": ""},
			},
			"suno": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "base_url": ""},
			},
			"amazon": {
				Enabled:     false,
				Credentials: mcp.Credentials{"email": "", "password": "", "otp_secret": "", "cookies": "", "domain": ""},
			},
			"salesforce": {
				Enabled:     false,
				Credentials: mcp.Credentials{"access_token": "", "instance_url": "", "api_version": ""},
			},
			"servicenow": {
				Enabled:     false,
				Credentials: mcp.Credentials{"instance_url": "", "username": "", "password": "", "access_token": ""},
			},
			"netsuite": {
				Enabled:     false,
				Credentials: mcp.Credentials{"account_id": "", "consumer_key": "", "consumer_secret": "", "token_id": "", "token_secret": "", "access_token": "", "base_url": ""},
			},
			"cloudflare": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_token": "", "account_id": ""},
			},
			"digitalocean": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_token": ""},
			},
			"fly": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_token": "", "base_url": ""},
			},
			"kubernetes": {
				Enabled:     false,
				Credentials: mcp.Credentials{"kubeconfig": "", "kubeconfig_path": "", "context": "", "namespace": "", "api_server": "", "token": "", "ca_cert": "", "insecure_skip_tls_verify": "", "in_cluster": "", "clusters": "", "allow_mutations": ""},
			},
			"vercel": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_token": "", "team_id": "", "team_slug": "", "base_url": ""},
			},
			"snowflake": {
				Enabled:     false,
				Credentials: mcp.Credentials{"account": "", "token": "", "user": "", "private_key": "", "warehouse": "", "database": "", "schema": "", "role": "", "semantic_view": "", "account_url": ""},
			},
			"acp": {
				Enabled:     false,
				Credentials: mcp.Credentials{"config": ""},
			},
			"web": {
				Enabled:     false,
				Credentials: mcp.Credentials{},
			},
			"botidentity": {
				Enabled:     false,
				Credentials: mcp.Credentials{"github_token": "", "github_app_pem": "", "github_app_id": "", "slack_config_token": "", "slack_refresh_token": "", "slack_bot_token": "", "aws_access_key_id": "", "aws_secret_access_key": "", "aws_session_token": "", "aws_region": ""},
			},
			"x": {
				Enabled:     false,
				Credentials: mcp.Credentials{"bearer_token": "", "client_id": "", "client_secret": ""},
			},
			"signoz": {
				Enabled:     false,
				Credentials: mcp.Credentials{"api_key": "", "base_url": "", "skip_verify": ""},
			},
			"nomad": {
				Enabled:     false,
				Credentials: mcp.Credentials{"address": "", "token": ""},
			},
			"agents": {
				Enabled:     false,
				Credentials: mcp.Credentials{"base_url": "", "a2a_url": "", "token": ""},
			},
			"switchboard": {
				Enabled:     false,
				Credentials: mcp.Credentials{},
			},
			"projectinterop": {
				Enabled:     false,
				Credentials: mcp.Credentials{"config_root": ""},
			},
		},
	}
}

func (m *manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	data, err := os.ReadFile(m.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			m.persisted = defaultConfig()
			m.cfg = cloneConfig(m.persisted)
			if saveErr := m.saveLocked(); saveErr != nil {
				return saveErr
			}
			m.applyEnvOverrides()
			return nil
		}
		return fmt.Errorf("read config: %w", err)
	}

	var cfg mcp.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	retiredWarnings := migrateRetiredIntegrations(&cfg)
	for _, warning := range retiredWarnings {
		logRetired("%s", warning)
	}
	m.persisted = mergeWithDefaults(&cfg)
	m.cfg = cloneConfig(m.persisted)
	m.base = cloneConfig(m.persisted)
	// Validate user-supplied globs from the config file (defaults have no globs).
	for name, ic := range cfg.Integrations {
		if err := mcp.ValidateToolGlobs(ic.ToolGlobs); err != nil {
			return fmt.Errorf("config: integration %q: %w", name, err)
		}
	}
	if err := mcp.ValidateProjectCatalogConfig(m.cfg.ProjectCatalog); err != nil {
		return err
	}
	if len(retiredWarnings) > 0 {
		// Best effort: a read-only config keeps working, it just warns again next start.
		if err := m.saveLocked(); err != nil {
			logRetired("config: could not save migrated config: %v", err)
		}
	}
	m.applyEnvOverrides()
	return nil
}

func mergeWithDefaults(file *mcp.Config) *mcp.Config {
	migrateRetiredIntegrations(file)
	cfg := defaultConfig()
	cfg.WasmModules = file.WasmModules
	cfg.SpecImports = file.SpecImports
	cfg.Marketplace = file.Marketplace
	cfg.SessionStore = file.SessionStore
	cfg.ShowDollarEstimate = file.ShowDollarEstimate
	cfg.DollarsPerMTokInput = file.DollarsPerMTokInput
	cfg.ProjectCatalog = file.ProjectCatalog
	cfg.Diagrams = file.Diagrams
	if file.Integrations == nil {
		return cfg
	}
	for name, fileIC := range file.Integrations {
		defIC, ok := cfg.Integrations[name]
		if !ok {
			cfg.Integrations[name] = fileIC
			continue
		}
		defIC.Enabled = fileIC.Enabled
		defIC.ToolGlobs = fileIC.ToolGlobs
		for k, v := range fileIC.Credentials {
			defIC.Credentials[k] = v
		}
		if fileIC.Identities != nil {
			defIC.Identities = fileIC.Identities
		}
	}
	return cfg
}

func cloneConfig(source *mcp.Config) *mcp.Config {
	if source == nil {
		return nil
	}
	data, err := json.Marshal(source)
	if err != nil {
		panic(fmt.Sprintf("clone config: %v", err))
	}
	var clone mcp.Config
	if err := json.Unmarshal(data, &clone); err != nil {
		panic(fmt.Sprintf("clone config: %v", err))
	}
	return &clone
}

func cloneIntegrationConfig(source *mcp.IntegrationConfig) *mcp.IntegrationConfig {
	if source == nil {
		return nil
	}
	return cloneConfig(&mcp.Config{
		Integrations: map[string]*mcp.IntegrationConfig{"integration": source},
	}).Integrations["integration"]
}

func (m *manager) applyEnvOverrides() {
	if m.cfg.Integrations == nil {
		return
	}
	for integration, mapping := range envMapping {
		ic, ok := m.cfg.Integrations[integration]
		if !ok {
			ic = &mcp.IntegrationConfig{
				Credentials: mcp.Credentials{},
			}
			m.cfg.Integrations[integration] = ic
		}
		if ic.Credentials == nil {
			ic.Credentials = mcp.Credentials{}
		}
		for credKey, envVar := range mapping {
			if val := m.envLookup(envVar); val != "" {
				ic.Credentials[credKey] = val
			}
		}
	}
}

func (m *manager) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.persisted == nil {
		m.persisted = cloneConfig(m.cfg)
	}
	return m.saveLocked()
}

func (m *manager) saveLocked() error {
	return m.withFileLock(context.Background(), m.writeLocked)
}

// writeLocked saves the config. Call with m.mu and the file lock held.
func (m *manager) writeLocked() error {
	if err := m.adoptSavedCredentials(); err != nil {
		return err
	}
	target := m.persisted
	if target == nil {
		target = m.cfg
	}
	data, err := json.MarshalIndent(target, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	if err := atomicWriteConfig(m.filePath, data); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	m.base = cloneConfig(target)
	return nil
}

func (m *manager) Get() *mcp.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg)
}

func (m *manager) durableConfigFromRuntime(cfg *mcp.Config) *mcp.Config {
	durable := cloneConfig(cfg)
	if m.persisted == nil {
		return durable
	}
	for name, mapping := range envMapping {
		durableIC := durable.Integrations[name]
		persistedIC := m.persisted.Integrations[name]
		if durableIC == nil || persistedIC == nil {
			continue
		}
		for credentialKey, envVar := range mapping {
			if m.envLookup(envVar) != "" {
				durableIC.Credentials[credentialKey] = persistedIC.Credentials[credentialKey]
			}
		}
	}
	return durable
}

func (m *manager) Update(cfg *mcp.Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateLocked(cloneConfig(cfg))
}

func (m *manager) UpdateConfig(update func(*mcp.Config) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := cloneConfig(m.cfg)
	if err := update(cfg); err != nil {
		return err
	}
	return m.updateLocked(cloneConfig(cfg))
}

func (m *manager) updateLocked(cfg *mcp.Config) error {
	for name, ic := range cfg.Integrations {
		if err := mcp.ValidateToolGlobs(ic.ToolGlobs); err != nil {
			return fmt.Errorf("integration %q: %w", name, err)
		}
	}
	if err := mcp.ValidateProjectCatalogConfig(cfg.ProjectCatalog); err != nil {
		return err
	}
	previousRuntime := m.cfg
	previousPersisted := m.persisted
	m.cfg = cfg
	m.persisted = m.durableConfigFromRuntime(cfg)
	if err := m.saveLocked(); err != nil {
		m.cfg = previousRuntime
		m.persisted = previousPersisted
		return err
	}
	return nil
}

func (m *manager) GetIntegration(name string) (*mcp.IntegrationConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ic, ok := m.cfg.Integrations[name]
	return cloneIntegrationConfig(ic), ok
}

func (m *manager) SetIntegration(name string, ic *mcp.IntegrationConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setIntegrationLocked(name, ic)
}

func (m *manager) UpdateIntegration(name string, update func(*mcp.IntegrationConfig) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ic := cloneIntegrationConfig(m.cfg.Integrations[name])
	if ic == nil {
		ic = &mcp.IntegrationConfig{Credentials: mcp.Credentials{}}
	}
	if err := update(ic); err != nil {
		return err
	}
	return m.setIntegrationLocked(name, ic)
}

func (m *manager) setIntegrationLocked(name string, ic *mcp.IntegrationConfig) error {
	if err := mcp.ValidateToolGlobs(ic.ToolGlobs); err != nil {
		return fmt.Errorf("integration %q: %w", name, err)
	}
	previous, existed := m.cfg.Integrations[name]
	if m.persisted == nil {
		m.persisted = cloneConfig(m.cfg)
	}
	previousPersisted, persistedExisted := m.persisted.Integrations[name]
	durable := cloneIntegrationConfig(ic)
	for credentialKey, envVar := range envMapping[name] {
		if m.envLookup(envVar) == "" || previous == nil || durable.Credentials[credentialKey] != previous.Credentials[credentialKey] {
			continue
		}
		if previousPersisted != nil {
			durable.Credentials[credentialKey] = previousPersisted.Credentials[credentialKey]
		}
	}
	m.cfg.Integrations[name] = cloneIntegrationConfig(ic)
	m.persisted.Integrations[name] = durable
	if err := m.saveLocked(); err != nil {
		if existed {
			m.cfg.Integrations[name] = previous
		} else {
			delete(m.cfg.Integrations, name)
		}
		if persistedExisted {
			m.persisted.Integrations[name] = previousPersisted
		} else {
			delete(m.persisted.Integrations, name)
		}
		return err
	}
	return nil
}

func (m *manager) SetWasmModules(modules []mcp.WasmModuleConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.persisted == nil {
		m.persisted = cloneConfig(m.cfg)
	}
	previousRuntime := m.cfg.WasmModules
	previousPersisted := m.persisted.WasmModules
	m.cfg.WasmModules = modules
	m.persisted.WasmModules = modules
	if err := m.saveLocked(); err != nil {
		m.cfg.WasmModules = previousRuntime
		m.persisted.WasmModules = previousPersisted
		return err
	}
	return nil
}

func (m *manager) SetSpecImports(imports []mcp.SpecImportConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.persisted == nil {
		m.persisted = cloneConfig(m.cfg)
	}
	previousRuntime := m.cfg.SpecImports
	previousPersisted := m.persisted.SpecImports
	imports = dedupeSpecImportConfigs(imports)
	m.cfg.SpecImports = imports
	m.persisted.SpecImports = imports
	if err := m.saveLocked(); err != nil {
		m.cfg.SpecImports = previousRuntime
		m.persisted.SpecImports = previousPersisted
		return err
	}
	return nil
}

func dedupeSpecImportConfigs(list []mcp.SpecImportConfig) []mcp.SpecImportConfig {
	seen := map[string]int{}
	out := make([]mcp.SpecImportConfig, 0, len(list))
	for _, si := range list {
		key := specimport.SanitizedName(si.Name)
		if idx, ok := seen[key]; ok {
			out[idx] = si
			continue
		}
		seen[key] = len(out)
		out = append(out, si)
	}
	return out
}

func (m *manager) EnabledIntegrations() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var names []string
	seen := make(map[string]struct{})
	for name, ic := range m.cfg.Integrations {
		if !ic.Enabled {
			continue
		}
		names = append(names, name)
		seen[name] = struct{}{}
	}
	// Spec imports are registered under their sanitized name and must be
	// reported here so search indexing and execute resolution can find them —
	// they live in a separate config list from built-in integrations.
	names = appendUniqueEnabledSpecImports(names, seen, m.cfg.SpecImports)
	return names
}

func appendUniqueEnabledSpecImports(names []string, seen map[string]struct{}, imports []mcp.SpecImportConfig) []string {
	for _, si := range imports {
		if !si.Enabled {
			continue
		}
		n := specimport.SanitizedName(si.Name)
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		names = append(names, n)
	}
	return names
}

func (m *manager) DefaultCredentialKeys(name string) []string {
	def := defaultConfig()
	ic, ok := def.Integrations[name]
	if !ok {
		return nil
	}
	keys := make([]string, 0, len(ic.Credentials))
	for k := range ic.Credentials {
		keys = append(keys, k)
	}
	return keys
}

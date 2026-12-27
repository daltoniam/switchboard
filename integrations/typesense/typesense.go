package typesense

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/compact"
)

//go:embed compact.yaml
var compactYAML []byte

var fieldCompactionSpecs = compact.MustLoadWithOverlay("typesense", compactYAML, compact.Options{Strict: false}).Specs

var (
	_              mcp.Integration                = (*typesense)(nil)
	_              mcp.FieldCompactionIntegration = (*typesense)(nil)
	_              mcp.PlainTextCredentials       = (*typesense)(nil)
	_              mcp.OptionalCredentials        = (*typesense)(nil)
	_              mcp.PlaceholderHints           = (*typesense)(nil)
	_              io.Closer                      = (*typesense)(nil)
	collectionName                                = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	fieldName                                     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

const operationTimeout = 15 * time.Second
const responseLimit = 2 << 20
const outputLimit = 40 << 10

type typesense struct {
	mu    sync.RWMutex
	state *apiClient
}

type apiClient struct {
	client          *http.Client
	baseURL, apiKey string
	collections     map[string]bool
	schemaMu        sync.RWMutex
	schemas         map[string]keywordSchema
}

type keywordSchema struct {
	fields  map[string]bool
	expires time.Time
}

func New() mcp.Integration                   { return &typesense{} }
func (t *typesense) Name() string            { return "typesense" }
func (t *typesense) PlainTextKeys() []string { return []string{"base_url", "collections", "ca_cert"} }
func (t *typesense) OptionalKeys() []string  { return []string{"ca_cert"} }
func (t *typesense) Placeholders() map[string]string {
	return map[string]string{
		"base_url":    "Trusted HTTPS Typesense 30.2 origin, no installation path",
		"api_key":     "Dedicated expiring API key: collections:list, collections:get, documents:search only",
		"collections": "Comma-separated approved collection names (letters, digits, underscore, hyphen), no regex",
		"ca_cert":     `Optional PEM CA certificate, literal \n accepted; TLS verification stays enabled`,
	}
}

func (t *typesense) clear() {
	if t.state != nil {
		t.state.client.CloseIdleConnections()
	}
	t.state = nil
}

func (t *typesense) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clear()
	return nil
}

func (t *typesense) Configure(_ context.Context, creds mcp.Credentials) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clear()
	raw := creds["base_url"]
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint == nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Opaque != "" || (endpoint.Path != "" && endpoint.Path != "/") || strings.ContainsAny(raw, "?#%\\") || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("typesense: base_url must be a trusted HTTPS origin without path, credentials, query or fragment")
	}
	if strings.HasSuffix(endpoint.Host, ":") {
		return fmt.Errorf("typesense: invalid base_url port")
	}
	if port := endpoint.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return fmt.Errorf("typesense: invalid base_url port")
		}
	}
	key := creds["api_key"]
	if key == "" || len(key) > 4096 || strings.ContainsFunc(key, func(r rune) bool { return r < 33 || r > 126 }) {
		return fmt.Errorf("typesense: api_key is required and must be printable ASCII without whitespace")
	}
	names := strings.Split(creds["collections"], ",")
	if len(names) > 100 {
		return fmt.Errorf("typesense: at most 100 approved collections are supported")
	}
	approved := make(map[string]bool, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if !collectionName.MatchString(name) || approved[name] {
			return fmt.Errorf("typesense: collections requires unique literal names using letters, digits, underscore or hyphen (1..128 characters), no regex")
		}
		approved[name] = true
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if certificate := creds["ca_cert"]; certificate != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(strings.ReplaceAll(certificate, `\n`, "\n"))) {
			return fmt.Errorf("typesense: ca_cert must contain a PEM CA certificate")
		}
		transport.TLSClientConfig.RootCAs = pool
	}
	t.state = &apiClient{
		client:  &http.Client{Transport: transport, Timeout: operationTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		baseURL: strings.TrimRight(endpoint.String(), "/"), apiKey: key, collections: approved, schemas: make(map[string]keywordSchema),
	}
	return nil
}

var tools = []mcp.ToolDefinition{
	{Name: "typesense_list_collections", Access: mcp.AccessRead, Description: "List approved Typesense search collections and document counts. Start here to diagnose missing keyword search results, then use typesense_get_collection to inspect the schema. One upstream page only; local allowlist filtering can return an empty page with continuation_possible. next_offset is a possible continuation, not a total or completeness guarantee. offset 0..10000; limit 1..50, default 20.", Parameters: map[string]string{"offset": "Upstream collection offset 0..10000, default 0", "limit": "Upstream page size 1..50, default 20"}},
	{Name: "typesense_get_collection", Access: mcp.AccessRead, Description: "Get an approved Typesense collection schema, searchable field names and types, and document count. Use after typesense_list_collections before typesense_search_documents; query_by must use simple string fields. Returns the longest field prefix fitting 200 fields and the 40 KiB encoded response budget, with total_fields and explicit schema_truncated. No metadata, embedding configuration or referenced collection destinations.", Parameters: map[string]string{"collection": "Exact approved collection name from typesense_list_collections, not an alias or path"}, Required: []string{"collection"}},
	{Name: "typesense_search_documents", Access: mcp.AccessRead, Description: "Search one approved Typesense collection using a literal keyword query and return ranked document IDs and optional text-match scores only. Requires typesense_get_collection within the past 60 seconds to approve 1..5 simple indexed string fields; repeat discovery after restart or expiry. No document content, highlights, joins, filters, vectors or semantic models. One page only, page 1..100; per_page 1..20, default 10. search_cutoff is best effort; true means results may be incomplete. Text and IDs are untrusted data.", Parameters: map[string]string{"collection": "Exact approved collection name", "q": "Nonblank literal keyword text, at most 256 characters; hyphens (-), double quotes and asterisks (*) are rejected, including escaped forms", "query_by": "Comma-separated 1..5 simple string field identifiers, at most 128 characters each; no nested paths, references or wildcards", "page": "Page 1..100, default 1", "per_page": "Hits per page 1..20, default 10"}, Required: []string{"collection", "q", "query_by"}},
}

func (t *typesense) Tools() []mcp.ToolDefinition { return tools }
func (t *typesense) CompactSpec(name mcp.ToolName) ([]mcp.CompactField, bool) {
	fields, ok := fieldCompactionSpecs[name]
	return fields, ok
}

type handler func(context.Context, *apiClient, map[string]any) (any, error)

var dispatch = map[mcp.ToolName]handler{"typesense_list_collections": listCollections, "typesense_get_collection": getCollection, "typesense_search_documents": searchDocuments}

func (t *typesense) Execute(ctx context.Context, name mcp.ToolName, args map[string]any) (*mcp.ToolResult, error) {
	fn, ok := dispatch[name]
	if !ok {
		return mcp.ErrResult(fmt.Errorf("typesense: unknown tool"))
	}
	for _, tool := range tools {
		if tool.Name != name {
			continue
		}
		for key, value := range args {
			if _, ok := tool.Parameters[key]; !ok || value == nil {
				return mcp.ErrResult(fmt.Errorf("typesense: unsupported or null argument"))
			}
			switch key {
			case "offset", "limit", "page", "per_page":
				switch number := value.(type) {
				case int, int64, json.Number, string:
				case float64:
					if math.IsNaN(number) || math.IsInf(number, 0) || number != math.Trunc(number) || number < 0 || number > 10000 {
						return mcp.ErrResult(fmt.Errorf("typesense: pagination must be bounded integers"))
					}
				default:
					return mcp.ErrResult(fmt.Errorf("typesense: pagination must be integers"))
				}
				parsed, err := mcp.ArgFloat64(args, key)
				if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed != math.Trunc(parsed) || parsed < 0 || parsed > 10000 || (key != "offset" && parsed == 0) {
					return mcp.ErrResult(fmt.Errorf("typesense: pagination is outside the supported integer range"))
				}
			default:
				if _, ok := value.(string); !ok {
					return mcp.ErrResult(fmt.Errorf("typesense: text argument required"))
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	t.mu.RLock()
	state := t.state
	t.mu.RUnlock()
	if state == nil {
		return mcp.ErrResult(mcp.ErrNotConfigured)
	}
	defer func() {
		t.mu.RLock()
		defer t.mu.RUnlock()
		if t.state != state {
			state.client.CloseIdleConnections()
		}
	}()
	output, err := fn(ctx, state, args)
	if err != nil {
		return mcp.ErrResult(err)
	}
	result, err := mcp.JSONResult(output)
	if err != nil {
		return mcp.ErrResult(fmt.Errorf("typesense: invalid projected response"))
	}
	if len(result.Data) > outputLimit {
		return mcp.ErrResult(fmt.Errorf("typesense: projected response too large (40 KiB limit), narrow the request"))
	}
	return result, nil
}

func (t *typesense) Healthy(ctx context.Context) bool {
	result, err := t.Execute(ctx, "typesense_list_collections", map[string]any{"limit": 1})
	return err == nil && result != nil && !result.IsError
}

func (c *apiClient) get(ctx context.Context, path string, query url.Values, output any) error {
	endpoint := c.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("typesense: request failed")
	}
	request.Header.Set("X-TYPESENSE-API-KEY", c.apiKey)
	request.Header.Set("Accept", "application/json")
	response, err := c.client.Do(request)
	if err != nil {
		return fmt.Errorf("typesense: request failed (network, TLS or deadline); verify the configured origin and CA")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		switch response.StatusCode {
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return fmt.Errorf("typesense: HTTP %d, invalid query or unsupported API version; use get_collection to select searchable string fields", response.StatusCode)
		case http.StatusUnauthorized:
			return fmt.Errorf("typesense: HTTP 401, invalid or expired API key")
		case http.StatusForbidden:
			return fmt.Errorf("typesense: HTTP 403, required read action or collection permission denied; do not escalate to admin")
		case http.StatusNotFound:
			return fmt.Errorf("typesense: HTTP 404, collection or supported API route not found")
		case http.StatusTooManyRequests:
			wait, err := strconv.ParseInt(response.Header.Get("Retry-After"), 10, 64)
			if err != nil || wait < 0 {
				wait = 0
			}
			if date, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil {
				wait = max(date.Unix()-time.Now().Unix(), 0)
			}
			return fmt.Errorf("typesense: HTTP 429, rate limited; retry after %d seconds (no automatic retry)", wait)
		default:
			return fmt.Errorf("typesense: HTTP %d, request rejected or service unavailable (redirects are not followed)", response.StatusCode)
		}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil {
		return fmt.Errorf("typesense: incomplete response or deadline exceeded")
	}
	if len(data) > responseLimit {
		return fmt.Errorf("typesense: upstream response too large (2 MiB decoded limit); incomplete results are not returned")
	}
	if err := json.Unmarshal(data, output); err != nil {
		return fmt.Errorf("typesense: invalid JSON response")
	}
	return nil
}

func validText(text string, limit int) bool {
	return utf8.ValidString(text) && utf8.RuneCountInString(text) <= limit && !strings.ContainsFunc(text, unicode.IsControl)
}

type collectionSummary struct {
	Name         string `json:"name"`
	NumDocuments *int64 `json:"num_documents"`
}

type collectionPage struct {
	Collections          []collectionSummary `json:"collections"`
	Offset               int                 `json:"offset"`
	Limit                int                 `json:"limit"`
	Scanned              int                 `json:"scanned_this_page"`
	Returned             int                 `json:"returned"`
	NextOffset           int                 `json:"next_offset"`
	ContinuationPossible bool                `json:"continuation_possible"`
	OffsetLimitReached   bool                `json:"offset_limit_reached"`
}

func listCollections(ctx context.Context, client *apiClient, args map[string]any) (any, error) {
	reader := mcp.NewArgs(args)
	offset, limit := reader.OptInt("offset", 0), reader.OptInt("limit", 20)
	if err := reader.Err(); err != nil {
		return nil, fmt.Errorf("typesense: invalid pagination arguments")
	}
	if offset < 0 || offset > 10000 || limit < 1 || limit > 50 {
		return nil, fmt.Errorf("typesense: offset must be 0..10000 and limit 1..50")
	}
	var upstream []collectionSummary
	if err := client.get(ctx, "/collections", url.Values{"offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limit)}, "exclude_fields": {"fields"}}, &upstream); err != nil {
		return nil, err
	}
	if upstream == nil || len(upstream) > limit {
		return nil, fmt.Errorf("typesense: invalid collection page")
	}
	output := collectionPage{Collections: []collectionSummary{}, Offset: offset, Limit: limit, Scanned: len(upstream), NextOffset: -1}
	for _, item := range upstream {
		if item.Name == "" || !validText(item.Name, 512) || item.NumDocuments == nil || *item.NumDocuments < 0 {
			return nil, fmt.Errorf("typesense: invalid collection summary")
		}
		if client.collections[item.Name] {
			output.Collections = append(output.Collections, item)
		}
	}
	output.Returned = len(output.Collections)
	if len(upstream) == limit {
		next := offset + len(upstream)
		output.ContinuationPossible = true
		if next <= 10000 {
			output.NextOffset = next
		} else {
			output.OffsetLimitReached = true
		}
	}
	return output, nil
}

type schemaField struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Facet    *bool  `json:"facet"`
	Sort     *bool  `json:"sort"`
	Optional *bool  `json:"optional"`
	Index    *bool  `json:"index"`
}

type collectionSchema struct {
	Name                string        `json:"name"`
	NumDocuments        *int64        `json:"num_documents"`
	DefaultSortingField *string       `json:"default_sorting_field"`
	Fields              []schemaField `json:"fields"`
	TotalFields         int           `json:"total_fields"`
	SchemaTruncated     bool          `json:"schema_truncated"`
}

func getCollection(ctx context.Context, client *apiClient, args map[string]any) (any, error) {
	name, err := mcp.ArgStr(args, "collection")
	if err != nil || !client.collections[name] {
		return nil, fmt.Errorf("typesense: collection must be an exact configured approved name")
	}
	var output collectionSchema
	if err := client.get(ctx, "/collections/"+url.PathEscape(name), nil, &output); err != nil {
		return nil, err
	}
	if output.Name != name || output.NumDocuments == nil || *output.NumDocuments < 0 || output.Fields == nil || (output.DefaultSortingField != nil && !validText(*output.DefaultSortingField, 512)) {
		return nil, fmt.Errorf("typesense: invalid or mismatched collection schema")
	}
	for _, field := range output.Fields {
		if field.Name == "" || field.Type == "" || !validText(field.Name, 512) || !validText(field.Type, 512) {
			return nil, fmt.Errorf("typesense: invalid schema field")
		}
	}
	output.TotalFields = len(output.Fields)
	size := len(`{"name":,"num_documents":,"default_sorting_field":,"fields":[],"total_fields":,"schema_truncated":false}`) + jsonStringBytes(output.Name) + len(strconv.FormatInt(*output.NumDocuments, 10)) + len(strconv.Itoa(output.TotalFields))
	if output.DefaultSortingField == nil {
		size += len("null")
	} else {
		size += jsonStringBytes(*output.DefaultSortingField)
	}
	retained := 0
	for index, field := range output.Fields[:min(len(output.Fields), 200)] {
		fieldSize := len(`{"name":,"type":,"facet":,"sort":,"optional":,"index":}`) + jsonStringBytes(field.Name) + jsonStringBytes(field.Type)
		for _, flag := range []*bool{field.Facet, field.Sort, field.Optional, field.Index} {
			fieldSize += len("null")
			if flag != nil && !*flag {
				fieldSize++
			}
		}
		if index > 0 {
			fieldSize++
		}
		nextSize := size + fieldSize
		if index+1 < output.TotalFields {
			nextSize--
		}
		if nextSize > outputLimit {
			break
		}
		size += fieldSize
		retained++
	}
	output.Fields = output.Fields[:retained]
	output.SchemaTruncated = retained < output.TotalFields
	keywords := make(map[string]bool)
	for _, field := range output.Fields {
		if fieldName.MatchString(field.Name) && (field.Type == "string" || field.Type == "string[]") && (field.Index == nil || *field.Index) {
			keywords[field.Name] = true
		}
	}
	client.schemaMu.Lock()
	client.schemas[name] = keywordSchema{fields: keywords, expires: time.Now().Add(time.Minute)}
	client.schemaMu.Unlock()
	return output, nil
}

func jsonStringBytes(value string) int {
	size := 2
	for _, character := range value {
		switch {
		case character == '"' || character == '\\':
			size += 2
		case character == '<' || character == '>' || character == '&' || character == '\u2028' || character == '\u2029':
			size += 6
		default:
			size += utf8.RuneLen(character)
		}
	}
	return size
}

type searchHit struct {
	DocumentID *string `json:"document_id,omitempty"`
	TextMatch  *uint64 `json:"text_match,omitempty"`
}

type searchOutput struct {
	Found        int64       `json:"found"`
	Page         int         `json:"page"`
	PerPage      int         `json:"per_page"`
	SearchTimeMS *int64      `json:"search_time_ms,omitempty"`
	SearchCutoff *bool       `json:"search_cutoff,omitempty"`
	Hits         []searchHit `json:"hits"`
}

func searchDocuments(ctx context.Context, client *apiClient, args map[string]any) (any, error) {
	reader := mcp.NewArgs(args)
	name, query, fields := reader.Str("collection"), reader.Str("q"), reader.Str("query_by")
	page, perPage := reader.OptInt("page", 1), reader.OptInt("per_page", 10)
	if err := reader.Err(); err != nil {
		return nil, fmt.Errorf("typesense: invalid search arguments")
	}
	if !client.collections[name] {
		return nil, fmt.Errorf("typesense: collection must be an exact configured approved name")
	}
	if strings.TrimSpace(query) == "" || strings.ContainsAny(query, "-\"*") || !validText(query, 256) {
		return nil, fmt.Errorf("typesense: q must be nonblank literal keyword text up to 256 characters; hyphens, double quotes and asterisks are not supported")
	}
	queryFields := strings.Split(fields, ",")
	if len(queryFields) > 5 {
		return nil, fmt.Errorf("typesense: query_by requires 1..5 simple field identifiers")
	}
	for _, field := range queryFields {
		if !fieldName.MatchString(field) {
			return nil, fmt.Errorf("typesense: query_by requires simple field identifiers, no nested paths, joins or wildcards")
		}
	}
	if page < 1 || page > 100 || perPage < 1 || perPage > 20 {
		return nil, fmt.Errorf("typesense: page must be 1..100 and per_page 1..20")
	}
	client.schemaMu.RLock()
	schema, known := client.schemas[name]
	client.schemaMu.RUnlock()
	if !known || time.Now().After(schema.expires) {
		return nil, fmt.Errorf("typesense: call typesense_get_collection first (schema approval expires after 60 seconds); only verified string fields support keyword search")
	}
	for _, field := range queryFields {
		if !schema.fields[field] {
			return nil, fmt.Errorf("typesense: query_by must select indexed string fields from typesense_get_collection; vectors, objects and unknown fields are not allowed")
		}
	}
	var upstream struct {
		Found        *int64 `json:"found"`
		Page         *int   `json:"page"`
		SearchTimeMS *int64 `json:"search_time_ms"`
		SearchCutoff *bool  `json:"search_cutoff"`
		Hits         []struct {
			Document struct {
				ID *string `json:"id"`
			} `json:"document"`
			TextMatch *uint64 `json:"text_match"`
		} `json:"hits"`
	}
	params := url.Values{"q": {query}, "query_by": {fields}, "page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}, "include_fields": {"id"}, "highlight_fields": {"none"}, "enable_highlight_v1": {"false"}, "search_cutoff_ms": {"2000"}}
	if err := client.get(ctx, "/collections/"+url.PathEscape(name)+"/documents/search", params, &upstream); err != nil {
		return nil, err
	}
	if upstream.Found == nil || *upstream.Found < 0 || upstream.Page == nil || *upstream.Page != page || upstream.Hits == nil || len(upstream.Hits) > perPage || (upstream.SearchTimeMS != nil && *upstream.SearchTimeMS < 0) {
		return nil, fmt.Errorf("typesense: invalid search response")
	}
	output := searchOutput{Found: *upstream.Found, Page: page, PerPage: perPage, SearchTimeMS: upstream.SearchTimeMS, SearchCutoff: upstream.SearchCutoff, Hits: []searchHit{}}
	for _, hit := range upstream.Hits {
		if hit.Document.ID != nil && !validText(*hit.Document.ID, 512) {
			return nil, fmt.Errorf("typesense: invalid or oversized document ID")
		}
		output.Hits = append(output.Hits, searchHit{DocumentID: hit.Document.ID, TextMatch: hit.TextMatch})
	}
	return output, nil
}

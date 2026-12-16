package webfetch

import mcp "github.com/daltoniam/switchboard"

var tools = []mcp.ToolDefinition{
	{
		Name:   "web_fetch",
		Access: mcp.AccessRead,
		Description: "Start here for web browsing: read a public HTTPS URL, documentation, API reference, README or changelog. " +
			"Returns readable HTML with links and metadata, or literal text, Markdown or JSON; continue with the returned start_index. " +
			"For PDFs and binary documents use document_read if available.",
		Parameters: map[string]string{
			"url":         "Full public HTTPS URL, without credentials.",
			"timeout":     "Request timeout in seconds (default 10, max 30).",
			"start_index": "Zero-based character offset in the extracted body (default 0). Reuse the same URL to continue.",
			"max_length":  "Body characters per page (1–40000, default 40000; also capped at 40000 UTF-8 bytes).",
		},
		Required: []string{"url"},
	},
}

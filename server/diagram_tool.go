package server

import (
	"context"
	"encoding/json"

	"github.com/daltoniam/switchboard/diagram"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// displayMermaidToolName is the native tool that renders Mermaid diagrams.
const displayMermaidToolName = "display_mermaid"

// DiagramDisplayer renders and delivers Mermaid diagrams for display_mermaid.
type DiagramDisplayer interface {
	Display(ctx context.Context, req diagram.Request) (*diagram.Result, error)
}

// WithDiagrams registers the display_mermaid tool backed by d. When nil,
// the tool is omitted (for example in hosted deployments with no desktop).
func WithDiagrams(d DiagramDisplayer) Option {
	return func(s *Server) { s.diagrams = d }
}

func displayMermaidTool() *mcpsdk.Tool {
	return &mcpsdk.Tool{
		Name: displayMermaidToolName,
		Description: `Render a Mermaid diagram to a PNG and show it to the user. Call directly; this is not an execute tool.

The text is validated first. Invalid Mermaid returns an error with the parser message and line number; fix the text and call again.
Colours follow the user's light/dark system setting unless theme is given.
Every diagram is saved to the Switchboard web UI history (/diagrams).

output (pick one, default "open"):
- "open": pop the PNG open in the user's default image viewer. Use when the user should see it now.
- "inline": return the PNG to you as an image. Use when you need to look at the result yourself.
- "url": return a link to the copy Switchboard serves. Use to share or embed the image.

Example: {"mermaid": "flowchart LR\n  A[Request] --> B{Cached?}\n  B -->|yes| C[Return]\n  B -->|no| D[Fetch]", "title": "Cache lookup", "output": "open"}`,
		InputSchema: objectSchema(map[string]any{
			"mermaid": map[string]any{
				"type":        "string",
				"description": "Mermaid diagram text, e.g. \"sequenceDiagram\\n  Alice->>Bob: Hi\". No ``` fences.",
			},
			"output": map[string]any{
				"type":        "string",
				"enum":        []string{string(diagram.OutputOpen), string(diagram.OutputInline), string(diagram.OutputURL)},
				"description": `How to deliver the PNG: "open" (default) shows it in the user's image viewer, "inline" returns the image to you, "url" returns a link.`,
			},
			"theme": map[string]any{
				"type":        "string",
				"enum":        []string{string(diagram.ThemeAuto), string(diagram.ThemeLight), string(diagram.ThemeDark)},
				"description": `Colour scheme. "auto" (default) follows the user's system light/dark setting.`,
			},
			"title": map[string]any{
				"type":        "string",
				"description": "Short label shown in the diagram history.",
			},
		}, []string{"mermaid"}),
	}
}

type displayMermaidArgs struct {
	Mermaid string `json:"mermaid"`
	Output  string `json:"output"`
	Theme   string `json:"theme"`
	Title   string `json:"title"`
}

type displayMermaidResponse struct {
	ID     string         `json:"id"`
	Output diagram.Output `json:"output"`
	Theme  diagram.Theme  `json:"theme"`
	Width  int            `json:"width"`
	Height int            `json:"height"`
	Opened bool           `json:"opened,omitempty"`
	URL    string         `json:"url,omitempty"`
	Path   string         `json:"path,omitempty"`
}

func (s *Server) handleDisplayMermaid(ctx context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	var args displayMermaidArgs
	if req.Params.Arguments != nil {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return errorResult("invalid arguments: " + err.Error()), nil
		}
	}
	result, err := s.diagrams.Display(ctx, diagram.Request{
		Source: args.Mermaid,
		Title:  args.Title,
		Output: diagram.Output(args.Output),
		Theme:  diagram.Theme(args.Theme),
	})
	if err != nil {
		if diagram.IsUserError(err) {
			return errorResult(err.Error() + "\n\nFix the diagram text or arguments and call display_mermaid again."), nil
		}
		return errorResult("display_mermaid failed: " + err.Error()), nil
	}

	resp := displayMermaidResponse{
		ID:     result.Record.ID,
		Output: result.Record.Output,
		Theme:  result.Record.Theme,
		Width:  result.Record.Width,
		Height: result.Record.Height,
	}
	switch result.Record.Output {
	case diagram.OutputOpen:
		resp.Opened = true
		resp.Path = result.Path
	case diagram.OutputURL:
		resp.URL = result.URL
	}
	text, err := json.Marshal(resp)
	if err != nil {
		return errorResult(err.Error()), nil
	}
	content := []mcpsdk.Content{&mcpsdk.TextContent{Text: string(text)}}
	if result.Record.Output == diagram.OutputInline {
		content = append(content, &mcpsdk.ImageContent{Data: result.PNG, MIMEType: "image/png"})
	}
	return &mcpsdk.CallToolResult{Content: content}, nil
}

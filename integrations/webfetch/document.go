package webfetch

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/markdown"
	"golang.org/x/net/html/charset"
)

type document struct {
	source, media, title, description string
	body                              string
	limited                           bool
}

func readDocument(resp *http.Response) (document, error) {
	media, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	d := document{source: resp.Request.URL.String(), media: media}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSource+1))
	if err != nil {
		return d, fmt.Errorf("reading response: %w", err)
	}
	d.limited = len(body) > maxSource
	withoutBOM := bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	if media == "application/pdf" || bytes.HasPrefix(bytes.TrimSpace(withoutBOM), []byte("%PDF-")) {
		return d, errors.New("unsupported PDF: use document_read if available")
	}
	sniffed, _, _ := mime.ParseMediaType(http.DetectContentType(withoutBOM))
	if media == "" {
		d.media = sniffed
	}
	// A recognized binary signature takes precedence over a misleading text label.
	if !strings.HasPrefix(sniffed, "text/") && sniffed != "application/xml" && sniffed != "application/octet-stream" {
		return d, fmt.Errorf("unsupported binary content (%s): use document_read if available", sniffed)
	}
	isHTML := d.media == "text/html" || d.media == "application/xhtml+xml"
	if !isHTML && !isPlainText(d.media, d.source) {
		return d, fmt.Errorf("unsupported content type %s: use document_read for binary documents if available", shortLine(d.media))
	}

	// Decode declared legacy charsets, but don't guess one for arbitrary binary input.
	label := params["charset"]
	if isHTML {
		// HTML byte order marks take precedence over HTTP and meta declarations.
		switch {
		case len(withoutBOM) < len(body):
			label = "utf-8"
		case bytes.HasPrefix(body, []byte("\xff\xfe")):
			label = "utf-16le"
		case bytes.HasPrefix(body, []byte("\xfe\xff")):
			label = "utf-16be"
		case label == "":
			label = metaCharset(body)
		}
	}
	if label != "" && !strings.EqualFold(label, "utf-8") && !strings.EqualFold(label, "utf8") {
		reader, err := charset.NewReaderLabel(label, bytes.NewReader(body))
		if err != nil {
			return d, fmt.Errorf("unsupported character encoding: %s", shortLine(label))
		}
		body, err = io.ReadAll(io.LimitReader(reader, maxSource+1))
		if err != nil {
			return d, fmt.Errorf("decoding response: %w", err)
		}
	}
	if len(body) > maxSource {
		d.limited = true
		end := maxSource
		for end > 0 && !utf8.RuneStart(body[end]) {
			end--
		}
		body = body[:end]
	}
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(body) || bytes.IndexFunc(body, func(r rune) bool {
		return r < ' ' && r != '\n' && r != '\r' && r != '\t' && r != '\f'
	}) >= 0 {
		return d, errors.New("unsupported binary or non-UTF-8 response: use document_read if available")
	}
	if isHTML {
		if err := d.extractHTML(body, resp.Request.URL); err != nil {
			return d, err
		}
	} else {
		// Preserve Markdown indentation, JSON numbers and literal angle brackets.
		d.body = string(body)
	}
	if strings.TrimSpace(d.body) == "" {
		if d.limited {
			return d, errors.New("no readable content before the source limit")
		}
		return d, errors.New("no readable content; web_fetch does not run JavaScript")
	}
	return d, nil
}

func isPlainText(media, rawURL string) bool {
	switch media {
	case "text/html":
		return false
	case "application/json", "application/yaml", "application/x-yaml", "application/xml", "application/javascript", "application/markdown":
		return true
	case "", "application/octet-stream":
		u, err := url.Parse(rawURL)
		if err != nil {
			return false
		}
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".txt", ".md", ".markdown", ".json", ".yaml", ".yml", ".csv":
			return true
		}
		return strings.EqualFold(u.Hostname(), "raw.githubusercontent.com")
	}
	return strings.HasPrefix(media, "text/") || strings.HasSuffix(media, "+json")
}

// Keep untrusted metadata on one line and within the MCP response budget.
func shortLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 512 {
		return strings.ToValidUTF8(s[:512], "") + "…"
	}
	return s
}

func (d document) page(start, length int) (mcp.Markdown, error) {
	// Offsets refer to the rendered body, never the headers or truncation notice.
	// Count characters but also enforce the server's byte budget on every page.
	from, to := -1, len(d.body)
	index := 0
	for pos, char := range d.body {
		if index == start {
			from = pos
		}
		if index == start+length || (from >= 0 && pos-from+utf8.RuneLen(char) > maxBody) {
			to = pos
			break
		}
		index++
	}
	if from < 0 {
		return "", fmt.Errorf("start_index is outside the available body (%d characters)", index)
	}

	// Reserve room above maxBody for the URL, three 512-byte metadata lines,
	// labels and both notices. Keep the bound even for synthetic documents.
	source := d.source
	if len(source) > maxURL {
		source = strings.ToValidUTF8(source[:maxURL-3], "") + "…"
	}
	b := markdown.NewBuilder()
	b.Raw("Source: " + source + "\nFetched: " + time.Now().UTC().Format(time.RFC3339) + "\n")
	b.Raw("Content-Type: " + shortLine(d.media) + "\n")
	if d.title != "" {
		b.Raw("Title: " + shortLine(d.title) + "\n")
	}
	if d.description != "" {
		b.Raw("Description: " + shortLine(d.description) + "\n")
	}
	b.BlankLine()
	b.Raw(d.body[from:to])
	if to < len(d.body) {
		b.Raw(fmt.Sprintf("\n\n[truncated — call web_fetch with the same url and start_index=%d]", index))
	}
	if d.limited {
		b.Raw("\n\n[truncated — 1 MiB source limit; content beyond this limit is unavailable]")
	}
	return b.Build(), nil
}

// web_fetch has always returned text, including to scripts. Its page is already
// rendered before dispatch returns, rather than wrapped in a JSON envelope.
func (*webfetch) RenderMarkdown(tool mcp.ToolName, data []byte) (mcp.Markdown, bool) {
	if tool != "web_fetch" || !bytes.HasPrefix(data, []byte("Source: ")) {
		return "", false
	}
	return mcp.Markdown(data), true
}

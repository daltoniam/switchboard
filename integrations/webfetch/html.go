package webfetch

import (
	"bytes"
	"fmt"
	"mime"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// Escape Markdown syntax without changing the URL's percent-encoded bytes.
var (
	linkDelimiters = strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`, " ", "%20", "<", "%3C", ">", "%3E")
	entityRef      = regexp.MustCompile(`&(?:[A-Za-z][A-Za-z0-9]+|#[0-9]+|#[xX][0-9a-fA-F]+);`)
)

func linkDestination(u *url.URL) string {
	return escapeEntities(linkDelimiters.Replace(u.String()))
}

// The HTML parser has already decoded references once. Protect literal entities
// from a second decoding in Markdown without escaping ordinary ampersands.
func escapeEntities(s string) string {
	if strings.Contains(s, "&") && strings.Contains(s, ";") {
		s = entityRef.ReplaceAllString(s, `\$0`)
	}
	return s
}

// Resolve links for display only. Never fetch embedded resources or follow links.
func resolveLink(base *url.URL, href string) *url.URL {
	href = strings.TrimSpace(href)
	if href == "" || len(href) > maxURL {
		return nil
	}
	u, err := base.Parse(href)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || len(u.String()) > maxURL {
		return nil
	}
	return u
}

// Inspect only early meta declarations. charset.DetermineEncoding also guesses
// Windows-1252 for undeclared pages, which can corrupt UTF-8 after an ASCII prefix.
func metaCharset(body []byte) string {
	z := html.NewTokenizer(bytes.NewReader(body[:min(1024, len(body))]))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := z.Token()
			if tag.Data != "meta" {
				continue
			}
			n := &html.Node{Attr: tag.Attr}
			label := attr(n, "charset")
			if label == "" && strings.EqualFold(attr(n, "http-equiv"), "content-type") {
				_, params, _ := mime.ParseMediaType(attr(n, "content"))
				label = params["charset"]
			}
			if enc, name := charset.Lookup(strings.TrimSpace(label)); enc != nil {
				// An ASCII-readable meta tag cannot itself be UTF-16.
				if strings.HasPrefix(name, "utf-16") {
					return "utf-8"
				}
				return name
			}
		}
	}
}

func hidden(n *html.Node) bool {
	switch n.Data {
	case "script", "style", "noscript", "template", "nav", "footer", "aside", "svg", "iframe", "canvas", "form":
		return true
	}
	for _, a := range n.Attr {
		switch a.Key {
		case "hidden":
			return true
		case "aria-hidden":
			if strings.EqualFold(a.Val, "true") {
				return true
			}
		case "role":
			if a.Val == "navigation" || a.Val == "banner" || a.Val == "contentinfo" {
				return true
			}
		case "style":
			for declaration := range strings.SplitSeq(strings.ToLower(a.Val), ";") {
				name, value, _ := strings.Cut(declaration, ":")
				name = strings.TrimSpace(name)
				value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "!important"))
				if (name == "display" && value == "none") || (name == "visibility" && value == "hidden") {
					return true
				}
			}
		}
	}
	return false
}

func (d *document) extractHTML(body []byte, source *url.URL) error {
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("parsing HTML: %w", err)
	}
	base := source
	var main, article *html.Node
	articles := 0
	var scan func(*html.Node)
	scan = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if hidden(n) {
				return
			}
			switch n.Data {
			case "title":
				if n.FirstChild != nil && d.title == "" {
					d.title = n.FirstChild.Data
				}
			case "meta":
				if strings.EqualFold(attr(n, "name"), "description") {
					d.description = attr(n, "content")
				}
			case "base":
				if u := resolveLink(source, attr(n, "href")); base == source && u != nil {
					base = u
				}
			case "article":
				article = n
				articles++
			}
			if main == nil && (n.Data == "main" || attr(n, "role") == "main") {
				main = n
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			scan(child)
		}
	}
	scan(root)
	// Prefer the main landmark, then a single article. Keep all articles on
	// index pages and fall back to the body when the landmark is empty.
	if main == nil && articles == 1 {
		main = article
	}
	if main != nil {
		d.render(main, base)
	}
	if d.body == "" {
		d.render(root, base)
	}
	return nil
}

// Render the parsed DOM directly, preserving whitespace in code and delaying
// separators so nested blocks and indented markup don't produce blank lines.
type htmlText struct {
	strings.Builder
	base         *url.URL
	separator    string
	indent       string
	afterMarker  bool
	heading      bool
	leadingSpace bool
	inline       strings.Builder
	inlineCode   bool
	lastOrdered  string
}

func (d *document) render(root *html.Node, base *url.URL) {
	r := htmlText{base: base}
	r.node(root, false, "")
	r.flush()
	d.body = strings.TrimSpace(r.String())
	// Absolute links can expand well beyond the size of the input HTML.
	if len(d.body) > maxSource {
		d.limited = true
		d.body = strings.ToValidUTF8(d.body[:maxSource], "")
	}
}

func (r *htmlText) write(s string) {
	r.lastOrdered = ""
	if r.afterMarker {
		r.WriteByte(' ')
		r.afterMarker = false
	} else if r.Len() > 0 {
		r.WriteString(r.separator)
		if strings.HasSuffix(r.separator, "\n") {
			r.WriteString(r.indent)
		}
	} else {
		r.leadingSpace = r.separator == " "
	}
	r.separator = ""
	r.WriteString(s)
}

var (
	literalText = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `_`, `\_`, "`", "\\`", `~`, `\~`, `!`, `\!`, `[`, `\[`, `]`, `\]`, `<`, `\<`, `>`, `\>`, `|`, `\|`)
	blockMarker = regexp.MustCompile(`^(?:(\d{1,9})[.)]|#{1,6}|\+|-+|=+)(?: |$)`)
)

// Buffer consecutive runs of visible text or code. Inline wrappers and skipped
// nodes must not split Markdown markers, character references or delimiters.
func (r *htmlText) text(s string) {
	if s == "" {
		return
	}
	if r.inlineCode {
		r.flush()
	}
	r.inline.WriteString(s)
}

func (r *htmlText) flush() {
	if r.inline.Len() == 0 {
		return
	}
	s := r.inline.String()
	r.inline.Reset()
	if r.inlineCode {
		r.inlineCode = false
		r.writeCode(s, true)
		return
	}
	trimmed := strings.TrimSpace(s)
	if r.separator == "" && len(strings.TrimLeftFunc(s, unicode.IsSpace)) < len(s) {
		r.separator = " "
	}
	if trimmed == "" {
		return
	}
	text := escapeEntities(literalText.Replace(strings.Join(strings.Fields(trimmed), " ")))
	if r.heading {
		text = strings.ReplaceAll(text, "#", `\#`)
	} else if r.Len() == 0 || r.afterMarker || strings.HasSuffix(r.separator, "\n") {
		if match := blockMarker.FindStringSubmatch(text); match != nil {
			pos := len(match[1])
			text = text[:pos] + `\` + text[pos:]
		}
	}
	r.write(text)
	if len(strings.TrimRightFunc(s, unicode.IsSpace)) < len(s) {
		r.separator = " "
	}
}

// Collect literal code across syntax-highlighting spans before choosing a
// delimiter: even a single run of backticks can span several text nodes.
func codeText(b *strings.Builder, n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case html.TextNode:
			b.WriteString(c.Data)
		case html.ElementNode:
			if hidden(c) {
				continue
			}
			if c.Data == "br" {
				b.WriteByte('\n')
			}
			codeText(b, c)
		}
	}
}

func (r *htmlText) code(n *html.Node) {
	var b strings.Builder
	codeText(&b, n)
	if n.Data == "pre" {
		r.flush()
		r.writeCode(b.String(), false)
		return
	}
	if b.Len() == 0 {
		return
	}
	if !r.inlineCode {
		r.flush()
		r.inlineCode = true
	}
	r.inline.WriteString(b.String())
}

func (r *htmlText) writeCode(s string, inline bool) {
	longest, run := 0, 0
	for _, c := range s {
		if c == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	if inline {
		s = strings.ReplaceAll(s, "\n", " ")
		delim := strings.Repeat("`", longest+1)
		if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || (strings.HasPrefix(s, " ") && strings.HasSuffix(s, " ") && strings.TrimSpace(s) != "") {
			s = " " + s + " "
		}
		r.write(delim + s + delim)
		return
	}
	fence := strings.Repeat("`", max(3, longest+1))
	r.separator = "\n"
	r.write(fence)
	for line := range strings.SplitSeq(strings.TrimSuffix(s, "\n"), "\n") {
		if r.Len() > maxSource {
			return
		}
		r.separator = "\n"
		r.write(line)
	}
	r.separator = "\n"
	r.write(fence)
	r.separator = "\n"
}

// An HTML link can wrap an entire card. Markdown link labels must stay inline.
func (r *htmlText) linkLabel(n *html.Node) (card bool) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			r.text(c.Data)
			continue
		}
		if c.Type != html.ElementNode || hidden(c) {
			continue
		}
		switch c.Data {
		case "img":
			r.text(attr(c, "alt"))
		case "code":
			r.code(c)
		case "div", "p", "section", "article", "header", "h1", "h2", "h3", "h4", "h5", "h6", "li", "br", "pre", "figure", "figcaption", "td", "th",
			"address", "details", "summary", "blockquote", "ul", "ol", "dl", "dd", "dt", "tr", "table", "caption", "hr", "hgroup":
			card = true
			r.flush()
			r.separator = " "
			r.linkLabel(c)
			r.flush()
			r.separator = " "
		default:
			card = r.linkLabel(c) || card
		}
	}
	return card
}

func listNumber(n *html.Node, key string, fallback int) int {
	value, err := strconv.ParseInt(strings.TrimSpace(attr(n, key)), 10, 32)
	if err != nil {
		return fallback
	}
	return int(value)
}

// Markdown ignores all ordinals except the first. For gaps and reversed lists,
// use bullets with literal numbers so renderers cannot silently renumber them.
func listMarkers(n *html.Node, delimiter string) []string {
	start, step := 1, 1
	for _, a := range n.Attr {
		if a.Key == "reversed" {
			start, step = 0, -1
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && c.Data == "li" {
					start++
				}
			}
			break
		}
	}
	item := listNumber(n, "start", start)
	literal := step < 0
	var markers []string
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "li" {
			continue
		}
		value := listNumber(c, "value", item)
		if (len(markers) > 0 && value != item) || value < 0 || value > 999999999 || hidden(c) {
			literal = true
		}
		markers = append(markers, strconv.Itoa(value))
		item = value + step
	}
	for i, number := range markers {
		if literal {
			markers[i] = "- " + number + `\.`
		} else {
			markers[i] = number + delimiter
		}
	}
	return markers
}

func (r *htmlText) node(n *html.Node, inContent bool, marker string) {
	if r.Len() > maxSource {
		return
	}
	switch n.Type {
	case html.TextNode:
		r.text(n.Data)
		return
	case html.ElementNode:
		if hidden(n) || n.Data == "head" || (n.Data == "header" && !inContent) {
			return
		}
		inContent = inContent || n.Data == "main" || n.Data == "article" || attr(n, "role") == "main"
	case html.DocumentNode:
		// Walk the entire body when no main landmark was available.
	default:
		return
	}
	indent, heading := r.indent, r.heading
	block := false
	switch n.Data {
	case "p", "div", "section", "article", "header", "blockquote", "ul", "ol", "dl", "dd", "dt", "tr", "table", "hr", "br",
		"figure", "figcaption", "address", "details", "summary", "caption", "hgroup":
		r.flush()
		block = true
		if n.Data == "p" && !r.afterMarker {
			r.separator = "\n\n"
		} else if r.separator != "\n\n" {
			r.separator = "\n"
		}
	case "h1", "h2", "h3", "h4", "h5", "h6":
		r.flush()
		block, r.heading = true, true
		r.separator = "\n"
		r.write(strings.Repeat("#", int(n.Data[1]-'0')))
		r.separator = " "
	case "li":
		r.flush()
		block = true
		if r.separator != "\n\n" {
			r.separator = "\n"
		}
		if marker == "" {
			marker = "-"
		}
		r.write(marker)
		r.afterMarker = true
		bullet, _, _ := strings.Cut(marker, " ")
		r.indent += strings.Repeat(" ", len(bullet)+1)
	case "td", "th":
		r.flush()
		if !strings.HasSuffix(r.separator, "\n") {
			r.write(" | ")
		}
	case "pre", "code":
		r.code(n)
		return
	case "a":
		if u := resolveLink(r.base, attr(n, "href")); u != nil {
			r.flush()
			var label htmlText
			card := label.linkLabel(n)
			label.flush()
			if card {
				r.separator = "\n"
			} else if label.leadingSpace && r.separator == "" {
				r.separator = " "
			}
			r.write("[" + label.String() + "](" + linkDestination(u) + ")")
			if card {
				r.separator = "\n"
			} else {
				r.separator = label.separator
			}
			return
		}
	case "img":
		r.text(attr(n, "alt"))
	}
	var markers []string
	var delimiter string
	if n.Data == "ol" {
		// Blank lines alone do not restart a Markdown list. Alternate the
		// delimiter only when no visible content separated the lists.
		delimiter = "."
		if r.lastOrdered == "." {
			delimiter = ")"
		}
		markers = listMarkers(n, delimiter)
		// Only a list starting at 1 can interrupt a CommonMark paragraph.
		if len(markers) > 0 && markers[0] != "1." {
			r.separator = "\n\n"
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		var childMarker string
		if len(markers) > 0 && c.Type == html.ElementNode && c.Data == "li" {
			childMarker, markers = markers[0], markers[1:]
		}
		r.node(c, inContent, childMarker)
	}
	if block {
		r.flush()
	}
	r.heading = heading
	if n.Data == "ol" || n.Data == "ul" {
		r.lastOrdered = delimiter
	}
	if n.Data == "li" {
		r.indent = indent
		r.afterMarker = false
	}
	if block {
		switch {
		case n.Data == "ul" || n.Data == "ol" || (n.Data == "p" && indent == ""):
			r.separator = "\n\n"
		case n.Data == "li" || r.separator != "\n\n":
			r.separator = "\n"
		}
	}
}

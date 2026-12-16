package webfetch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Use the TLS fixture's transport only in this instance. No daemon, persistent
// configuration, credentials, or changes to the process-wide transport.
func fixture(t *testing.T, handler http.HandlerFunc) (*webfetch, string) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	wf := New().(*webfetch)
	wf.client.Transport = srv.Client().Transport
	wf.allowPrivateAddr = true
	return wf, srv.URL
}

func TestWebFetchRegistrySmoke(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/docs/index", http.StatusFound)
		case "/docs/index":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<title>Read &amp; learn</title><main><p>A🌍é</p><a href="next">More</a></main>`)
		case "/paper":
			w.Header().Set("Content-Type", "application/pdf")
			fmt.Fprint(w, "%PDF-1.7")
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	})
	reg := registry.New()
	require.NoError(t, reg.Register(wf))
	integration, ok := reg.Get("web")
	require.True(t, ok)
	require.NoError(t, integration.Configure(t.Context(), nil))
	tools := integration.Tools()
	require.Len(t, tools, 1)
	tool := tools[0]
	require.Equal(t, mcp.ToolName("web_fetch"), tool.Name)
	assert.Equal(t, []string{"url"}, tool.Required)
	assert.Contains(t, tool.Parameters, "start_index")
	assert.Contains(t, tool.Parameters, "max_length")
	t.Logf("web: discovered %s, TLS fixture %s", tool.Name, origin)
	call := func(args map[string]any) *mcp.ToolResult {
		res, err := integration.Execute(t.Context(), tool.Name, args)
		require.NoError(t, err)
		t.Log(res.Data)
		return res
	}
	first := call(map[string]any{"url": origin, "max_length": 3})
	require.False(t, first.IsError)
	assert.Contains(t, first.Data, "Source: "+origin+"/docs/index\nFetched: ")
	assert.Contains(t, first.Data, "Title: Read & learn")
	assert.Contains(t, first.Data, "\n\nA🌍é\n\n[truncated")
	assert.Contains(t, first.Data, "start_index=3")
	second := call(map[string]any{"url": origin, "start_index": 3})
	require.False(t, second.IsError)
	assert.NotContains(t, second.Data, "A🌍é")
	assert.Contains(t, second.Data, "[More]("+origin+"/docs/next)")
	assert.NotContains(t, second.Data, "[truncated")
	pdf := call(map[string]any{"url": origin + "/paper"})
	require.True(t, pdf.IsError)
	assert.Contains(t, pdf.Data, "document_read")
}

func TestFetchReadableHTML(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><head><base href="/guide/"><title>  Go
		 docs </title><meta name="description" content="Tips &amp; tricks">
		<script>`, strings.Repeat("noise", 10000), `</script></head><body>
		<div>noise</div><main><article><header><h1>Read &amp; learn</h1></header>
		<div>One</div><div>Two</div><nav>noise</nav><aside>noise</aside>
		<p hidden>noise</p><span aria-hidden="true">noise</span><template>noise</template>
		<p style="display: none">noise</p><span style="visibility:hidden">noise</span>
		<p>Use <code>x &lt; y</code> or <a href="api?a=1&amp;b=2">the <span>API</span></a>.</p>
		<ul><li>red<li>blue</ul><pre><code>if a &lt; b {
    run()
}</code></pre><table><tr><th>Key<th>Value<tr><td>id<td>123</table>
		<a href="javascript:noise()">label</a><img alt="diagram" src="/image.png">
		<footer>noise</footer></article></main></body></html>`)
	})
	res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Data)
	for _, want := range []string{
		"Content-Type: text/html", "Title: Go docs", "Description: Tips & tricks",
		"# Read & learn", "One\nTwo", "Use `x < y` or [the API](" + origin + "/guide/api?a=1&b=2).",
		"- red\n- blue", "```\nif a < b {\n    run()\n}\n```", "Key | Value", "id | 123", "label", "diagram",
	} {
		assert.Contains(t, res.Data, want)
	}
	assert.NotContains(t, res.Data, "noise")
	assert.NotContains(t, res.Data, "[truncated")
}

func TestFetchTextFormats(t *testing.T) {
	for _, tc := range []struct{ name, media, body, want string }{
		{"plain", "text/plain", "  a < b > c &amp; d", "  a < b > c &amp; d"},
		{"markdown", "text/markdown; charset=utf-8", "# Header\n\n    <code>", "# Header\n\n    <code>"},
		{"json", "application/json", `{"n":9007199254740993,"tag":"<id>"}`, `{"n":9007199254740993,"tag":"<id>"}`},
		{"json suffix", "application/problem+json", `{"arg":"<id>"}`, `{"arg":"<id>"}`},
		{"html charset", "text/html; charset=iso-8859-1", "<p>caf\xe9</p>", "café"},
		{"meta charset", "text/html", "<meta charset=windows-1252><p>caf\xe9 \x80</p>", "café €"},
		{"meta http equiv", "text/html", "<meta content='text/html; charset=iso-8859-1' http-equiv='Content-Type'/><p>caf\xe9", "café"},
		{"header wins", "text/html; charset=utf-8", "<meta charset=windows-1252><p>café", "café"},
		{"UTF-16LE BOM wins", "text/html; charset=utf-8", "\xff\xfe<\x00p\x00>\x00\xe9\x00", "é"},
		{"UTF-16BE BOM wins", "text/html; charset=windows-1252", "\xfe\xff\x00<\x00p\x00>\x00\xe9", "é"},
		{"BOM wins", "text/html", "\ufeff<meta charset=windows-1252><p>café", "café"},
		{"BOM overrides HTTP charset", "text/html; charset=windows-1252", "\ufeff<p>café 🌍", "café 🌍"},
		{"query delimiters", "text/html", `<a href="https://example.org/?q=&lt;a&gt;&amp;t=%3C">label</a>`, `[label](https://example.org/?q=%3Ca%3E&t=%3C)`},
		{"query entities", "text/html", `<a href="https://example.org/?q=&amp;copy;&amp;t=&amp;#42;">label</a>`, `[label](https://example.org/?q=\&copy;&t=\&#42;)`},
		{"closing parenthesis", "text/html", `<a href="https://example.org/a)b">label</a>`, `[label](https://example.org/a\)b)`},
		{"opening parenthesis", "text/html", `<a href="https://example.org/?q=(a&amp;x=%29">label</a>`, `[label](https://example.org/?q=\(a&x=%29)`},
		{"invalid meta ignored", "text/html", "<meta charset=unknown><p>café", "café"},
		{"ASCII-compatible meta", "text/html", "<meta charset=utf-16><p>café", "café"},
		{"late UTF-8", "text/html", "<!--" + strings.Repeat("x", 1100) + "--><p>🌍", "🌍"},
		{"backface visible", "text/html", `<main style="backface-visibility: hidden; --display:none">Visible</main>outside`, "Visible"},
		{"style values", "text/html", `<p style="display:nonetheless">Visible</p><span style="color:red; Visibility: Hidden !important">noise</span>`, "Visible"},
		{"figure captions", "text/html", `<figure><img alt="Diagram"><figcaption>First</figcaption></figure><figure>Second</figure>`, "Diagram\nFirst\nSecond"},
		{"disclosure", "text/html", `<details><summary>More</summary>Body</details><address>Contact</address>`, "More\nBody\nContact"},
		{"body fallback", "application/xhtml+xml", "<header>noise</header><p>alpha<br>beta", "alpha\nbeta"},
		{"article", "text/html", "before<article><h2> Steps </h2><!--pre--><ol><li>one<li>two</ol></article>after", "## Steps\n1. one\n2. two"},
		{"articles", "text/html", "<article>A</article><article>B</article>", "A\nB"},
		{"bang before link", "text/html", `!<a href="https://example.org/page">open</a>`, `\![open](https://example.org/page)`},
		{"literal markdown", "text/html", `<p>[example](https://example.org) *stars* _under_ &lt;b&gt;</p>`, `\[example\](https://example.org) \*stars\* \_under\_ \<b\>`},
		{"image alt", "text/html", `<img alt="[x] *literal*">`, `\[x\] \*literal\*`},
		{"ordinary punctuation", "text/html", `<p>1.2.3</p><p>-4</p><p>.env</p>`, "1.2.3\n\n-4\n\n.env"},
		{"split entities", "text/html", `<p>&amp;<b>co</b>py; &amp;#<i>42;</i></p>`, `\&copy; \&#42;`},
		{"literal entities", "text/html", `<p>Read &amp; learn &amp;copy; &amp;#42;</p>`, `Read & learn \&copy; \&#42;`},
		{"literal heading hashes", "text/html", `<h1>#</h1><h2>Topic <span>##</span></h2>`, "# \\#\n## Topic \\#\\#"},
		{"split number", "text/html", `<p><span>1</span>. item</p>`, `1\. item`},
		{"split digits", "text/html", `<p>1<b>2</b><i>3)</i> item</p>`, `123\) item`},
		{"not markers", "text/html", `<p>1<span>.25</span></p><p>v<span>2</span>. item</p><p>1 <span>. item</span></p>`, "1.25\n\nv2. item\n\n1 . item"},
		{"literal markers", "text/html", "<p># title</p><p>- item</p><p>1. item</p>", "\\# title\n\n\\- item\n\n1\\. item"},
		{"link boundary spaces", "text/html", `Hello<a href="https://example.org/"> world </a>again`, `Hello [world](https://example.org/) again`},
		{"nested link spaces", "text/html", `Hello <a href="https://example.org/"><span> </span>world<span> </span></a>again`, `Hello [world](https://example.org/) again`},
		{"tight link", "text/html", `(<a href="https://example.org/">world</a>)`, `([world](https://example.org/))`},
		{"card anchor", "text/html", `<a href="https://example.org/post"><h2>Post</h2><p>Read <span hidden>noise</span>more</p></a>`, `[Post Read more](https://example.org/post)`},
		{"inline code label", "text/html", "<a href='https://example.org/a'><code>a\nb</code></a>", "[`a b`](https://example.org/a)"},
		{"adjacent cards", "text/html", `<a href="https://example.org/a"><div><img alt="[a]"></div></a><a href="https://example.org/b"><h3>B</h3></a>`, "[\\[a\\]](https://example.org/a)\n[B](https://example.org/b)"},
		{"bare before ordered", "text/html", `Intro<ol start="3"><li>Third</li></ol>`, "Intro\n\n3. Third"},
		{"nested ordered start", "text/html", `<ul><li>Intro<ol><li value="3">Third</li></ol></li></ul>`, "- Intro\n\n  3. Third"},
		{"adjacent ordered lists", "text/html", `<ol><li>A</li></ol> <!--gap--><ol><li>B</li></ol><ol start="3"><li>C</li></ol>`, "1. A\n\n1) B\n\n3. C"},
		{"nested adjacent lists", "text/html", `<ul><li>X<ol><li>A</li></ol><ol start="4"><li>B</li></ol></li></ul>`, "- X\n  1. A\n\n  4) B"},
		{"ordered start", "text/html", `<ol start="7"><li>Continue</li><li>Finish</li></ol>`, "7. Continue\n8. Finish"},
		{"ordered value", "text/html", `<ol><li value="10">ten<li>eleven<li value="bad">twelve</ol>`, "10. ten\n11. eleven\n12. twelve"},
		{"reversed value", "text/html", `<ol reversed><li>three<li value="7">seven<li>six</ol>`, "- 3\\. three\n- 7\\. seven\n- 6\\. six"},
		{"skipped code gap", "text/html", "<code>a</code><!-- --><code>b</code><span></span><code>c</code><span hidden>x</span><b><code>d</code></b>", "`abcd`"},
		{"code gap in label", "text/html", `<a href="https://example.org/"><code>a</code><!-- --><code>b</code></a>`, "[`ab`](https://example.org/)"},
		{"adjacent code", "text/html", "<code>a</code><code>b</code> <code>c</code>", "`ab` `c`"},
		{"adjacent code ticks", "text/html", "<code>a`</code><code>`b</code>", "```a``b```"},
		{"zero start", "text/html", `<ol start="0"><li>Zero</li><li>One</li></ol>`, "0. Zero\n1. One"},
		{"invalid start", "text/html", `<ol start="bad"><li>First</li></ol>`, "1. First"},
		{"discontinuous list", "text/html", `<ol><li>A<li value="8">B<li>C</ol>`, "- 1\\. A\n- 8\\. B\n- 9\\. C"},
		{"paragraphs", "text/html", `<p>First</p><p>Second</p>`, "First\n\nSecond"},
		{"after list", "text/html", `<ul><li>Item</li></ul>Outside`, "- Item\n\nOutside"},
		{"around list", "text/html", `<p>Intro</p><ol start="7"><li>Item</li></ol><p>Outside</p>`, "Intro\n\n7. Item\n\nOutside"},
		{"paragraph list", "text/html", "<ul><li>\n<p>Item</p><p>Details</p></li><li><p>Next</p></li></ul>", "- Item\n\n  Details\n- Next"},
		{"nested paragraph list", "text/html", "<ol><li><p>A</p><ul><li><p>B</p></li></ul></li><li>C</li></ol>", "1. A\n   - B\n2. C"},
		{"fenced example", "text/html", "<pre><code>```go\nhello()\n```</code></pre>", "````\n```go\nhello()\n```\n````"},
		{"inline ticks", "text/html", "<code>a`b</code> and <code>`abc`</code>", "``a`b`` and `` `abc` ``"},
		{"tick spans", "text/html", "<code><span>`</span>`abc</code>", "``` ``abc ```"},
		{"list code", "text/html", "<ul><li><p>Example</p><pre>x\ny</pre></li></ul>", "- Example\n  ```\n  x\n  y\n  ```"},
		{"empty landmark", "text/html", "<main hidden>noise</main><main></main>Fallback", "Fallback"},
		{"sniff", "", "<!doctype html><body>hello &amp; hi", "hello & hi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wf, origin := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.media)
				fmt.Fprint(w, tc.body)
			})
			res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin})
			require.NoError(t, err)
			require.False(t, res.IsError, res.Data)
			_, body, ok := strings.Cut(res.Data, "\n\n")
			require.True(t, ok)
			assert.Equal(t, tc.want, body)
		})
	}
}

func TestFetchUnsupported(t *testing.T) {
	for _, tc := range []struct{ name, media, body, want string }{
		{"disguised PDF", "text/plain", "%PDF-1.5\nsecret", "document_read"},
		{"binary", "application/octet-stream", "secret", "document_read"},
		{"image", "image/png", "secret", "document_read"},
		{"binary in text", "text/markdown", "secret\x00\x01", "document_read"},
		{"mislabelled image", "text/plain", "GIF89asecret", "document_read"},
		{"BOM PDF", "text/markdown", "\ufeff%PDF-1.4\nsecret", "document_read"},
		{"invalid UTF-8", "text/plain", "secret\xff", "document_read"},
		{"invalid HTML bytes", "text/html", "<p>secret\xff", "document_read"},
		{"plain meta", "text/plain", "<meta charset=windows-1252>secret\xff", "document_read"},
		{"empty page", "text/html", "<script>secret</script>", "no readable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wf, origin := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.media)
				fmt.Fprint(w, tc.body)
			})
			res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin})
			require.NoError(t, err)
			require.True(t, res.IsError)
			assert.Contains(t, res.Data, tc.want)
			assert.NotContains(t, res.Data, "secret")
		})
	}
}

func TestFetchLimits(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "é", strings.Repeat("🌍", 300000))
	})
	res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin})
	require.NoError(t, err)
	require.False(t, res.IsError)
	assert.True(t, utf8.ValidString(res.Data))
	assert.Less(t, len(res.Data), 50*1024)
	assert.True(t, strings.Contains(res.Data, "start_index=10000"))
	end, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin, "start_index": 262143})
	require.NoError(t, err)
	require.False(t, end.IsError)
	assert.True(t, strings.Contains(end.Data, "🌍\n\n[truncated"))
	assert.True(t, strings.Contains(end.Data, "source limit"))
	assert.False(t, strings.Contains(end.Data, "start_index="))
}

func TestFetchBOMAtSourceLimit(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, "\ufeff", strings.Repeat("🌍", maxSource/4))
	})
	res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin, "max_length": 1})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Data)
	assert.Contains(t, res.Data, "\n\n🌍\n\n[truncated")
	assert.Contains(t, res.Data, "start_index=1")
	assert.Contains(t, res.Data, "source limit")
}

func TestFetchSourceURLBound(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("oversized URL reached the server")
			return
		}
		w.Header().Set("Location", "/"+strings.Repeat("x", maxURL))
		w.WriteHeader(http.StatusFound)
	})
	for _, target := range []string{origin, origin + "/" + strings.Repeat("x", maxURL)} {
		res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": target})
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.Contains(t, res.Data, "URL exceeds 4096 bytes")
	}
	long := strings.Repeat("🌍", 20_000)
	d := document{source: "https://example.org/#" + long, title: long, description: long, media: long, body: long, limited: true}
	page, err := d.page(0, maxBody)
	require.NoError(t, err)
	assert.Less(t, len(page), 50*1024)
	assert.True(t, utf8.ValidString(string(page)))
	assert.True(t, strings.Contains(string(page), "start_index=10000"))
	assert.True(t, strings.Contains(string(page), "1 MiB source limit"))
}

func TestFetchMetadataBound(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>", strings.Repeat("界", 40000), "</title><p>", strings.Repeat("x", maxBody), "</p>")
	})
	res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin})
	require.NoError(t, err)
	require.False(t, res.IsError)
	assert.True(t, utf8.ValidString(res.Data))
	assert.Less(t, len(res.Data), 50*1024)
	assert.True(t, strings.HasSuffix(res.Data, "…\n\n"+strings.Repeat("x", maxBody)))
}

func TestFetchValidation(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "abc") })
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"start_index", -1}, {"start_index", 9}, {"start_index", "bad"}, {"start_index", 1.5},
		{"max_length", -1}, {"max_length", 0}, {"max_length", "bad"}, {"max_length", maxBody + 1},
		{"max_length", 2.3}, {"timeout", "bad"},
	} {
		t.Run(fmt.Sprint(tc.key, tc.value), func(t *testing.T) {
			res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin, tc.key: tc.value})
			require.NoError(t, err)
			require.True(t, res.IsError)
			assert.Contains(t, res.Data, tc.key)
		})
	}
}

func TestRenderMarkdown_ToolsCovered(t *testing.T) {
	i := New()
	renderer, ok := i.(mcp.MarkdownIntegration)
	require.True(t, ok)
	for _, tool := range i.Tools() {
		data := "Source: https://example.org\nFetched: now\n\n# Title"
		md, rendered := renderer.RenderMarkdown(tool.Name, []byte(data))
		require.True(t, rendered)
		assert.Equal(t, mcp.Markdown(data), md)
	}
	_, rendered := renderer.RenderMarkdown("unknown", nil)
	assert.False(t, rendered)
}

// Simulate a transport that reports clean EOF when a deadline closes the stream.
type eofOnTimeout struct{}

func (eofOnTimeout) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return &http.Response{Request: req, StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestFetchDeadlineOverridesEOF(t *testing.T) {
	wf := New().(*webfetch)
	wf.client.Transport = eofOnTimeout{}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.org", nil)
	require.NoError(t, err)
	_, err = wf.fetch(req, 10*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestFetchTimeout(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin, "timeout": 1})
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Data, "timed out after 1s")
}

func TestFetchRedirectTarget(t *testing.T) {
	wf := New().(*webfetch)
	for _, target := range []string{"https://localhost/", "https://[::1]/", "http://example.org/", "https://user@example.org/"} {
		t.Run(target, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, target, nil)
			require.NoError(t, err)
			require.Error(t, wf.client.CheckRedirect(req, nil))
		})
	}
}

func TestFetchRedirectPolicyAndCancellation(t *testing.T) {
	wf, origin := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host, http.StatusFound)
	})
	res, err := wf.Execute(t.Context(), "web_fetch", map[string]any{"url": origin})
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Data, "only https://")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err = wf.Execute(ctx, "web_fetch", map[string]any{"url": origin})
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Data, "canceled")
}

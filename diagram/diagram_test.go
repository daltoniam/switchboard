package diagram

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRenderer struct {
	calls  int
	theme  Theme
	source string
	err    error
}

func (f *fakeRenderer) Render(_ context.Context, source string, theme Theme) (*Rendered, error) {
	f.calls++
	f.source = source
	f.theme = theme
	if f.err != nil {
		return nil, f.err
	}
	return &Rendered{PNG: []byte("png-bytes"), Width: 640, Height: 480}, nil
}

type fakeOpener struct {
	path    string
	command string
	calls   int
	err     error
}

func (f *fakeOpener) Open(_ context.Context, path, command string) error {
	f.calls++
	f.path = path
	f.command = command
	return f.err
}

type serviceFixture struct {
	svc      *Service
	store    *Store
	renderer *fakeRenderer
	opener   *fakeOpener
	settings *mcp.DiagramsConfig
	now      *time.Time
}

func newServiceFixture(t *testing.T, opts ...Option) *serviceFixture {
	t.Helper()
	f := &serviceFixture{
		store:    NewStore(t.TempDir()),
		renderer: &fakeRenderer{},
		opener:   &fakeOpener{},
		settings: &mcp.DiagramsConfig{},
	}
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	f.now = &now
	base := []Option{
		WithOpener(f.opener),
		WithAppearance(func(context.Context) Theme { return ThemeDark }),
		WithClock(func() time.Time { return *f.now }),
		WithBaseURL("http://127.0.0.1:3847/"),
	}
	f.svc = NewService(f.store, f.renderer, func() mcp.DiagramsConfig { return *f.settings }, append(base, opts...)...)
	return f
}

func TestService_DisplayOutputs(t *testing.T) {
	tests := []struct {
		name       string
		output     Output
		wantPNG    bool
		wantOpened bool
	}{
		{name: "default opens", output: "", wantOpened: true},
		{name: "open", output: OutputOpen, wantOpened: true},
		{name: "inline", output: OutputInline, wantPNG: true},
		{name: "url", output: OutputURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newServiceFixture(t)
			res, err := f.svc.Display(context.Background(), Request{Source: "  graph TD; A-->B  ", Title: " Flow ", Output: tt.output})
			require.NoError(t, err)

			assert.Equal(t, "graph TD; A-->B", f.renderer.source)
			assert.Equal(t, ThemeDark, f.renderer.theme, "auto follows host appearance")
			assert.Equal(t, "Flow", res.Record.Title)
			assert.Equal(t, 640, res.Record.Width)
			assert.Equal(t, "http://127.0.0.1:3847/diagrams/"+res.Record.ID+"/image.png", res.URL)
			if tt.wantPNG {
				assert.Equal(t, []byte("png-bytes"), res.PNG)
			} else {
				assert.Nil(t, res.PNG)
			}
			if tt.wantOpened {
				assert.Equal(t, 1, f.opener.calls)
				assert.Equal(t, res.Path, f.opener.path)
			} else {
				assert.Zero(t, f.opener.calls)
			}

			stored, err := f.store.Get(res.Record.ID)
			require.NoError(t, err)
			assert.Equal(t, res.Record, stored)
			data, err := os.ReadFile(res.Path)
			require.NoError(t, err)
			assert.Equal(t, []byte("png-bytes"), data)
		})
	}
}

func TestService_DisplayRejectsBadRequests(t *testing.T) {
	tests := []struct {
		name string
		req  Request
		opts []Option
	}{
		{name: "empty source", req: Request{Source: "  \n"}},
		{name: "oversized source", req: Request{Source: string(make([]byte, MaxSourceBytes+1))}},
		{name: "unknown output", req: Request{Source: "graph TD", Output: "email"}},
		{name: "unknown theme", req: Request{Source: "graph TD", Theme: "sepia"}},
		{name: "url without web UI", req: Request{Source: "graph TD", Output: OutputURL}, opts: []Option{WithBaseURL("")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newServiceFixture(t, tt.opts...)
			_, err := f.svc.Display(context.Background(), tt.req)
			var rerr *RequestError
			require.ErrorAs(t, err, &rerr)
			assert.True(t, IsUserError(err))
			assert.Zero(t, f.renderer.calls)
		})
	}
}

func TestService_DisplayReturnsValidationErrorWithoutSaving(t *testing.T) {
	f := newServiceFixture(t)
	f.renderer.err = &ValidationError{Message: "Parse error on line 2", Line: 2}

	_, err := f.svc.Display(context.Background(), Request{Source: "graph TD\nA-->", Output: OutputOpen})
	var verr *ValidationError
	require.ErrorAs(t, err, &verr)
	assert.Equal(t, 2, verr.Line)
	assert.Contains(t, err.Error(), "line 2")
	assert.True(t, IsUserError(err))
	assert.Zero(t, f.opener.calls)

	records, err := f.store.List()
	require.NoError(t, err)
	assert.Empty(t, records)
}

func TestService_ExplicitThemeSkipsDetection(t *testing.T) {
	f := newServiceFixture(t, WithAppearance(func(context.Context) Theme {
		t.Fatal("appearance must not be probed for an explicit theme")
		return ThemeDark
	}))
	_, err := f.svc.Display(context.Background(), Request{Source: "graph TD", Theme: ThemeLight, Output: OutputInline})
	require.NoError(t, err)
	assert.Equal(t, ThemeLight, f.renderer.theme)
}

func TestService_OpenUsesConfiguredCommand(t *testing.T) {
	f := newServiceFixture(t)
	f.settings.OpenCommand = "eog --fullscreen"

	res, err := f.svc.Display(context.Background(), Request{Source: "graph TD", Output: OutputOpen})
	require.NoError(t, err)
	assert.Equal(t, "eog --fullscreen", f.opener.command)

	require.NoError(t, f.svc.Open(context.Background(), res.Record.ID))
	assert.Equal(t, 2, f.opener.calls)
	assert.ErrorIs(t, f.svc.Open(context.Background(), "../../etc/passwd"), ErrNotFound)
}

func TestService_OpenFailureStillKeepsDiagram(t *testing.T) {
	f := newServiceFixture(t)
	f.opener.err = errors.New("no display")

	_, err := f.svc.Display(context.Background(), Request{Source: "graph TD", Output: OutputOpen})
	require.Error(t, err)
	assert.False(t, IsUserError(err))
	assert.Contains(t, err.Error(), "no display")

	records, err := f.store.List()
	require.NoError(t, err)
	assert.Len(t, records, 1)
}

func TestService_PruneHonoursRetention(t *testing.T) {
	f := newServiceFixture(t)
	ctx := context.Background()

	start := *f.now
	old, err := f.svc.Display(ctx, Request{Source: "graph TD", Output: OutputInline})
	require.NoError(t, err)

	*f.now = start.Add(20 * 24 * time.Hour)
	recent, err := f.svc.Display(ctx, Request{Source: "graph LR", Output: OutputInline})
	require.NoError(t, err)

	*f.now = start.Add(31 * 24 * time.Hour)
	f.settings.KeepForever = true
	removed, err := f.svc.Prune()
	require.NoError(t, err)
	assert.Zero(t, removed, "keep forever never prunes")

	f.settings.KeepForever = false
	removed, err = f.svc.Prune()
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "default 30 day retention removes the 31 day old diagram")
	_, err = f.store.Get(old.Record.ID)
	assert.ErrorIs(t, err, ErrNotFound)

	f.settings.RetentionDays = 7
	removed, err = f.svc.Prune()
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	_, err = f.store.Get(recent.Record.ID)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestStore_ListNewestFirstAndDelete(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "nested"))
	records, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, records, "missing directory lists as empty")

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ids []string
	for i := range 3 {
		id, err := NewID()
		require.NoError(t, err)
		ids = append(ids, id)
		_, err = store.Save(Record{ID: id, Source: "graph TD", CreatedAt: base.Add(time.Duration(i) * time.Hour)}, []byte("png"))
		require.NoError(t, err)
	}
	require.NoError(t, os.WriteFile(filepath.Join(store.Dir(), "not-a-diagram.json"), []byte("{}"), 0o600))

	records, err = store.List()
	require.NoError(t, err)
	require.Len(t, records, 3)
	assert.Equal(t, []string{ids[2], ids[1], ids[0]}, []string{records[0].ID, records[1].ID, records[2].ID})

	require.NoError(t, store.Delete(ids[1]))
	assert.ErrorIs(t, store.Delete(ids[1]), ErrNotFound)
	_, err = store.PNGPath(ids[1])
	assert.ErrorIs(t, err, ErrNotFound)
	path, err := store.PNGPath(ids[0])
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(store.Dir(), ids[0]+".png"), path)
}

func TestStore_RejectsUnsafeIDs(t *testing.T) {
	store := NewStore(t.TempDir())
	for _, id := range []string{"", "..", "../x", "abc", "0190b3c2-0000-7000-8000-00000000000G"} {
		_, err := store.Save(Record{ID: id}, nil)
		assert.Error(t, err, id)
		_, err = store.Get(id)
		assert.ErrorIs(t, err, ErrNotFound, id)
		assert.ErrorIs(t, store.Delete(id), ErrNotFound, id)
	}
}

func TestParseOutputAndTheme(t *testing.T) {
	out, err := ParseOutput("")
	require.NoError(t, err)
	assert.Equal(t, OutputOpen, out)
	theme, err := ParseTheme("")
	require.NoError(t, err)
	assert.Equal(t, ThemeAuto, theme)
	_, err = ParseOutput("INLINE")
	assert.Error(t, err)
}

func TestDetectAppearance(t *testing.T) {
	type reply struct {
		out string
		err error
	}
	tests := []struct {
		name    string
		goos    string
		replies map[string]reply
		env     string
		want    Theme
	}{
		{name: "mac dark", goos: "darwin", replies: map[string]reply{"defaults": {out: "Dark\n"}}, want: ThemeDark},
		{name: "mac light", goos: "darwin", replies: map[string]reply{"defaults": {err: errors.New("does not exist")}}, want: ThemeLight},
		{name: "windows dark", goos: "windows", replies: map[string]reply{"reg": {out: "\r\nHKEY_CURRENT_USER\\...\r\n    AppsUseLightTheme    REG_DWORD    0x0\r\n"}}, want: ThemeDark},
		{name: "windows light", goos: "windows", replies: map[string]reply{"reg": {out: "    AppsUseLightTheme    REG_DWORD    0x1\r\n"}}, want: ThemeLight},
		{name: "portal dark", goos: "linux", replies: map[string]reply{"dbus-send": {out: "   variant       variant          uint32 1\n"}}, want: ThemeDark},
		{name: "portal light wins over gtk theme", goos: "linux", replies: map[string]reply{"dbus-send": {out: "variant variant uint32 2"}, "gsettings": {out: "'Adwaita-dark'"}}, want: ThemeLight},
		{name: "gsettings prefer-dark", goos: "linux", replies: map[string]reply{"dbus-send": {err: errors.New("no bus")}, "gsettings": {out: "'prefer-dark'\n"}}, want: ThemeDark},
		{name: "gtk theme env", goos: "freebsd", replies: map[string]reply{}, env: "Adwaita:dark", want: ThemeDark},
		{name: "nothing known", goos: "linux", replies: map[string]reply{}, want: ThemeLight},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := func(_ context.Context, name string, _ ...string) (string, error) {
				r, ok := tt.replies[name]
				if !ok {
					return "", errors.New("not found")
				}
				return r.out, r.err
			}
			getenv := func(key string) string {
				if key == "GTK_THEME" {
					return tt.env
				}
				return ""
			}
			assert.Equal(t, tt.want, detectAppearance(context.Background(), tt.goos, run, getenv))
		})
	}
}

func TestOpenCommand(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		override string
		wantName string
		wantArgs []string
	}{
		{name: "linux default", goos: "linux", wantName: "xdg-open", wantArgs: []string{"/d/a b.png"}},
		{name: "mac default", goos: "darwin", wantName: "open", wantArgs: []string{"/d/a b.png"}},
		{name: "windows default", goos: "windows", wantName: "rundll32", wantArgs: []string{"url.dll,FileProtocolHandler", "/d/a b.png"}},
		{name: "override appends path", goos: "darwin", override: `open -a "Preview"`, wantName: "open", wantArgs: []string{"-a", "Preview", "/d/a b.png"}},
		{name: "override placeholder", goos: "linux", override: `'/opt/My Viewer/view' --file={file} --title x`, wantName: "/opt/My Viewer/view", wantArgs: []string{"--file=/d/a b.png", "--title", "x"}},
		{name: "blank override uses default", goos: "linux", override: "   ", wantName: "xdg-open", wantArgs: []string{"/d/a b.png"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, args, err := OpenCommand(tt.goos, "/d/a b.png", tt.override)
			require.NoError(t, err)
			assert.Equal(t, tt.wantName, name)
			assert.Equal(t, tt.wantArgs, args)
		})
	}
}

func TestSplitCommand(t *testing.T) {
	words, err := SplitCommand(`a\ b "c d" 'e\f' g""`)
	require.NoError(t, err)
	assert.Equal(t, []string{"a b", "c d", `e\f`, "g"}, words)

	for _, bad := range []string{`"open`, `x\`, ``} {
		_, err := SplitCommand(bad)
		assert.Error(t, err, bad)
	}
}

func TestSystemOpener_StartsCommand(t *testing.T) {
	var gotName string
	var gotArgs []string
	o := &SystemOpener{goos: "linux", start: func(name string, args []string) error {
		gotName, gotArgs = name, args
		return nil
	}}
	require.NoError(t, o.Open(context.Background(), "/tmp/x.png", "feh -F"))
	assert.Equal(t, "feh", gotName)
	assert.Equal(t, []string{"-F", "/tmp/x.png"}, gotArgs)

	o.start = func(string, []string) error { return errors.New("not installed") }
	assert.ErrorContains(t, o.Open(context.Background(), "/tmp/x.png", ""), "xdg-open")
	o.start = func(string, []string) error {
		t.Error("malformed command must not reach the launcher")
		return nil
	}
	assert.ErrorContains(t, o.Open(context.Background(), "/tmp/x.png", `"unterminated`), "unterminated")
}

func TestDiagramsConfig_EffectiveRetentionDays(t *testing.T) {
	assert.Equal(t, mcp.DefaultDiagramRetentionDays, mcp.DiagramsConfig{}.EffectiveRetentionDays())
	assert.Equal(t, 7, mcp.DiagramsConfig{RetentionDays: 7}.EffectiveRetentionDays())
	assert.Equal(t, 0, mcp.DiagramsConfig{KeepForever: true, RetentionDays: 7}.EffectiveRetentionDays())
}

func TestOpenCommand_PreservesWindowsPaths(t *testing.T) {
	name, args, err := OpenCommand("windows", `C:\Pictures\one.png`, `"C:\Program Files\Viewer\viewer.exe" --profile "C:\User Files\settings" "{file}"`)
	require.NoError(t, err)
	assert.Equal(t, `C:\Program Files\Viewer\viewer.exe`, name)
	assert.Equal(t, []string{"--profile", `C:\User Files\settings`, `C:\Pictures\one.png`}, args)
}

func TestStore_DuplicatePreservesOriginal(t *testing.T) {
	store := NewStore(t.TempDir())
	id, err := NewID()
	require.NoError(t, err)
	path, err := store.Save(Record{ID: id, Title: "original"}, []byte("old"))
	require.NoError(t, err)
	_, err = store.Save(Record{ID: id, Title: "replacement"}, []byte("new"))
	require.Error(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "old", string(data))
	rec, err := store.Get(id)
	require.NoError(t, err)
	assert.Equal(t, "original", rec.Title)
}

func TestStore_PrunerIgnoresMismatchedMetadataID(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "diagrams"))
	id, err := NewID()
	require.NoError(t, err)
	_, err = store.Save(Record{ID: id}, []byte("png"))
	require.NoError(t, err)
	target := filepath.Join(dir, "neighbor.png")
	require.NoError(t, os.WriteFile(target, []byte("preserve"), 0600))
	data, err := json.Marshal(Record{ID: "../neighbor"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(store.metaPath(id), data, 0600))
	_, err = store.Get(id)
	assert.Error(t, err)
	count, err := store.PruneBefore(time.Now())
	require.NoError(t, err)
	assert.Zero(t, count)
	assert.FileExists(t, target)
}

func TestStore_ConcurrentDuplicateKeepsFilesTogether(t *testing.T) {
	dir := t.TempDir()
	id, err := NewID()
	require.NoError(t, err)
	start := make(chan struct{})
	outcomes := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			<-start
			_, err := NewStore(dir).Save(Record{ID: id, Title: name}, []byte(name))
			outcomes <- err
		}()
	}
	close(start)
	first, second := <-outcomes, <-outcomes
	if first == nil {
		require.ErrorIs(t, second, os.ErrExist)
	} else {
		require.ErrorIs(t, first, os.ErrExist)
		require.NoError(t, second)
	}
	store := NewStore(dir)
	rec, err := store.Get(id)
	require.NoError(t, err)
	data, err := os.ReadFile(store.pngPath(id))
	require.NoError(t, err)
	assert.Equal(t, rec.Title, string(data))
}

func TestOpenCommand_WindowsEscapedQuotes(t *testing.T) {
	_, args, err := OpenCommand("windows", `C:\one.png`, `viewer.exe --title "say \"hi\"" --json "{\"key\":1}" --dir "C:\User Files\\" {file}`)
	require.NoError(t, err)
	assert.Equal(t, []string{"--title", `say "hi"`, "--json", `{"key":1}`, "--dir", `C:\User Files\`, `C:\one.png`}, args)
}

func TestOpenCommand_QuotedUnixArgumentsPreserveLiteralBackslashes(t *testing.T) {
	_, args, err := OpenCommand("linux", "/tmp/one.png", `wine "C:\Program Files\Viewer\viewer.exe" "say \"hi\"" {file}`)
	require.NoError(t, err)
	assert.Equal(t, []string{`C:\Program Files\Viewer\viewer.exe`, `say "hi"`, "/tmp/one.png"}, args)
}

func TestStore_PrunerRejectsAnotherRecordsID(t *testing.T) {
	store := NewStore(t.TempDir())
	first, err := NewID()
	require.NoError(t, err)
	second, err := NewID()
	require.NoError(t, err)
	now := time.Now()
	_, err = store.Save(Record{ID: first}, []byte("first"))
	require.NoError(t, err)
	secondPath, err := store.Save(Record{ID: second, CreatedAt: now}, []byte("second"))
	require.NoError(t, err)
	metadata, err := json.Marshal(Record{ID: second})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(store.metaPath(first), metadata, 0600))
	_, err = store.Get(first)
	require.Error(t, err)
	count, err := store.PruneBefore(now)
	require.NoError(t, err)
	assert.Zero(t, count)
	assert.FileExists(t, secondPath)
}

func TestStore_PruneCanRetryFailedPNGRemoval(t *testing.T) {
	store := NewStore(t.TempDir())
	id, err := NewID()
	require.NoError(t, err)
	path, err := store.Save(Record{ID: id}, []byte("png"))
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0700))
	child := filepath.Join(path, "blocked")
	require.NoError(t, os.WriteFile(child, nil, 0600))
	count, err := store.PruneBefore(time.Now())
	require.Error(t, err)
	assert.Zero(t, count)
	_, err = store.Get(id)
	require.NoError(t, err)
	require.NoError(t, os.Remove(child))
	count, err = store.PruneBefore(time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	_, err = store.Get(id)
	assert.ErrorIs(t, err, ErrNotFound)
}

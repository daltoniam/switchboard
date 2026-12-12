package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/daltoniam/switchboard/project"
	"github.com/daltoniam/switchboard/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseDaemonArgs_VerboseAfterCommand(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    daemonOpts
		wantErr bool
	}{
		{name: "install verbose after command", args: []string{"install", "--verbose"}, want: daemonOpts{cmd: "install", port: 3847, verbose: true}},
		{name: "verbose before command", args: []string{"--verbose", "install"}, want: daemonOpts{cmd: "install", port: 3847, verbose: true}},
		{name: "custom port after command", args: []string{"start", "--port", "9999"}, want: daemonOpts{cmd: "start", port: 9999}},
		{name: "defaults", args: []string{"status"}, want: daemonOpts{cmd: "status", port: 3847}},
		{name: "missing command", args: []string{"--verbose"}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseDaemonArgs(test.args)
			if test.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestConfigureLogging_VerboseEnablesDebug(t *testing.T) {
	orig := slog.Default()
	t.Cleanup(func() { slog.SetDefault(orig) })

	configureLogging(false)
	assert.False(t, slog.Default().Handler().Enabled(context.Background(), slog.LevelDebug))
	assert.True(t, slog.Default().Handler().Enabled(context.Background(), slog.LevelInfo))

	configureLogging(true)
	assert.True(t, slog.Default().Handler().Enabled(context.Background(), slog.LevelDebug))
}

func TestBuildHTTPMux_ProductionRoutesUseStatelessMCP(t *testing.T) {
	mux := server.BuildHTTPMux(server.HTTPMuxConfig{
		MCP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Route", "mcp")
			w.WriteHeader(http.StatusOK)
		}),
		Project: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Route", "project")
			w.WriteHeader(http.StatusOK)
		}),
	})

	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Header().Get("X-Route") != "mcp" {
		t.Fatalf("GET /mcp: status=%d route=%q", rr.Code, rr.Header().Get("X-Route"))
	}

	req = httptest.NewRequest(http.MethodPost, "/mcp/acme", nil)
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Header().Get("X-Route") != "project" {
		t.Fatalf("GET /mcp/acme: status=%d route=%q", rr.Code, rr.Header().Get("X-Route"))
	}

	req = httptest.NewRequest(http.MethodPost, "/project-catalog/mcp", nil)
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("disabled catalog route: status=%d want 404", rr.Code)
	}
}

func TestProjectConfigRoot(t *testing.T) {
	tests := []struct {
		name string
		cfg  *mcp.IntegrationConfig
		want string
	}{
		{name: "missing integration", want: project.DefaultConfigDir()},
		{name: "empty override", cfg: &mcp.IntegrationConfig{Credentials: mcp.Credentials{"config_root": ""}}, want: project.DefaultConfigDir()},
		{name: "configured override", cfg: &mcp.IntegrationConfig{Credentials: mcp.Credentials{"config_root": "/tmp/custom-projects"}}, want: "/tmp/custom-projects"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, projectConfigRoot(test.cfg))
		})
	}
}

func TestLazyBrowserService_DoesNotStartUntilFirstSession(t *testing.T) {
	starts := 0
	svc := newLazyBrowserService(func(context.Context) (mcp.BrowserService, error) {
		starts++
		return &fakeBrowserService{}, nil
	})

	require.NoError(t, svc.Close())
	assert.Equal(t, 0, starts)
}

func TestLazyBrowserService_ReusesStartedService(t *testing.T) {
	starts := 0
	browser := &fakeBrowserService{}
	svc := newLazyBrowserService(func(context.Context) (mcp.BrowserService, error) {
		starts++
		return browser, nil
	})

	_, err := svc.NewSession(context.Background())
	require.NoError(t, err)
	_, err = svc.NewSession(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, starts)
	assert.Equal(t, 2, browser.sessions)
}

func TestLazyBrowserService_NewSessionAfterClose(t *testing.T) {
	svc := newLazyBrowserService(func(context.Context) (mcp.BrowserService, error) {
		return &fakeBrowserService{}, nil
	})

	require.NoError(t, svc.Close())
	_, err := svc.NewSession(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "browser service closed")
}

func TestLazyBrowserService_CloseForwardsToInner(t *testing.T) {
	inner := &fakeBrowserService{}
	svc := newLazyBrowserService(func(context.Context) (mcp.BrowserService, error) {
		return inner, nil
	})

	_, err := svc.NewSession(context.Background())
	require.NoError(t, err)

	require.NoError(t, svc.Close())
	assert.True(t, inner.closed)
}

func TestLazyBrowserService_DoubleCloseIsNoop(t *testing.T) {
	inner := &fakeBrowserService{}
	svc := newLazyBrowserService(func(context.Context) (mcp.BrowserService, error) {
		return inner, nil
	})

	_, err := svc.NewSession(context.Background())
	require.NoError(t, err)

	require.NoError(t, svc.Close())
	require.NoError(t, svc.Close())
	assert.Equal(t, 1, inner.closeCount)
}

func TestLazyBrowserService_FactoryRetryAfterTransientError(t *testing.T) {
	attempts := 0
	inner := &fakeBrowserService{}
	svc := newLazyBrowserService(func(context.Context) (mcp.BrowserService, error) {
		attempts++
		if attempts == 1 {
			return nil, fmt.Errorf("transient error")
		}
		return inner, nil
	})

	_, err := svc.NewSession(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "transient error")

	_, err = svc.NewSession(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, attempts)
}

func TestLazyBrowserService_ConcurrentInitOnce(t *testing.T) {
	var mu sync.Mutex
	starts := 0
	svc := newLazyBrowserService(func(context.Context) (mcp.BrowserService, error) {
		mu.Lock()
		starts++
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		return &fakeBrowserService{}, nil
	})

	var wg sync.WaitGroup
	errCh := make(chan error, 10)
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.NewSession(context.Background())
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		require.NoError(t, err)
	}
	assert.Equal(t, 1, starts)
}

type fakeBrowserService struct {
	mu         sync.Mutex
	sessions   int
	closed     bool
	closeCount int
}

func (s *fakeBrowserService) NewSession(context.Context) (mcp.BrowserSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions++
	return &fakeBrowserSession{}, nil
}

func (s *fakeBrowserService) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.closeCount++
	return nil
}

type fakeBrowserSession struct{}

func (s *fakeBrowserSession) AddCookies(context.Context, []mcp.BrowserCookie) error { return nil }
func (s *fakeBrowserSession) NewPage(context.Context) (mcp.BrowserPage, error)      { return nil, nil }
func (s *fakeBrowserSession) Close() error                                          { return nil }

func TestLocalBaseURL(t *testing.T) {
	tests := []struct {
		host string
		want string
	}{
		{host: "", want: "http://127.0.0.1:3847"},
		{host: "0.0.0.0", want: "http://127.0.0.1:3847"},
		{host: "::", want: "http://127.0.0.1:3847"},
		{host: "127.0.0.1", want: "http://127.0.0.1:3847"},
		{host: "::1", want: "http://[::1]:3847"},
		{host: "switchboard.local", want: "http://switchboard.local:3847"},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			assert.Equal(t, tt.want, localBaseURL(tt.host, 3847))
		})
	}
}

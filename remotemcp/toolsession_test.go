package remotemcp

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcp "github.com/daltoniam/switchboard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingLister struct {
	mcp.Integration
	calls  atomic.Int32
	err    error
	tools  []mcp.ToolDefinition
	closed atomic.Int32
	// release, when set, holds every ListTools call until it is closed.
	release chan struct{}
}

func (c *countingLister) ListTools(context.Context) ([]mcp.ToolDefinition, error) {
	c.calls.Add(1)
	if c.release != nil {
		<-c.release
	}
	return c.tools, c.err
}

func (c *countingLister) Close() error {
	c.closed.Add(1)
	return nil
}

func TestToolSession_SharesOneFetch(t *testing.T) {
	lister := &countingLister{tools: []mcp.ToolDefinition{{Name: "x_search"}}, release: make(chan struct{})}
	s := NewToolSession(lister, "https://example.test", nil)
	var wg sync.WaitGroup
	var waiting sync.WaitGroup
	for range 8 {
		wg.Add(1)
		waiting.Add(1)
		go func() {
			defer wg.Done()
			// Every caller has joined the fetch, which is still held open.
			assert.NotNil(t, s.StartFetch())
			waiting.Done()
			assert.NoError(t, s.Await(context.Background()))
		}()
	}
	waiting.Wait()
	close(lister.release)
	wg.Wait()
	assert.Equal(t, int32(1), lister.calls.Load())
	assert.True(t, s.Lists("x_search"))
	assert.False(t, s.Lists("x_other"))
}

func TestToolSession_FailedFetchWaitsBeforeRetry(t *testing.T) {
	lister := &countingLister{err: errors.New("boom")}
	s := NewToolSession(lister, "https://example.test", nil)
	require.ErrorContains(t, s.Await(context.Background()), "boom")
	require.ErrorContains(t, s.Await(context.Background()), "boom")
	assert.Equal(t, int32(1), lister.calls.Load(), "a failure is not retried within toolRetryAfter")

	s.ResetTools()
	lister.err = nil
	require.NoError(t, s.Await(context.Background()))
	assert.Equal(t, int32(2), lister.calls.Load(), "a reset login fetches again")
}

func TestToolSession_LateListCallsOnListed(t *testing.T) {
	listed := make(chan struct{})
	lister := &countingLister{}
	s := NewToolSession(lister, "https://example.test", func() { close(listed) })
	assert.Empty(t, s.ToolsOrMarkMissing())
	require.NoError(t, s.Await(context.Background()))
	select {
	case <-listed:
	case <-time.After(5 * time.Second):
		t.Fatal("onListed was not called for a list that arrived late")
	}
}

func TestToolSession_End(t *testing.T) {
	var nilSession *ToolSession
	require.NoError(t, nilSession.End())

	lister := &countingLister{}
	s := NewToolSession(lister, "https://example.test", nil)
	require.NoError(t, s.End())
	assert.True(t, s.Ended())
	assert.Equal(t, int32(1), lister.closed.Load())
	assert.Nil(t, s.StartFetch(), "an ended session starts no fetch")
}

func TestToolSession_ClientWithoutListingFailsClearly(t *testing.T) {
	s := NewToolSession(struct{ mcp.Integration }{}, "https://example.test", nil)
	require.ErrorContains(t, s.Await(context.Background()), "cannot list tools")
	assert.Nil(t, s.StartFetch(), "the failure is recorded, so no fetch stays marked as running")
}

func TestToolSession_ResetInvalidatesScheduledFetch(t *testing.T) {
	lister := &countingLister{tools: []mcp.ToolDefinition{{Name: "x_old"}}, release: make(chan struct{})}
	s := NewToolSession(lister, "https://example.test", nil)
	first := s.StartFetch()
	require.NotNil(t, first)
	s.ResetTools()
	close(lister.release)
	<-first
	_, known := s.Cached()
	assert.False(t, known, "a fetch scheduled before the reset does not store its list")
}

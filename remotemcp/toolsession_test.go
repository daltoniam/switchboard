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
}

func (c *countingLister) ListTools(context.Context) ([]mcp.ToolDefinition, error) {
	c.calls.Add(1)
	return c.tools, c.err
}

func (c *countingLister) Close() error {
	c.closed.Add(1)
	return nil
}

func TestToolSession_SharesOneFetch(t *testing.T) {
	lister := &countingLister{tools: []mcp.ToolDefinition{{Name: "x_search"}}}
	s := NewToolSession(lister, "https://example.test", nil)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, s.Await(context.Background()))
		}()
	}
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

package glpi

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCallDeadlineIncludesSessionLockWait(t *testing.T) {
	adapter, _, _ := fixture(t, nil, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, computerFixture) })
	adapter.mu.Lock()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		result, err := adapter.Execute(ctx, "glpi_get_computer", map[string]any{"computer_id": 3})
		done <- err == nil && result != nil && result.IsError
	}()
	var ok bool
	select {
	case ok = <-done:
	case <-time.After(5 * time.Second):
		select {
		case ok = <-done:
		default:
			adapter.mu.Unlock()
			<-done
			t.Fatal("tool call exceeded its deadline while waiting for session lock")
		}
	}
	adapter.mu.Unlock()
	require.True(t, ok)
}

package glpi

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReleasedSessionContextShape(t *testing.T) {
	adapter, _, _ := fixture(t, map[string]string{
		"getActiveProfile":  `{"active_profile":{"id":9,"interface":"central","computer":1,"ticket":0,"entities":{"7":{"id":7,"name":"Approved entity","is_recursive":0}}}}`,
		"getActiveEntities": `{"active_entity":{"id":7,"active_entity_recursive":0,"active_entities":[{"id":7}]}}`,
	}, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, computerFixture) })
	result := execute(t, adapter, "glpi_get_computer", map[string]any{"computer_id": 3})
	require.False(t, result.IsError, result.Data)
}

package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
)

// A refused owned-data restore answers 409 with a code that says why and
// what to do, not the generic extension_conflict. The errors
// arrive wrapped.
func TestRestoreRefusalsHaveSpecificCodes(t *testing.T) {
	for _, test := range []struct {
		err     error
		code    string
		message string
	}{
		{extensions.ErrUserDataHandoffPending, "user_data_handoff_pending", "Retry the restore once the import has finished"},
		{extensions.ErrUserDataHandoffStopped, "user_data_handoff_stopped", "user-data handoff stopped"},
		{extensions.ErrExtensionMigrating, "extension_migrating", "running its migrations"},
		{extensions.ErrChangedDuringRestore, "extension_changed_during_restore", "Nothing was restored"},
		{extensions.ErrConflict, "extension_conflict", "conflicts with this operation"},
	} {
		got := extensionAPIError(fmt.Errorf("restore: %w", test.err))
		if got.Status != http.StatusConflict || got.Code != test.code || !strings.Contains(got.Message, test.message) {
			t.Errorf("%v: %#v", test.err, got)
		}
	}
}

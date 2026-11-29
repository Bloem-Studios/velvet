package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
)

// A lifecycle action refused while an update owns
// the plugin is 409 extension_update_in_progress, and a failed update says the
// plugin is disabled at the new version with a retry, never that the previous
// version still runs.
func TestUpdateErrorsSayWhatHappened(t *testing.T) {
	inProgress := extensionAPIError(fmt.Errorf("disable: %w", extensions.ErrUpdateInProgress))
	if inProgress.Status != http.StatusConflict || inProgress.Code != "extension_update_in_progress" {
		t.Fatalf("update in progress = %#v", inProgress)
	}
	failed := extensionAPIError(fmt.Errorf("%w: %w", extensions.ErrUpdateFailed, errors.New("migration failed")))
	if failed.Status != http.StatusConflict || failed.Code != "extension_update_failed" ||
		!strings.Contains(failed.Message, "disabled at the new version") || !strings.Contains(failed.Message, "retry") ||
		strings.Contains(failed.Message, "still running") {
		t.Fatalf("update failed = %#v", failed)
	}
}

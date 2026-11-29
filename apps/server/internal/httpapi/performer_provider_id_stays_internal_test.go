package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A decision a provider ID's own profile refused, in whole or for some IDs, answers 409
// performer_provider_id_stays naming the IDs that stayed and those moved.
func TestAProviderIDThatStaysAnswersWhichStayed(t *testing.T) {
	for _, example := range []struct {
		name    string
		err     error
		moved   int
		message string
	}{
		{name: "refused", err: &storage.PerformerProviderIDsStayError{
			Stayed: []storage.PerformerProposalProviderID{{Namespace: "theporndb", ExternalID: "t-1"}}},
			message: "stay with the record whose profile they match: theporndb:t-1. Nothing was changed."},
		{name: "others moved", err: fmt.Errorf("decide: %w", &storage.PerformerProviderIDsStayError{
			Stayed: []storage.PerformerProposalProviderID{{Namespace: "theporndb", ExternalID: "t-1"}},
			Moved:  []storage.PerformerProposalProviderID{{Namespace: "fansdb", ExternalID: "f-1"}}}), moved: 1,
			message: "The card's other provider IDs were moved."},
	} {
		t.Run(example.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			(&Handler{}).writeCatalogEntityError(recorder, httptest.NewRequest(http.MethodPost, "/", nil), example.err)
			var answer struct {
				Error struct {
					Code, Message string
					Details       struct {
						Stayed []struct{ Namespace, ExternalID string } `json:"stayedProviderIds"`
						Moved  []struct{ Namespace, ExternalID string } `json:"movedProviderIds"`
					}
				}
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != http.StatusConflict || answer.Error.Code != "performer_provider_id_stays" ||
				!strings.Contains(answer.Error.Message, example.message) || len(answer.Error.Details.Stayed) != 1 ||
				answer.Error.Details.Stayed[0].ExternalID != "t-1" || len(answer.Error.Details.Moved) != example.moved {
				t.Fatalf("status %d, body %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

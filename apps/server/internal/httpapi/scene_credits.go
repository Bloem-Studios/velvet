package httpapi

import (
	"context"
	"log/slog"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type sceneCreditResponse struct {
	Role        string `json:"role"`
	Name        string `json:"name"`
	Character   string `json:"character,omitempty"`
	PerformerID string `json:"performerId,omitempty"`
}

// sceneCreditStore resolves a scene's cast and crew credits.
type sceneCreditStore interface {
	SceneCredits(context.Context, string) ([]storage.SceneCredit, error)
}

// sceneCredits is the scene's credits, or none when they cannot be read; a
// failure never fails the scene read.
func (handler *Handler) sceneCredits(ctx context.Context, sceneID string) []sceneCreditResponse {
	store, ok := handler.canonicalScenes.(sceneCreditStore)
	if !ok {
		return nil
	}
	credits, err := store.SceneCredits(ctx, sceneID)
	if err != nil {
		slog.WarnContext(ctx, "scene credits unavailable", "scene_id", sceneID, "error", err)
		return nil
	}
	result := make([]sceneCreditResponse, 0, len(credits))
	for _, credit := range credits {
		result = append(result, sceneCreditResponse{Role: credit.Role, Name: credit.Name, Character: credit.Character,
			PerformerID: credit.PerformerID})
	}
	return result
}

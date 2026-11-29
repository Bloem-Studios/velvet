package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MaxProviderImagePullSetBytes is the largest queued image list, matching the
// largest accepted image-set claim.
const MaxProviderImagePullSetBytes = 256 << 10

// ProviderImagePull is one entity's provider image list waiting to be
// downloaded. Revision changes whenever a newer list replaces it, so a worker
// finishing an older list never removes the newer one.
type ProviderImagePull struct {
	ProviderID, EntityID, EntityKind, Actor string
	ImageSetJSON                            json.RawMessage
	Revision                                int64
	Attempts                                int
	DueAt                                   time.Time
	LastError                               string
}

// EnqueueProviderImagePull saves the latest image list for an entity and makes
// it due now, replacing any list still waiting and resetting its attempts.
func (database *Database) EnqueueProviderImagePull(ctx context.Context, pull ProviderImagePull) error {
	providerID, entityID, kind, actor := strings.TrimSpace(pull.ProviderID), strings.TrimSpace(pull.EntityID),
		strings.TrimSpace(pull.EntityKind), strings.TrimSpace(pull.Actor)
	if providerID == "" || entityID == "" || actor == "" || len(actor) > 191 ||
		(kind != "performer" && kind != "studio" && kind != "scene") ||
		len(pull.ImageSetJSON) == 0 || len(pull.ImageSetJSON) > MaxProviderImagePullSetBytes || !validJSONObject(pull.ImageSetJSON) {
		return fmt.Errorf("%w: provider image pull is invalid", ErrInvalidJob)
	}
	now := time.Now().UTC()
	if _, err := database.sql.ExecContext(ctx, database.bind(`INSERT INTO provider_image_pulls
		(provider_id, entity_id, entity_kind, image_set_json, actor, revision, attempts, due_unix_nano,
		claimed_until_unix_nano, last_error, updated_at) VALUES (?,?,?,?,?,?,0,?,0,'',?)
		ON CONFLICT (provider_id, entity_id) DO UPDATE SET entity_kind=excluded.entity_kind,
		image_set_json=excluded.image_set_json, actor=excluded.actor, revision=excluded.revision,
		attempts=0, due_unix_nano=excluded.due_unix_nano, last_error='', updated_at=excluded.updated_at`),
		providerID, entityID, kind, string(pull.ImageSetJSON), actor, now.UnixNano(), now.UnixNano(), formatTime(now)); err != nil {
		return fmt.Errorf("enqueue provider image pull: %w", err)
	}
	return nil
}

// ClaimDueProviderImagePulls returns up to limit due pulls, oldest first, and
// hides each from other claims for lease. A pull whose worker died becomes
// claimable again when its lease runs out.
func (database *Database) ClaimDueProviderImagePulls(ctx context.Context, now time.Time, limit int,
	lease time.Duration) ([]ProviderImagePull, error) {
	if limit < 1 || limit > 100 || lease < time.Second {
		return nil, fmt.Errorf("%w: provider image pull claim is invalid", ErrInvalidJob)
	}
	nowNano := now.UTC().UnixNano()
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT provider_id, entity_id, entity_kind,
		image_set_json, actor, revision, attempts, due_unix_nano, last_error FROM provider_image_pulls
		WHERE due_unix_nano <= ? AND claimed_until_unix_nano <= ? ORDER BY due_unix_nano, provider_id, entity_id LIMIT ?`),
		nowNano, nowNano, limit)
	if err != nil {
		return nil, fmt.Errorf("list due provider image pulls: %w", err)
	}
	candidates := make([]ProviderImagePull, 0, limit)
	for rows.Next() {
		var pull ProviderImagePull
		var imageSet string
		var attempts, dueNano int64
		if err := rows.Scan(&pull.ProviderID, &pull.EntityID, &pull.EntityKind, &imageSet, &pull.Actor,
			&pull.Revision, &attempts, &dueNano, &pull.LastError); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan provider image pull: %w", err)
		}
		pull.ImageSetJSON, pull.Attempts, pull.DueAt = json.RawMessage(imageSet), int(attempts), time.Unix(0, dueNano).UTC()
		candidates = append(candidates, pull)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("list due provider image pulls: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list due provider image pulls: %w", err)
	}
	claimed := candidates[:0]
	until := now.UTC().Add(lease).UnixNano()
	for _, pull := range candidates {
		result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE provider_image_pulls
			SET claimed_until_unix_nano=? WHERE provider_id=? AND entity_id=? AND revision=? AND claimed_until_unix_nano <= ?`),
			until, pull.ProviderID, pull.EntityID, pull.Revision, nowNano)
		if err != nil {
			return nil, fmt.Errorf("claim provider image pull: %w", err)
		}
		if count, err := result.RowsAffected(); err == nil && count == 1 {
			claimed = append(claimed, pull)
		}
	}
	return claimed, nil
}

// CompleteProviderImagePull removes a finished pull unless a newer image list
// replaced it while it ran.
func (database *Database) CompleteProviderImagePull(ctx context.Context, providerID, entityID string, revision int64) error {
	if _, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM provider_image_pulls
		WHERE provider_id=? AND entity_id=? AND revision=?`), providerID, entityID, revision); err != nil {
		return fmt.Errorf("complete provider image pull: %w", err)
	}
	return nil
}

// RetryProviderImagePull counts a failed attempt and makes the pull due again
// at dueAt, unless a newer image list replaced it while it ran.
func (database *Database) RetryProviderImagePull(ctx context.Context, providerID, entityID string, revision int64,
	dueAt time.Time, code string) error {
	code = strings.TrimSpace(code)
	if len(code) > 64 {
		code = code[:64]
	}
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE provider_image_pulls SET attempts=attempts+1,
		due_unix_nano=?, claimed_until_unix_nano=0, last_error=?, updated_at=?
		WHERE provider_id=? AND entity_id=? AND revision=?`), dueAt.UTC().UnixNano(), code, formatTime(time.Now()),
		providerID, entityID, revision); err != nil {
		return fmt.Errorf("retry provider image pull: %w", err)
	}
	return nil
}

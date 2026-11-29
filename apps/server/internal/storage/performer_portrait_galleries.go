package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// performerPortraitGallerySQL selects g, a catalog_galleries row, when it is a
// metadata provider's import of a performer's portrait set that nobody has
// curated. A stash-box provider's performer images are the performer's
// portraits, artwork and never a gallery, as a studio's are its
// logo. The gallery is selected only when all of these hold:
//   - the provider declares PortraitArtwork and owns the gallery's link to a
//     performer, and the gallery is in that provider's namespace and is not a
//     photo set;
//   - it is linked to no other kind of entity;
//   - every image in it is that provider's own download: in the provider's
//     image namespace, with a location on the provider's own system-managed
//     image source. An image from another provider, or one a person added,
//     keeps the gallery;
//   - an administrator has not curated it: no manual order, no manual cover,
//     no cover a person chose, and no manual relationship authority.
//
// Scene cover galleries are owned by no performer and are never selected. The
// capability predicate binds its arguments first; no provider or customer
// text enters this SQL.
func performerPortraitGallerySQL() (string, []any) {
	capability, args := metadataCapabilitySQL("provider", func(capabilities MetadataProviderCapabilities) bool {
		return capabilities.PortraitArtwork
	})
	return `g.provider_content_role<>'` + GalleryContentPhotoSet + `'
	AND g.manual_order=FALSE AND g.manual_cover=FALSE
	AND EXISTS (SELECT 1 FROM metadata_providers provider
		JOIN metadata_provider_relationship_ownership ownership ON ownership.provider_id=provider.id
			AND ownership.target_kind='gallery' AND ownership.target_id=g.id
		JOIN catalog_entities owner ON owner.id=ownership.entity_id AND owner.kind='performer'
		WHERE provider.library_id=g.library_id AND g.identity_namespace=provider.provider_key||':gallery'
			AND ` + capability + `
			AND NOT EXISTS (SELECT 1 FROM gallery_items item JOIN catalog_images image ON image.id=item.image_id
				WHERE item.gallery_id=g.id AND NOT (image.identity_namespace=provider.provider_key||':image'
					AND EXISTS (SELECT 1 FROM file_locations location
						JOIN library_sources source ON source.id=location.source_id
						WHERE location.blob_id=image.blob_id AND location.library_id=image.library_id
						AND source.system_managed=TRUE AND source.name='Metadata images '||provider.id))))
	AND NOT EXISTS (SELECT 1 FROM gallery_catalog_entities related
		JOIN catalog_entities entity ON entity.id=related.entity_id
		WHERE related.gallery_id=g.id AND entity.kind<>'performer')
	AND NOT EXISTS (SELECT 1 FROM catalog_manual_relationship_authority authority
		WHERE authority.target_kind='gallery' AND authority.target_id=g.id)
	AND NOT EXISTS (SELECT 1 FROM catalog_artwork_bindings cover
		WHERE cover.target_kind='` + string(ArtworkTargetGallery) + `' AND cover.target_id=g.id
		AND (cover.recipe_version='` + manualArtworkRecipeVersion + `'
			OR (cover.selected_by NOT LIKE 'system:%' AND cover.selected_by<>'automatic')))`, args
}

// providerGalleryIDsTx lists the galleries g that match predicate and filter,
// both AND clauses over g, with their arguments in that order.
func (database *Database) providerGalleryIDsTx(ctx context.Context, tx *sql.Tx, predicate string,
	predicateArgs []any, filter string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT g.id FROM catalog_galleries g WHERE `+
		predicate+filter+` ORDER BY g.id`), append(append([]any{}, predicateArgs...), args...)...)
	if err != nil {
		return nil, fmt.Errorf("list provider artwork galleries: %w", err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan provider artwork gallery: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate provider artwork galleries: %w", err)
	}
	return ids, nil
}

// providerGalleryRemovalBatch bounds one removal statement's ID list, so a
// library with tens of thousands of portrait sets is removed in a few hundred
// statements rather than one per gallery and table.
const providerGalleryRemovalBatch = 500

// deleteProviderGalleriesTx removes the galleries ids and what describes them:
// their relationship evidence, manual relationship authority, provider
// ownership and cover. Items, entity and scene links and chapters cascade with
// the gallery. The images, their blobs and locations stay, so artwork made
// from them is untouched. It announces one catalog change when it removed any.
func (database *Database) deleteProviderGalleriesTx(ctx context.Context, tx *sql.Tx, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	for start := 0; start < len(ids); start += providerGalleryRemovalBatch {
		batch := ids[start:min(start+providerGalleryRemovalBatch, len(ids))]
		placeholders := sqlPlaceholders(len(batch))
		args := make([]any, len(batch))
		for index, id := range batch {
			args[index] = id
		}
		for _, statement := range []struct{ query, what string }{
			{`DELETE FROM catalog_relationship_evidence WHERE target_kind='gallery' AND target_id IN (` +
				placeholders + `)`, "evidence"},
			{`DELETE FROM catalog_manual_relationship_authority WHERE target_kind='gallery' AND target_id IN (` +
				placeholders + `)`, "relationship authority"},
			{`DELETE FROM metadata_provider_relationship_ownership WHERE target_kind='gallery' AND target_id IN (` +
				placeholders + `)`, "provider ownership"},
			{`DELETE FROM catalog_artwork_bindings WHERE target_kind='` + string(ArtworkTargetGallery) +
				`' AND target_id IN (` + placeholders + `)`, "cover"},
			{`DELETE FROM catalog_galleries WHERE id IN (` + placeholders + `)`, "gallery"},
		} {
			if _, err := tx.ExecContext(ctx, database.bind(statement.query), args...); err != nil {
				return 0, fmt.Errorf("remove provider artwork gallery %s: %w", statement.what, err)
			}
		}
	}
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.galleries",
		json.RawMessage(`{"operation":"delete"}`)); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// removePerformerPortraitGalleriesTx removes the performer portrait galleries
// that match filter, an AND clause over g with args, and reports how many it
// removed. Running it again removes nothing.
func (database *Database) removePerformerPortraitGalleriesTx(ctx context.Context, tx *sql.Tx, filter string,
	args ...any) (int, error) {
	predicate, predicateArgs := performerPortraitGallerySQL()
	ids, err := database.providerGalleryIDsTx(ctx, tx, predicate, predicateArgs, filter, args...)
	if err != nil {
		return 0, err
	}
	return database.removeEligiblePerformerPortraitGalleriesTx(ctx, tx, ids)
}

// removeEligiblePerformerPortraitGalleriesTx locks the galleries ids, in ID
// order, checks again which of them are still uncurated portrait galleries
// (an administrator may have reordered one, set its cover or added an image
// since it was chosen), and removes only those. It reports how many it
// removed.
func (database *Database) removeEligiblePerformerPortraitGalleriesTx(ctx context.Context, tx *sql.Tx,
	ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT id FROM catalog_galleries WHERE id IN (`+
		sqlPlaceholders(len(ids))+`) ORDER BY id FOR UPDATE`), args...)
	if err != nil {
		return 0, fmt.Errorf("lock performer portrait galleries: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("lock performer portrait galleries: %w", err)
	}
	predicate, predicateArgs := performerPortraitGallerySQL()
	eligible, err := database.providerGalleryIDsTx(ctx, tx, predicate, predicateArgs,
		` AND g.id IN (`+sqlPlaceholders(len(ids))+`)`, args...)
	if err != nil {
		return 0, err
	}
	// The galleries' positions are the provider's order of these portraits;
	// they are recorded on the portrait candidates before the galleries go.
	if err := database.recordGallerySourcePositionsTx(ctx, tx, eligible); err != nil {
		return 0, err
	}
	return database.deleteProviderGalleriesTx(ctx, tx, eligible)
}

const (
	// performerPortraitGalleryRepair is the catalog data repair that removes
	// the portrait galleries earlier versions recorded.
	performerPortraitGalleryRepair = "performer_portrait_galleries"
	// performerPortraitGalleryBatch bounds one batch: the galleries it locks
	// and removes in one short transaction.
	performerPortraitGalleryBatch = 100
)

// performerPortraitGalleryPause is the pause between batches.
var performerPortraitGalleryPause = 20 * time.Millisecond

// performerPortraitCleanupBeforeBatch is a test seam run after a batch's
// galleries are chosen and before they are locked, where an administrator
// could curate one of them.
var performerPortraitCleanupBeforeBatch func()

// CleanUpPerformerPortraitGalleriesBatch removes up to limit portrait
// galleries an earlier version recorded, after the repair's cursor, in one
// transaction that locks them, checks each again, removes those still
// uncurated, announces one catalog change and advances the cursor
// (migrationPerformerPortraitGalleries). The images, blobs and locations stay,
// with each image's performer links, evidence and provider ownership, which
// the performer's artwork, its image picker and its provider ID thumbnails
// read. It reports whether the repair is complete and how many it removed.
func (database *Database) CleanUpPerformerPortraitGalleriesBatch(ctx context.Context, limit int) (bool, int, error) {
	if limit < 1 {
		limit = performerPortraitGalleryBatch
	}
	batch, err := database.beginCatalogDataRepairBatch(ctx, performerPortraitGalleryRepair)
	if err != nil {
		return false, 0, err
	}
	defer batch.release()
	if !batch.pending {
		return true, 0, nil
	}
	tx, work := batch.tx, batch.work
	predicate, predicateArgs := performerPortraitGallerySQL()
	rows, err := tx.QueryContext(work, database.bind(`SELECT g.id FROM catalog_galleries g
		WHERE g.id > ? AND `+predicate+` ORDER BY g.id LIMIT ?`),
		append(append([]any{batch.cursor}, predicateArgs...), limit)...)
	if err != nil {
		return false, 0, fmt.Errorf("list performer portrait galleries: %w", err)
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return false, 0, fmt.Errorf("scan performer portrait gallery: %w", err)
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, 0, fmt.Errorf("iterate performer portrait galleries: %w", err)
	}
	if len(ids) == 0 {
		if err := batch.complete(database, performerPortraitGalleryRepair); err != nil {
			return false, 0, err
		}
		return true, 0, batch.commit(performerPortraitGalleryRepair)
	}
	if performerPortraitCleanupBeforeBatch != nil {
		performerPortraitCleanupBeforeBatch()
	}
	removed, err := database.removeEligiblePerformerPortraitGalleriesTx(work, tx, ids)
	if err != nil {
		return false, 0, err
	}
	if err := batch.advance(database, performerPortraitGalleryRepair, ids[len(ids)-1]); err != nil {
		return false, 0, err
	}
	if err := batch.commit(performerPortraitGalleryRepair); err != nil {
		return false, 0, err
	}
	return false, removed, nil
}

// RunPerformerPortraitGalleryCleanup runs the portrait gallery cleanup batch
// by batch until it is complete or ctx ends, and reports how many galleries it
// removed.
func (database *Database) RunPerformerPortraitGalleryCleanup(ctx context.Context) (int, error) {
	total := 0
	err := runCatalogDataRepair(ctx, performerPortraitGalleryPause, func(ctx context.Context) (bool, error) {
		done, removed, err := database.CleanUpPerformerPortraitGalleriesBatch(ctx, 0)
		total += removed
		return done, err
	})
	return total, err
}

// PortraitGalleryCleanupBacklog reports whether the portrait gallery cleanup
// is still pending and how many galleries it has left to look at, those past
// its cursor that it would remove now. The main image ranking waits for the
// cleanup (RunMainImageRanking), so a cleanup that never finishes shows here
// rather than as a ranking that silently never runs.
func (database *Database) PortraitGalleryCleanupBacklog(ctx context.Context) (bool, int64, error) {
	cursor, pending, err := database.catalogDataRepairState(ctx, database.sql, performerPortraitGalleryRepair)
	if err != nil || !pending {
		return false, 0, err
	}
	predicate, predicateArgs := performerPortraitGallerySQL()
	var remaining int64
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM catalog_galleries g
		WHERE g.id > ? AND `+predicate), append([]any{cursor}, predicateArgs...)...).Scan(&remaining); err != nil {
		return true, 0, fmt.Errorf("count performer portrait galleries left: %w", err)
	}
	return true, remaining, nil
}

// portraitSetEvidence is one stored row of a portrait image's provider
// evidence.
type portraitSetEvidence struct {
	externalID, resolvedEntityID string
	evidenceJSON                 []byte
}

// portraitSetOf reads the set (galleryExternalId) an evidence row records the
// image came from.
func portraitSetOf(evidenceJSON []byte) string {
	var detail struct {
		GalleryExternalID string `json:"galleryExternalId"`
	}
	if json.Unmarshal(evidenceJSON, &detail) != nil {
		return ""
	}
	return detail.GalleryExternalID
}

// providerImageEvidenceTx reads the image's evidence rows in the provider's
// namespace.
func (database *Database) providerImageEvidenceTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	imageID string) ([]portraitSetEvidence, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT external_id, COALESCE(resolved_entity_id,''), evidence_json
		FROM catalog_relationship_evidence WHERE target_kind='image' AND target_id=? AND namespace=?
		ORDER BY external_id`), imageID, provider.Key)
	if err != nil {
		return nil, fmt.Errorf("list provider image evidence: %w", err)
	}
	defer rows.Close()
	rowsRead := []portraitSetEvidence{}
	for rows.Next() {
		var row portraitSetEvidence
		var detail string
		if err := rows.Scan(&row.externalID, &row.resolvedEntityID, &detail); err != nil {
			return nil, fmt.Errorf("scan provider image evidence: %w", err)
		}
		row.evidenceJSON = []byte(detail)
		rowsRead = append(rowsRead, row)
	}
	return rowsRead, rows.Err()
}

// rewritePortraitImageEvidenceTx records which portrait sets an image belongs
// to now. A portrait set is no gallery, so its membership lives in
// the image's evidence, one row per provider record, each naming its set
// (galleryExternalId). Rows of set are replaced by current (nil when the image
// left the set); every other set's rows stay as they were, so an image two
// performers share keeps both. The provider's ownership of the image's
// performer links follows the rows that remain, which is what the image
// picker and the provider ID thumbnails read; another set's link that was no
// longer actively owned is not owned again.
func (database *Database) rewritePortraitImageEvidenceTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	imageID, set string, current []RelationshipEvidence, now time.Time) error {
	existing, err := database.providerImageEvidenceTx(ctx, tx, provider, imageID)
	if err != nil {
		return err
	}
	active, err := database.activeProviderImageOwnersTx(ctx, tx, provider, imageID)
	if err != nil {
		return err
	}
	replaced := make(map[string]struct{}, len(current))
	owners := map[string]struct{}{}
	for _, item := range current {
		replaced[item.ExternalID] = struct{}{}
		owners[item.ResolvedEntityID] = struct{}{}
	}
	kept := make([]RelationshipEvidence, 0, len(existing)+len(current))
	kept = append(kept, current...)
	for _, row := range existing {
		if _, again := replaced[row.externalID]; again || portraitSetOf(row.evidenceJSON) == set {
			continue
		}
		kept = append(kept, RelationshipEvidence{Namespace: provider.Key, ExternalID: row.externalID,
			EvidenceJSON: row.evidenceJSON, ResolvedEntityID: row.resolvedEntityID})
		// Another set's link keeps the ownership it had: one a review ended
		// stays ended.
		if _, wasActive := active[row.resolvedEntityID]; wasActive {
			owners[row.resolvedEntityID] = struct{}{}
		}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_relationship_evidence
		WHERE target_kind='image' AND target_id=? AND namespace=?`), imageID, provider.Key); err != nil {
		return fmt.Errorf("refresh portrait image evidence: %w", err)
	}
	if err := database.insertRelationshipEvidenceTx(ctx, tx, provider.LibraryID, "image", imageID, kept, now); err != nil {
		return err
	}
	entityIDs := []string{}
	seen := map[string]struct{}{}
	for _, item := range kept {
		if _, owned := owners[item.ResolvedEntityID]; !owned || item.ResolvedEntityID == "" {
			continue
		}
		if _, duplicate := seen[item.ResolvedEntityID]; duplicate {
			continue
		}
		seen[item.ResolvedEntityID] = struct{}{}
		if err := database.ensureTargetRelationshipTx(ctx, tx, provider.LibraryID, "image", imageID,
			item.ResolvedEntityID); err != nil {
			return err
		}
		entityIDs = append(entityIDs, item.ResolvedEntityID)
	}
	return database.reconcileProviderRelationshipOwnershipTx(ctx, tx, provider.ID, "image", imageID, entityIDs, now)
}

// activeProviderImageOwnersTx lists the entities the provider actively owns the
// image's links to.
func (database *Database) activeProviderImageOwnersTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	imageID string) (map[string]struct{}, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT entity_id FROM metadata_provider_relationship_ownership
		WHERE provider_id=? AND target_kind='image' AND target_id=? AND active=?`), provider.ID, imageID, true)
	if err != nil {
		return nil, fmt.Errorf("list provider image owners: %w", err)
	}
	defer rows.Close()
	owners := map[string]struct{}{}
	for rows.Next() {
		var entityID string
		if err := rows.Scan(&entityID); err != nil {
			return nil, fmt.Errorf("scan provider image owner: %w", err)
		}
		owners[entityID] = struct{}{}
	}
	return owners, rows.Err()
}

// portraitSetImageIDsTx lists the images the provider's evidence records in
// set for the performer, before this import.
func (database *Database) portraitSetImageIDsTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	performerID, set string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT target_id, evidence_json FROM catalog_relationship_evidence
		WHERE target_kind='image' AND namespace=? AND library_id=? AND resolved_entity_id=?
		ORDER BY target_id`), provider.Key, provider.LibraryID, performerID)
	if err != nil {
		return nil, fmt.Errorf("list portrait set images: %w", err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var imageID, detail string
		if err := rows.Scan(&imageID, &detail); err != nil {
			return nil, fmt.Errorf("scan portrait set image: %w", err)
		}
		if portraitSetOf([]byte(detail)) == set && (len(ids) == 0 || ids[len(ids)-1] != imageID) {
			ids = append(ids, imageID)
		}
	}
	return ids, rows.Err()
}

package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// ProviderStudioLogoRecipeVersion is a provider studio logo kept as a PNG
	// with its transparency, fitted in 640x640 and never enlarged.
	// legacyProviderStudioLogoRecipeVersion's JPEG flattened a
	// transparent logo onto white; RegenerateStudioLogos remakes those.
	ProviderStudioLogoRecipeVersion       = "provider-studio-logo-v2"
	legacyProviderStudioLogoRecipeVersion = "provider-studio-logo-v1"
	// ProviderStudioMarkRecipeVersion is a provider's own square studio image
	// kept as a studio's mark: a PNG with its transparency,
	// padded to a square, fitted in 512x512 and never enlarged.
	ProviderStudioMarkRecipeVersion = "provider-studio-mark-v1"
	// DerivedStudioMarkRecipeVersion is an emblem Velvet cut from the
	// studio's own wide logo: Velvet's artwork, not a
	// provider's, so it ranks after any provider square image.
	DerivedStudioMarkRecipeVersion = "derived-studio-mark-v1"
	// providerArtworkRecipesSQL lists every provider recipe for the queries
	// that rank or keep provider artwork.
	providerArtworkRecipesSQL = `'provider-scene-cover-v1','provider-portrait-v1','provider-studio-logo-v1','provider-studio-logo-v2','provider-studio-mark-v1'`
)

// Studio mark sizes. A provider image is a square mark when its
// aspect (width/height) is within [studioMarkMinAspect, studioMarkMaxAspect]
// and its short side is at least studioMarkMinSide pixels. A mark is fitted
// in studioMarkSize x studioMarkSize.
const (
	studioMarkMinAspect = 0.8
	studioMarkMaxAspect = 1.25
	studioMarkMinSide   = 128
	studioMarkSize      = 512
)

// IsSquareStudioImage reports whether a provider studio image of the given
// size qualifies as a studio's square mark: aspect 0.8-1.25 and a short side
// of at least 128 px. Unknown sizes (zero) never qualify.
func IsSquareStudioImage(width, height int64) bool {
	if width < studioMarkMinSide || height < studioMarkMinSide {
		return false
	}
	aspect := float64(width) / float64(height)
	return aspect >= studioMarkMinAspect && aspect <= studioMarkMaxAspect
}

// ProviderStudioMarkThumbnail is the thumbnail request of a provider's
// square studio image: alpha kept, padded to a square with transparent
// margins, fitted in 512x512 and never enlarged.
func ProviderStudioMarkThumbnail(interactive bool) ThumbnailParameters {
	return ThumbnailParameters{Width: studioMarkSize, Height: studioMarkSize,
		RecipeVersion: ProviderStudioMarkRecipeVersion, Format: ThumbnailFormatPNG, NoUpscale: true, Square: true,
		Interactive: interactive}
}

// DerivedStudioMarkThumbnail is the thumbnail request of an emblem cut from
// a studio's logo source at crop (fractions of the source), padded to a
// square with transparent margins rather than cropped any further, fitted in
// 512x512 and never enlarged. It runs in the background lane.
func DerivedStudioMarkThumbnail(crop ImageCrop) ThumbnailParameters {
	return ThumbnailParameters{Width: studioMarkSize, Height: studioMarkSize,
		RecipeVersion: DerivedStudioMarkRecipeVersion, Format: ThumbnailFormatPNG, NoUpscale: true, Square: true,
		Crop: &crop}
}

// ProviderStudioLogoThumbnail is the thumbnail request of a provider studio
// logo: alpha kept, fitted inside 640x640, never cropped or enlarged.
func ProviderStudioLogoThumbnail(interactive bool) ThumbnailParameters {
	return ThumbnailParameters{Width: 640, Height: 640, RecipeVersion: ProviderStudioLogoRecipeVersion,
		Format: ThumbnailFormatPNG, NoUpscale: true, Interactive: interactive}
}

func isProviderArtworkRecipe(recipe ArtworkRecipe) bool {
	return (recipe.TargetKind == ArtworkTargetScene && recipe.Version == "provider-scene-cover-v1") ||
		(recipe.TargetKind == ArtworkTargetPerformer && recipe.Version == "provider-portrait-v1") ||
		(recipe.TargetKind == ArtworkTargetStudio && (recipe.Version == ProviderStudioLogoRecipeVersion ||
			recipe.Version == legacyProviderStudioLogoRecipeVersion || recipe.Version == ProviderStudioMarkRecipeVersion))
}

func isProtectedArtworkSelection(target ArtworkRecipe, selectedBy string) bool {
	if target.Version == manualArtworkRecipeVersion {
		return true
	}
	selectedBy = strings.TrimSpace(selectedBy)
	if selectedBy == "" || selectedBy == "automatic" || strings.HasPrefix(selectedBy, "system:") {
		return false
	}
	return !isProviderArtworkRecipe(target)
}

func (database *Database) artworkTransactionOptions() *sql.TxOptions {
	// Completion reads assets before locking their artwork target. Every
	// post-lock read must see a manual choice committed in the meantime.
	return &sql.TxOptions{Isolation: sql.LevelReadCommitted}
}

func (database *Database) listArtworkCandidates(ctx context.Context, artwork CatalogArtwork) ([]ArtworkCandidate, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT c.asset_id,c.priority_key,a.status,a.image_tone,
		COALESCE((SELECT MAX(i.width) FROM catalog_images i WHERE i.blob_id=a.blob_id AND i.library_id=c.library_id),0),
		COALESCE((SELECT MAX(i.height) FROM catalog_images i WHERE i.blob_id=a.blob_id AND i.library_id=c.library_id),0)
		FROM catalog_artwork_candidates c JOIN generated_assets a ON a.id=c.asset_id
		WHERE c.library_id=? AND c.target_kind=? AND c.target_id=? AND c.role=? ORDER BY c.priority_key,c.asset_id`),
		artwork.LibraryID, artwork.TargetKind, artwork.TargetID, artwork.Role)
	if err != nil {
		return nil, fmt.Errorf("list artwork candidates: %w", err)
	}
	defer rows.Close()
	items := []ArtworkCandidate{}
	for rows.Next() {
		var candidate ArtworkCandidate
		var key string
		if err := rows.Scan(&candidate.AssetID, &key, &candidate.Status, &candidate.Tone, &candidate.Width,
			&candidate.Height); err != nil {
			return nil, fmt.Errorf("scan artwork candidate: %w", err)
		}
		candidate.Source = strings.SplitN(key, "/", 2)[0]
		if strings.HasPrefix(key, "~legacy:") {
			candidate.Source = "previous artwork"
		}
		candidate.Selected = candidate.AssetID == artwork.AssetID
		items = append(items, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate artwork candidates: %w", err)
	}
	return items, nil
}

// Serialize all selection changes on the target, including first selections.
// Locking only a binding would leave the initially absent binding unprotected.
func (database *Database) lockArtworkTargetTx(ctx context.Context, tx *sql.Tx, recipe ArtworkRecipe) error {
	table := map[ArtworkTargetKind]string{
		ArtworkTargetScene: "scenes", ArtworkTargetImage: "catalog_images", ArtworkTargetGallery: "catalog_galleries",
		ArtworkTargetMarker: "scene_markers", ArtworkTargetPerformer: "catalog_entities", ArtworkTargetStudio: "catalog_entities",
	}[recipe.TargetKind]
	if table == "" {
		return ErrArtworkInvalid
	}
	predicate := "id=? AND library_id=?"
	if recipe.TargetKind == ArtworkTargetMarker {
		predicate = "id=? AND scene_id IN (SELECT id FROM scenes WHERE library_id=?)"
	}
	if _, err := tx.ExecContext(ctx, database.bind("UPDATE "+table+" SET id=id WHERE "+predicate), recipe.TargetID, recipe.LibraryID); err != nil {
		return fmt.Errorf("lock artwork target: %w", err)
	}
	var exists int
	if err := tx.QueryRowContext(ctx, database.bind("SELECT 1 FROM "+table+" WHERE "+predicate), recipe.TargetID, recipe.LibraryID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrArtworkNotFound
		}
		return fmt.Errorf("verify locked artwork target: %w", err)
	}
	return nil
}

// Caller holds the target lock. The binding remains the one source used by
// details, browse cards and delivery; no read-time-only fallback can diverge.
func (database *Database) promoteArtworkCandidateTx(ctx context.Context, tx *sql.Tx, target ArtworkRecipe) error {
	ranks, err := database.mainImageProviderRanksTx(ctx, tx, target.LibraryID)
	if err != nil {
		return err
	}
	changed, err := database.rankArtworkCandidatesTx(ctx, tx, target, ranks)
	if err != nil || !changed {
		return err
	}
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.artwork", json.RawMessage(`{"operation":"provider_selected"}`)); err != nil {
		return fmt.Errorf("announce promoted artwork candidate: %w", err)
	}
	return nil
}

// rankArtworkCandidatesTx binds the target's best candidate (mainImageOrderSQL,
// with the library's provider ranks) unless a protected selection holds it or
// a ready binding would give way to one that is not ready, and reports whether
// it changed the binding. It announces nothing, so a batch announces once.
func (database *Database) rankArtworkCandidatesTx(ctx context.Context, tx *sql.Tx, target ArtworkRecipe,
	ranks map[string]int) (bool, error) {
	args := []any{target.LibraryID, target.TargetKind, target.TargetID, target.Role}
	var currentID, currentRecipe, currentSelectedBy, currentStatus, currentUpdatedAt string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT b.asset_id,b.recipe_version,b.selected_by,a.status,b.updated_at
		FROM catalog_artwork_bindings b JOIN generated_assets a ON a.id=b.asset_id
		WHERE b.library_id=? AND b.target_kind=? AND b.target_id=? AND b.role=?`), args...).Scan(
		&currentID, &currentRecipe, &currentSelectedBy, &currentStatus, &currentUpdatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read current artwork binding: %w", err)
	}
	order, orderArgs := mainImageOrderSQL(ranks)
	var assetID, version, selectedBy, status, requestedAt string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT c.asset_id,c.recipe_version,c.selected_by,a.status,c.requested_at
		FROM catalog_artwork_candidates c JOIN generated_assets a ON a.id=c.asset_id
		WHERE c.library_id=? AND c.target_kind=? AND c.target_id=? AND c.role=?
		ORDER BY `+order+` LIMIT 1`), append(append([]any{}, args...), orderArgs...)...).Scan(&assetID, &version,
		&selectedBy, &status, &requestedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("resolve artwork candidate: %w", err)
	}
	currentRecipeValue := ArtworkRecipe{LibraryID: target.LibraryID, TargetKind: target.TargetKind,
		TargetID: target.TargetID, Role: target.Role, Version: currentRecipe}
	currentProtected := currentID != "" && isProtectedArtworkSelection(currentRecipeValue, currentSelectedBy)
	// A person's latest request wins once its asset is ready, ahead of the
	// ranking, which puts a ready agent candidate first: a person's choice
	// comes before an agent's. Over an agent's or an
	// automatic cover it wins whenever it was asked for, even if an agent's
	// cover was bound while it was still being made (the project rule: it was
	// an explicit click). Over a person's earlier choice (Use current frame, an
	// upload, an automatic frame) it wins only when it was asked for after that
	// choice was, so an older request never undoes a newer one. Choices
	// compare by when they were asked for, never by when one was bound: a
	// request is bound when its asset is ready, which can be after a newer
	// request was made. While the person's latest request is still being
	// made, nothing older of theirs stands in.
	requests, err := database.personArtworkRequestsTx(ctx, tx, target)
	if err != nil {
		return false, err
	}
	person := requests.latest
	// currentAskedAt is when the current binding was asked for: its request's
	// time when it was a person's candidate, else when it was bound (an
	// upload or a choice bound directly, which is asked for and bound at
	// once).
	currentAskedAt := func() (time.Time, bool) {
		if asked, known := requests.askedAt[currentID]; known {
			return asked, true
		}
		bound, err := parseTime(currentUpdatedAt)
		return bound, err == nil
	}
	askedAfterCurrent := func(requested string) bool {
		current, currentKnown := currentAskedAt()
		requestTime, err := parseTime(requested)
		return currentKnown && err == nil && requestTime.After(current)
	}
	// A binding whose asset failed (a person's newest request, bound while
	// it was made because nothing ready was bound) shows nothing, so the
	// person's ready request replaces it whenever it was asked for.
	currentFailed := currentID != "" && currentStatus == string(GeneratedAssetFailed)
	override := false
	if person.assetID != "" && person.ready {
		override = !currentProtected || currentFailed || askedAfterCurrent(person.requestedAt)
	}
	if override {
		assetID, version, selectedBy, status, requestedAt = person.assetID, person.version, person.selectedBy,
			"ready", person.requestedAt
	} else {
		candidateRecipe := ArtworkRecipe{LibraryID: target.LibraryID, TargetKind: target.TargetKind,
			TargetID: target.TargetID, Role: target.Role, Version: version}
		candidateProtected := isProtectedArtworkSelection(candidateRecipe, selectedBy)
		if candidateProtected && person.beingMade && assetID != person.assetID {
			// An older choice of the person's waits behind their newer
			// request.
			return false, nil
		}
		if currentProtected && (!candidateProtected || !askedAfterCurrent(requestedAt)) {
			return false, nil
		}
	}
	if currentID == assetID || (currentStatus == "ready" && status != "ready") {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_artwork_bindings
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=?`), args...); err != nil {
		return false, fmt.Errorf("replace artwork binding: %w", err)
	}
	now := formatTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_artwork_bindings
		(library_id,target_kind,target_id,role,asset_id,recipe_version,selected_by,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`), target.LibraryID, target.TargetKind, target.TargetID, target.Role, assetID, version, selectedBy, now, now); err != nil {
		return false, fmt.Errorf("promote artwork candidate: %w", err)
	}
	return true, nil
}

type personArtworkCandidate struct {
	assetID, version, selectedBy, requestedAt string
	ready                                     bool
	// beingMade reports an asset still pending or running.
	beingMade bool
}

// personArtworkRequests is what a person asked for for one target: the
// request they made most recently, ready or still being made (one that
// failed is passed over), and when each of their candidates' assets was
// asked for.
type personArtworkRequests struct {
	latest  personArtworkCandidate
	askedAt map[string]time.Time
}

// personArtworkRequestsTx reads the target's person candidates. A candidate
// copied from an earlier version's binding (~legacy:), or dated at the epoch,
// is not a request and never counts. A reset releases every person
// candidate, so the latest one is the person's current wish. Caller holds the
// target lock. A target has few candidates; they are read whole so the
// request times compare as times.
func (database *Database) personArtworkRequestsTx(ctx context.Context, tx *sql.Tx,
	target ArtworkRecipe) (personArtworkRequests, error) {
	requests := personArtworkRequests{askedAt: map[string]time.Time{}}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT c.asset_id,c.recipe_version,c.selected_by,c.requested_at,
		a.status FROM catalog_artwork_candidates c JOIN generated_assets a ON a.id=c.asset_id
		WHERE c.library_id=? AND c.target_kind=? AND c.target_id=? AND c.role=?
		AND c.recipe_version NOT IN (`+providerArtworkRecipesSQL+`) AND c.priority_key NOT LIKE '~legacy:%'`),
		target.LibraryID, target.TargetKind, target.TargetID, target.Role)
	if err != nil {
		return requests, fmt.Errorf("list person artwork candidates: %w", err)
	}
	defer rows.Close()
	var chosenAt time.Time
	for rows.Next() {
		var candidate personArtworkCandidate
		var assetStatus string
		if err := rows.Scan(&candidate.assetID, &candidate.version, &candidate.selectedBy,
			&candidate.requestedAt, &assetStatus); err != nil {
			return requests, fmt.Errorf("scan person artwork candidate: %w", err)
		}
		requested, err := parseTime(candidate.requestedAt)
		if err != nil || !requested.After(time.Unix(0, 0)) {
			continue
		}
		recipe := ArtworkRecipe{LibraryID: target.LibraryID, TargetKind: target.TargetKind,
			TargetID: target.TargetID, Role: target.Role, Version: candidate.version}
		if !isProtectedArtworkSelection(recipe, candidate.selectedBy) {
			continue
		}
		if asked, known := requests.askedAt[candidate.assetID]; !known || requested.After(asked) {
			requests.askedAt[candidate.assetID] = requested
		}
		if assetStatus == string(GeneratedAssetFailed) {
			// A request whose asset could not be made holds nothing back.
			continue
		}
		candidate.ready = assetStatus == string(GeneratedAssetReady)
		candidate.beingMade = assetStatus == string(GeneratedAssetPending) ||
			assetStatus == string(GeneratedAssetRunning)
		if requests.latest.assetID == "" || requested.After(chosenAt) ||
			(requested.Equal(chosenAt) && candidate.assetID < requests.latest.assetID) {
			requests.latest, chosenAt = candidate, requested
		}
	}
	if err := rows.Err(); err != nil {
		return requests, fmt.Errorf("iterate person artwork candidates: %w", err)
	}
	return requests, nil
}

func (database *Database) promoteCompletedArtworkTx(ctx context.Context, tx *sql.Tx, assetID string) error {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT DISTINCT library_id,target_kind,target_id,role
		FROM catalog_artwork_candidates WHERE asset_id=? ORDER BY library_id,target_kind,target_id,role`), assetID)
	if err != nil {
		return fmt.Errorf("list completed artwork targets: %w", err)
	}
	var targets []ArtworkRecipe
	for rows.Next() {
		var target ArtworkRecipe
		if err := rows.Scan(&target.LibraryID, &target.TargetKind, &target.TargetID, &target.Role); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan completed artwork target: %w", err)
		}
		targets = append(targets, target)
	}
	err = rows.Err()
	closeErr := rows.Close()
	if err != nil {
		return fmt.Errorf("iterate completed artwork targets: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close completed artwork targets: %w", closeErr)
	}
	for _, target := range targets {
		if err := database.lockArtworkTargetTx(ctx, tx, target); err != nil {
			if errors.Is(err, ErrArtworkNotFound) {
				continue
			}
			return fmt.Errorf("lock completed artwork target: %w", err)
		}
		if err := database.promoteArtworkCandidateTx(ctx, tx, target); err != nil {
			return fmt.Errorf("promote completed artwork candidate: %w", err)
		}
	}
	return nil
}

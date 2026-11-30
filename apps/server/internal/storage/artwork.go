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

type ArtworkTargetKind string
type ArtworkRole string

const (
	ArtworkTargetScene     ArtworkTargetKind = "scene"
	ArtworkTargetImage     ArtworkTargetKind = "image"
	ArtworkTargetGallery   ArtworkTargetKind = "gallery"
	ArtworkTargetMarker    ArtworkTargetKind = "marker"
	ArtworkTargetPerformer ArtworkTargetKind = "performer"
	ArtworkTargetStudio    ArtworkTargetKind = "studio"
	ArtworkRoleCover       ArtworkRole       = "cover"
	ArtworkRoleThumbnail   ArtworkRole       = "thumbnail"
	ArtworkRoleMarker      ArtworkRole       = "marker"
	ArtworkRolePortrait    ArtworkRole       = "portrait"
	ArtworkRoleLogo        ArtworkRole       = "logo"
	// ArtworkRoleMark is a studio's square mark, for small tiles
	// and chips where a wide logo shrinks to illegible lines. A studio has a
	// logo and, optionally, a mark.
	ArtworkRoleMark ArtworkRole = "mark"
	// ArtworkRoleBackdrop is a scene's wide backdrop (Bloem: the art behind a
	// movie page). It is uploaded or selected, never generated, and is never
	// the cover.
	ArtworkRoleBackdrop ArtworkRole = "backdrop"
)

var artworkRoles = map[ArtworkTargetKind]ArtworkRole{
	ArtworkTargetScene: ArtworkRoleCover, ArtworkTargetImage: ArtworkRoleThumbnail,
	ArtworkTargetGallery: ArtworkRoleCover, ArtworkTargetMarker: ArtworkRoleMarker,
	ArtworkTargetPerformer: ArtworkRolePortrait, ArtworkTargetStudio: ArtworkRoleLogo,
}

const (
	ManualArtworkRecipeVersion = "manual-selection-v1"
	manualArtworkRecipeVersion = ManualArtworkRecipeVersion
)

func automaticArtworkOnly(clause string) string {
	return clause + " AND recipe_version<>?"
}

var (
	ErrArtworkNotFound = errors.New("artwork target not found")
	ErrArtworkInvalid  = errors.New("invalid artwork request")
)

type ArtworkRecipe struct {
	LibraryID, TargetID, Role, BlobID, Version string
	// PriorityKey is a stable provider/image identity, independent of refresh order.
	PriorityKey string
	// SourcePosition is the image's place in its provider's own order: 0 is
	// the provider's primary image. Nil when it is not known, which ranks
	// after every known place.
	SourcePosition             *int64
	TargetKind                 ArtworkTargetKind
	Width, Height, TimestampMS int64
	// DurationMS is a scene cover's rendition duration, where the last-resort
	// frame's candidates are spread.
	DurationMS int64
	// FrameStartMS is the earliest timestamp for a new automatic scene cover.
	FrameStartMS int64
}

// ArtworkFraming records a crop of an immutable, uncropped thumbnail. Coordinates
// are fractions of that source image, independent of display size.
type ArtworkFraming struct {
	SourceAssetID string  `json:"sourceAssetId"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	Width         float64 `json:"width"`
	Height        float64 `json:"height"`
}

type CatalogArtwork struct {
	Framing                                                               *ArtworkFraming
	LibraryID, TargetID, Role, AssetID, RecipeVersion, SelectedBy, Status string
	// Tone is how the bound image's visible pixels read when it is a
	// transparent PNG still: light, dark or mixed; else empty.
	Tone                 string
	TargetKind           ArtworkTargetKind
	CreatedAt, UpdatedAt time.Time
	Candidates           []ArtworkCandidate
	// CropRejected reports, for a studio's mark only, that an administrator
	// rejected the emblem Velvet cut from its logo.
	CropRejected bool
}

type ArtworkCandidate struct {
	AssetID, Source, Status string
	// Tone is the candidate's tone when it is a transparent PNG still,
	// else empty.
	Tone          string
	Width, Height int64
	Selected      bool
}

func (database *Database) ResolveSceneArtworkFrameRecipe(ctx context.Context, libraryID, sceneID,
	renditionID string, timestampMS int64) (ArtworkRecipe, error) {
	libraryID, sceneID, renditionID = strings.TrimSpace(libraryID), strings.TrimSpace(sceneID), strings.TrimSpace(renditionID)
	if libraryID == "" || sceneID == "" || renditionID == "" || timestampMS < 0 {
		return ArtworkRecipe{}, ErrArtworkInvalid
	}
	recipe := ArtworkRecipe{LibraryID: libraryID, TargetKind: ArtworkTargetScene, TargetID: sceneID,
		Role: string(ArtworkRoleCover), Version: "scene-current-frame-v1", Width: 1280, Height: 720,
		TimestampMS: timestampMS}
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT r.blob_id FROM scenes s
		JOIN editions e ON e.scene_id=s.id JOIN presentations p ON p.edition_id=e.id
		JOIN renditions r ON r.presentation_id=p.id
		WHERE s.library_id=? AND s.id=? AND r.id=? AND EXISTS (
			SELECT 1 FROM file_locations location JOIN library_sources source ON source.id=location.source_id
			WHERE location.library_id=s.library_id AND location.blob_id=r.blob_id
			AND location.available=TRUE AND source.enabled=TRUE)`), libraryID, sceneID, renditionID).Scan(&recipe.BlobID)
	if errors.Is(err, sql.ErrNoRows) {
		return ArtworkRecipe{}, ErrArtworkNotFound
	}
	if err != nil {
		return ArtworkRecipe{}, fmt.Errorf("resolve scene current-frame artwork: %w", err)
	}
	return recipe, nil
}

func (database *Database) ResolveArtworkRecipe(ctx context.Context, libraryID string, targetKind ArtworkTargetKind,
	targetID, role string) (ArtworkRecipe, error) {
	libraryID, targetID, role = strings.TrimSpace(libraryID), strings.TrimSpace(targetID), strings.TrimSpace(role)
	if !validArtworkRole(targetKind, role) || libraryID == "" || targetID == "" {
		return ArtworkRecipe{}, ErrArtworkInvalid
	}
	if ArtworkRole(role) == ArtworkRoleBackdrop {
		// A backdrop is supplied, not cut from a video frame.
		return ArtworkRecipe{}, ErrArtworkInvalid
	}
	recipe := ArtworkRecipe{LibraryID: libraryID, TargetKind: targetKind, TargetID: targetID, Role: role}
	var err error
	switch targetKind {
	case ArtworkTargetScene:
		err = database.sql.QueryRowContext(ctx, database.bind(`SELECT r.blob_id,
			CASE WHEN r.duration_ms > 0 THEN r.duration_ms / 5 ELSE 0 END,GREATEST(r.duration_ms,0)
			FROM scenes s JOIN editions e ON e.scene_id=s.id JOIN presentations p ON p.edition_id=e.id
			JOIN renditions r ON r.presentation_id=p.id WHERE s.library_id=? AND s.id=?
			AND EXISTS (SELECT 1 FROM file_locations location JOIN library_sources source ON source.id=location.source_id
				WHERE location.library_id=s.library_id AND location.blob_id=r.blob_id
				AND location.available=TRUE AND source.enabled=TRUE)
			ORDER BY e.position,p.position,r.position,r.id LIMIT 1`), libraryID, targetID).Scan(&recipe.BlobID,
			&recipe.TimestampMS, &recipe.DurationMS)
		recipe.Width, recipe.Height, recipe.Version = 1280, 720, "scene-cover-v1"
	case ArtworkTargetMarker:
		err = database.sql.QueryRowContext(ctx, database.bind(`SELECT r.blob_id,COALESCE(timing.start_ms,m.start_ms)
			FROM scene_markers m JOIN scenes s ON s.id=m.scene_id JOIN editions e ON e.scene_id=s.id
			JOIN presentations p ON p.edition_id=e.id JOIN renditions r ON r.presentation_id=p.id
			LEFT JOIN scene_marker_edition_timings timing ON timing.marker_id=m.id AND timing.edition_id=e.id
			WHERE s.library_id=? AND m.id=? ORDER BY e.position,p.position,r.position,r.id LIMIT 1`),
			libraryID, targetID).Scan(&recipe.BlobID, &recipe.TimestampMS)
		recipe.Width, recipe.Height, recipe.Version = 640, 360, "marker-frame-v2"
	case ArtworkTargetImage:
		err = database.sql.QueryRowContext(ctx, database.bind(`SELECT blob_id FROM catalog_images
			WHERE library_id=? AND id=? AND blob_id IS NOT NULL`), libraryID, targetID).Scan(&recipe.BlobID)
		recipe.Width, recipe.Height, recipe.Version = 640, 640, "image-thumbnail-v1"
	case ArtworkTargetGallery:
		err = database.sql.QueryRowContext(ctx, database.bind(`SELECT image.blob_id FROM catalog_galleries gallery
			JOIN catalog_images image ON image.id=COALESCE(gallery.cover_image_id,
				(SELECT item.image_id FROM gallery_items item WHERE item.gallery_id=gallery.id ORDER BY item.position LIMIT 1))
			WHERE gallery.library_id=? AND gallery.id=? AND image.blob_id IS NOT NULL`), libraryID, targetID).Scan(&recipe.BlobID)
		recipe.Width, recipe.Height, recipe.Version = 640, 640, "gallery-cover-v1"
	case ArtworkTargetPerformer, ArtworkTargetStudio:
		return ArtworkRecipe{}, ErrArtworkNotFound
	default:
		return ArtworkRecipe{}, ErrArtworkInvalid
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ArtworkRecipe{}, ErrArtworkNotFound
	}
	if err != nil {
		return ArtworkRecipe{}, fmt.Errorf("resolve %s artwork recipe: %w", targetKind, err)
	}
	if targetKind == ArtworkTargetScene {
		sampling, err := database.previewSampling(ctx)
		if err != nil {
			return ArtworkRecipe{}, err
		}
		recipe.FrameStartMS = sampling.StartMS(recipe.DurationMS)
	}
	return recipe, nil
}

func validArtworkRole(kind ArtworkTargetKind, role string) bool {
	expected, found := artworkRoles[kind]
	if kind == ArtworkTargetStudio && ArtworkRole(role) == ArtworkRoleMark {
		return true
	}
	if kind == ArtworkTargetScene && ArtworkRole(role) == ArtworkRoleBackdrop {
		return true
	}
	return found && expected == ArtworkRole(role)
}

func (database *Database) artworkTargetExists(ctx context.Context, libraryID string, targetKind ArtworkTargetKind,
	targetID, role string) error {
	libraryID, targetID, role = strings.TrimSpace(libraryID), strings.TrimSpace(targetID), strings.TrimSpace(role)
	if libraryID == "" || targetID == "" || !validArtworkRole(targetKind, role) {
		return ErrArtworkInvalid
	}
	queries := map[ArtworkTargetKind]string{
		ArtworkTargetScene:   `SELECT 1 FROM scenes WHERE library_id=? AND id=?`,
		ArtworkTargetImage:   `SELECT 1 FROM catalog_images WHERE library_id=? AND id=?`,
		ArtworkTargetGallery: `SELECT 1 FROM catalog_galleries WHERE library_id=? AND id=?`,
		ArtworkTargetMarker: `SELECT 1 FROM scene_markers marker JOIN scenes scene ON scene.id=marker.scene_id
			WHERE scene.library_id=? AND marker.id=?`,
		ArtworkTargetPerformer: `SELECT 1 FROM catalog_entities WHERE library_id=? AND id=? AND kind='performer'`,
		ArtworkTargetStudio:    `SELECT 1 FROM catalog_entities WHERE library_id=? AND id=? AND kind='studio'`,
	}
	var exists int
	err := database.sql.QueryRowContext(ctx, database.bind(queries[targetKind]), libraryID, targetID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrArtworkNotFound
	}
	if err != nil {
		return fmt.Errorf("find %s artwork target: %w", targetKind, err)
	}
	return nil
}

func (database *Database) BindArtwork(ctx context.Context, recipe ArtworkRecipe, assetID, selectedBy string) (CatalogArtwork, error) {
	selectedBy = strings.TrimSpace(selectedBy)
	if !validArtworkRole(recipe.TargetKind, recipe.Role) || selectedBy == "" || len(selectedBy) > 191 {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	var assetLibrary, status, assetType string
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT library_id,status,asset_type FROM generated_assets WHERE id=?`),
		assetID).Scan(&assetLibrary, &status, &assetType); errors.Is(err, sql.ErrNoRows) {
		return CatalogArtwork{}, ErrArtworkInvalid
	} else if err != nil {
		return CatalogArtwork{}, fmt.Errorf("find artwork asset: %w", err)
	}
	if assetLibrary != recipe.LibraryID || assetType != "thumbnail" {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	tx, err := database.sql.BeginTx(ctx, database.artworkTransactionOptions())
	if err != nil {
		return CatalogArtwork{}, fmt.Errorf("begin artwork selection: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.lockArtworkTargetTx(ctx, tx, recipe); err != nil {
		return CatalogArtwork{}, err
	}
	if selectedBy == "automatic" {
		var currentVersion, currentSelectedBy, currentStatus string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT binding.recipe_version,binding.selected_by,
			COALESCE(asset.status,'') FROM catalog_artwork_bindings binding
			LEFT JOIN generated_assets asset ON asset.id=binding.asset_id
			WHERE binding.library_id=? AND binding.target_kind=? AND binding.target_id=? AND binding.role=?`),
			recipe.LibraryID, recipe.TargetKind, recipe.TargetID, recipe.Role).Scan(&currentVersion,
			&currentSelectedBy, &currentStatus)
		if err == nil {
			current := ArtworkRecipe{LibraryID: recipe.LibraryID, TargetKind: recipe.TargetKind,
				TargetID: recipe.TargetID, Role: recipe.Role, Version: currentVersion}
			// An agent's artwork whose asset failed is kept no longer: the
			// automatic fallback replaces it. A person's
			// choice is always kept.
			keptProvider := isProviderArtworkRecipe(current) && currentStatus != string(GeneratedAssetFailed)
			if keptProvider || isProtectedArtworkSelection(current, currentSelectedBy) {
				if err := tx.Commit(); err != nil {
					return CatalogArtwork{}, fmt.Errorf("keep selected artwork: %w", err)
				}
				return database.GetArtwork(ctx, recipe.LibraryID, recipe.TargetKind, recipe.TargetID, recipe.Role)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return CatalogArtwork{}, fmt.Errorf("read current artwork binding: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_artwork_bindings
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=?`), recipe.LibraryID, recipe.TargetKind,
		recipe.TargetID, recipe.Role); err != nil {
		return CatalogArtwork{}, fmt.Errorf("replace artwork selection: %w", err)
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_artwork_bindings
		(library_id,target_kind,target_id,role,asset_id,recipe_version,selected_by,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`), recipe.LibraryID, recipe.TargetKind, recipe.TargetID, recipe.Role, assetID,
		recipe.Version, selectedBy, formatTime(now), formatTime(now)); err != nil {
		return CatalogArtwork{}, fmt.Errorf("select artwork: %w", err)
	}
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.artwork", json.RawMessage(`{"operation":"selected"}`)); err != nil {
		return CatalogArtwork{}, err
	}
	if err := tx.Commit(); err != nil {
		return CatalogArtwork{}, fmt.Errorf("commit artwork selection: %w", err)
	}
	return CatalogArtwork{LibraryID: recipe.LibraryID, TargetKind: recipe.TargetKind, TargetID: recipe.TargetID,
		Role: recipe.Role, AssetID: assetID, RecipeVersion: recipe.Version, SelectedBy: selectedBy,
		Status: status, CreatedAt: now, UpdatedAt: now}, nil
}

// BindAutomaticArtwork selects provider artwork ahead of a generated cover.
// A deliberate operator selection stays. A pending provider image never removes
// a cover that is already usable.
func (database *Database) BindAutomaticArtwork(ctx context.Context, recipe ArtworkRecipe,
	assetID, selectedBy string) (CatalogArtwork, error) {
	if !isProviderArtworkRecipe(recipe) {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	return database.retainArtworkCandidate(ctx, recipe, assetID, selectedBy)
}

// RetainArtworkCandidate records an operator-requested replacement without
// discarding the currently usable artwork. Completion promotes the candidate
// only if no newer manual selection superseded the request.
func (database *Database) RetainArtworkCandidate(ctx context.Context, recipe ArtworkRecipe,
	assetID, selectedBy string) (CatalogArtwork, error) {
	if isProviderArtworkRecipe(recipe) {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	return database.retainArtworkCandidate(ctx, recipe, assetID, selectedBy)
}

func (database *Database) retainArtworkCandidate(ctx context.Context, recipe ArtworkRecipe,
	assetID, selectedBy string) (CatalogArtwork, error) {
	selectedBy = strings.TrimSpace(selectedBy)
	if !validArtworkRole(recipe.TargetKind, recipe.Role) || selectedBy == "" || len(selectedBy) > 191 {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	if err := database.artworkTargetExists(ctx, recipe.LibraryID, recipe.TargetKind, recipe.TargetID, recipe.Role); err != nil {
		return CatalogArtwork{}, err
	}
	var assetLibrary, status, assetType string
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT library_id,status,asset_type
		FROM generated_assets WHERE id=?`), assetID).Scan(&assetLibrary, &status, &assetType); errors.Is(err, sql.ErrNoRows) {
		return CatalogArtwork{}, ErrArtworkInvalid
	} else if err != nil {
		return CatalogArtwork{}, fmt.Errorf("find automatic artwork asset: %w", err)
	}
	if assetLibrary != recipe.LibraryID || assetType != "thumbnail" {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	tx, err := database.sql.BeginTx(ctx, database.artworkTransactionOptions())
	if err != nil {
		return CatalogArtwork{}, fmt.Errorf("begin automatic artwork selection: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.lockArtworkTargetTx(ctx, tx, recipe); err != nil {
		return CatalogArtwork{}, err
	}
	priority := strings.TrimSpace(recipe.PriorityKey)
	if priority == "" {
		priority = selectedBy + "/" + assetID
		if !isProviderArtworkRecipe(recipe) {
			priority = "operator/" + assetID
		}
	}
	if len(priority) > 191 {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	requestedAt := formatTime(time.Now().UTC())
	var position any
	if recipe.SourcePosition != nil {
		if *recipe.SourcePosition < 0 || *recipe.SourcePosition >= unknownSourcePosition {
			return CatalogArtwork{}, ErrArtworkInvalid
		}
		position = *recipe.SourcePosition
	}
	// A refresh records the provider's current order; one that does not know
	// it keeps the order already known.
	statement := `INSERT INTO catalog_artwork_candidates
		(library_id,target_kind,target_id,role,priority_key,asset_id,recipe_version,selected_by,requested_at,source_position)
		VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT (library_id,target_kind,target_id,role,priority_key)
		DO UPDATE SET asset_id=excluded.asset_id,recipe_version=excluded.recipe_version,
		selected_by=excluded.selected_by,requested_at=excluded.requested_at,
		source_position=COALESCE(excluded.source_position,catalog_artwork_candidates.source_position)`
	if _, err := tx.ExecContext(ctx, database.bind(statement), recipe.LibraryID, recipe.TargetKind, recipe.TargetID,
		recipe.Role, priority, assetID, recipe.Version, selectedBy, requestedAt, position); err != nil {
		return CatalogArtwork{}, fmt.Errorf("retain artwork candidate: %w", err)
	}
	if err := database.promoteArtworkCandidateTx(ctx, tx, recipe); err != nil {
		return CatalogArtwork{}, err
	}
	if err := tx.Commit(); err != nil {
		return CatalogArtwork{}, fmt.Errorf("commit automatic artwork selection: %w", err)
	}
	return database.GetArtwork(ctx, recipe.LibraryID, recipe.TargetKind, recipe.TargetID, recipe.Role)
}

func (database *Database) SelectArtwork(ctx context.Context, libraryID string, targetKind ArtworkTargetKind,
	targetID, role, assetID, selectedBy string) (CatalogArtwork, error) {
	if err := database.artworkTargetExists(ctx, libraryID, targetKind, targetID, role); err != nil {
		return CatalogArtwork{}, err
	}
	var status, assetType string
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT status,asset_type FROM generated_assets
		WHERE library_id=? AND id=?`), libraryID, strings.TrimSpace(assetID)).Scan(&status, &assetType); err != nil ||
		status != string(GeneratedAssetReady) || assetType != "thumbnail" {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	recipe := ArtworkRecipe{LibraryID: strings.TrimSpace(libraryID), TargetKind: targetKind,
		TargetID: strings.TrimSpace(targetID), Role: strings.TrimSpace(role), Version: ManualArtworkRecipeVersion}
	return database.BindArtwork(ctx, recipe, strings.TrimSpace(assetID), selectedBy)
}

func (database *Database) GetArtwork(ctx context.Context, libraryID string, targetKind ArtworkTargetKind,
	targetID, role string) (CatalogArtwork, error) {
	if err := database.artworkTargetExists(ctx, libraryID, targetKind, targetID, role); err != nil {
		return CatalogArtwork{}, err
	}
	var artwork CatalogArtwork
	var createdAt, updatedAt, parameters string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT binding.library_id,binding.target_kind,
		binding.target_id,binding.role,binding.asset_id,binding.recipe_version,binding.selected_by,asset.status,
		binding.created_at,binding.updated_at,asset.parameters_json,asset.image_tone FROM catalog_artwork_bindings binding
		JOIN generated_assets asset ON asset.id=binding.asset_id
		WHERE binding.library_id=? AND binding.target_kind=? AND binding.target_id=? AND binding.role=?`),
		libraryID, targetKind, targetID, role).Scan(&artwork.LibraryID, &artwork.TargetKind, &artwork.TargetID,
		&artwork.Role, &artwork.AssetID, &artwork.RecipeVersion, &artwork.SelectedBy, &artwork.Status,
		&createdAt, &updatedAt, &parameters, &artwork.Tone)
	if errors.Is(err, sql.ErrNoRows) {
		artwork = CatalogArtwork{LibraryID: libraryID, TargetKind: targetKind, TargetID: targetID, Role: role, Status: "missing"}
		if artwork.Candidates, err = database.listArtworkCandidates(ctx, artwork); err != nil {
			return CatalogArtwork{}, err
		}
		return database.withStudioMarkRejection(ctx, artwork)
	}
	if err != nil {
		return CatalogArtwork{}, fmt.Errorf("get artwork: %w", err)
	}
	var identity thumbnailIdentityParameters
	if err := json.Unmarshal([]byte(parameters), &identity); err == nil {
		artwork.Framing = identity.Framing
	}
	if artwork.CreatedAt, err = parseTime(createdAt); err != nil {
		return CatalogArtwork{}, err
	}
	if artwork.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return CatalogArtwork{}, err
	}
	if artwork.Candidates, err = database.listArtworkCandidates(ctx, artwork); err != nil {
		return CatalogArtwork{}, err
	}
	return database.withStudioMarkRejection(ctx, artwork)
}

// withStudioMarkRejection fills a studio mark's CropRejected.
func (database *Database) withStudioMarkRejection(ctx context.Context, artwork CatalogArtwork) (CatalogArtwork, error) {
	if artwork.TargetKind != ArtworkTargetStudio || artwork.Role != string(ArtworkRoleMark) {
		return artwork, nil
	}
	rejected, err := database.studioMarkCropRejected(ctx, artwork.LibraryID, artwork.TargetID)
	if err != nil {
		return CatalogArtwork{}, err
	}
	artwork.CropRejected = rejected
	return artwork, nil
}

// loadArtworkStatesWith reads the targets' bound artwork in the kind's own
// role (a studio's logo, never its mark).
func (database *Database) loadArtworkStatesWith(ctx context.Context, runner queryContextRunner,
	targetKind ArtworkTargetKind, targetIDs []string) (map[string]*ImageAssetState, error) {
	return database.loadArtworkRoleStatesWith(ctx, runner, targetKind, artworkRoles[targetKind], targetIDs)
}

// loadArtworkRoleStatesWith reads the targets' bound artwork in role.
func (database *Database) loadArtworkRoleStatesWith(ctx context.Context, runner queryContextRunner,
	targetKind ArtworkTargetKind, role ArtworkRole, targetIDs []string) (map[string]*ImageAssetState, error) {
	result := make(map[string]*ImageAssetState, len(targetIDs))
	if len(targetIDs) == 0 {
		return result, nil
	}
	arguments := make([]any, 0, len(targetIDs)+2)
	arguments = append(arguments, targetKind, role)
	for _, targetID := range targetIDs {
		arguments = append(arguments, targetID)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(targetIDs)), ",")
	rows, err := runner.QueryContext(ctx, database.bind(`SELECT binding.target_id,binding.library_id,asset.id,asset.status,
		asset.image_tone FROM catalog_artwork_bindings binding JOIN generated_assets asset ON asset.id=binding.asset_id
		WHERE binding.target_kind=? AND binding.role=? AND binding.target_id IN (`+placeholders+`)`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("load %s artwork states: %w", targetKind, err)
	}
	defer rows.Close()
	for rows.Next() {
		var targetID string
		var state ImageAssetState
		if err := rows.Scan(&targetID, &state.LibraryID, &state.ID, &state.Status, &state.Tone); err != nil {
			return nil, fmt.Errorf("scan %s artwork state: %w", targetKind, err)
		}
		copy := state
		result[targetID] = &copy
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s artwork states: %w", targetKind, err)
	}
	return result, nil
}

func (database *Database) ResetArtwork(ctx context.Context, libraryID string, targetKind ArtworkTargetKind,
	targetID, role string) error {
	if err := database.artworkTargetExists(ctx, libraryID, targetKind, targetID, role); err != nil {
		return err
	}
	tx, err := database.sql.BeginTx(ctx, database.artworkTransactionOptions())
	if err != nil {
		return fmt.Errorf("begin artwork reset: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	recipe := ArtworkRecipe{LibraryID: libraryID, TargetKind: targetKind, TargetID: targetID, Role: role}
	if err := database.lockArtworkTargetTx(ctx, tx, recipe); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_artwork_candidates
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=?
		AND recipe_version NOT IN (`+providerArtworkRecipesSQL+`,'`+DerivedStudioMarkRecipeVersion+`')`),
		libraryID, targetKind, targetID, role); err != nil {
		return fmt.Errorf("release operator artwork candidates: %w", err)
	}
	var candidates int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM catalog_artwork_candidates
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=?`), libraryID, targetKind, targetID, role).Scan(&candidates); err != nil {
		return err
	}
	statement := `DELETE FROM catalog_artwork_bindings WHERE library_id=? AND target_kind=? AND target_id=? AND role=?`
	if candidates > 0 {
		// Release the manual preference, but retain the usable fallback while
		// automatic candidates are still processing (or have failed).
		statement = `UPDATE catalog_artwork_bindings SET recipe_version='automatic-reset-v1',selected_by='system:artwork-reset'
			WHERE library_id=? AND target_kind=? AND target_id=? AND role=?`
	}
	result, err := tx.ExecContext(ctx, database.bind(statement), libraryID, targetKind, targetID, role)
	if err != nil {
		return fmt.Errorf("reset artwork: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read artwork reset count: %w", err)
	}
	if affected > 0 {
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.artwork", json.RawMessage(`{"operation":"reset"}`)); err != nil {
			return err
		}
	}
	if err := database.promoteArtworkCandidateTx(ctx, tx, recipe); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit artwork reset: %w", err)
	}
	return nil
}

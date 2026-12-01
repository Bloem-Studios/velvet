package storage

// Bloem: combining two movies that are copies of one film (e.g. a 720p file and a 1080p remux in one Radarr folder)
// into one movie with two versions. The scanner makes a scene per file; the first copy's TMDB match takes the TMDB
// alias, and upstream then refuses the alias on the second copy (attachSceneIdentityWithTimeTx combines scenes only
// on StashDB/ThePornDB ids), so the second copy never matches. BloemCombineScenes runs upstream's own combine
// (mergeSceneIdentityTx, recorded in scene_identity_merges under the shared TMDB id) on an administrator's request:
// the source's editions, renditions, claims and history move to the canonical scene, which keeps its ids; the source
// stays as a redirect that the catalog lists leave out. Nothing on disk changes.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// bloemCombineNamespace is the identity a combine is recorded under: both scenes must be the one TMDB movie.
const bloemCombineNamespace = "tmdb"

// The reasons a combine is refused (BloemCombineError.Code).
const (
	BloemCombineSceneNotFound   = "combine_scene_not_found"
	BloemCombineSameScene       = "combine_same_scene"
	BloemCombineCanonicalNoTMDB = "combine_canonical_without_tmdb"
	BloemCombineTMDBDiffers     = "combine_tmdb_differs"
	BloemCombineAlreadyCombined = "combine_already_combined"
	BloemCombineTooManyEditions = "combine_too_many_editions"
)

// bloemCombineMaxEditionsAfter caps the editions a combined scene may have.
const bloemCombineMaxEditionsAfter = 50

// BloemCombineError is a combine the rules refuse; Code is one of the BloemCombine* codes.
type BloemCombineError struct{ Code, Message string }

func (err *BloemCombineError) Error() string { return err.Message }

func bloemCombineRefused(code, format string, args ...any) error {
	return &BloemCombineError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// BloemCombineResult is what a combine did, or would do on a dry run.
type BloemCombineResult struct {
	SourceSceneID    string
	CanonicalSceneID string
	TMDBID           string
	EditionsBefore   int // the canonical scene's
	EditionsAfter    int
}

// BloemCombineScenes combines source into canonical, both scenes of libraryID. canonical must hold exactly one
// TMDB alias, and source none or the same one. A dry run does all of it and rolls back.
func (database *Database) BloemCombineScenes(ctx context.Context, libraryID, sourceID, canonicalID string,
	dryRun bool) (BloemCombineResult, error) {
	result := BloemCombineResult{SourceSceneID: sourceID, CanonicalSceneID: canonicalID}
	if err := database.bloemLibraryExists(ctx, libraryID); err != nil {
		return result, err
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("begin scene combine: %w", err)
	}
	// The library's identity lock, as a provider apply takes it, so a match running now waits for the combine.
	finishIdentityApply := database.metadataApplyActivity.begin(libraryID)
	defer func() {
		_ = tx.Rollback()
		finishIdentityApply()
	}()
	if err := database.lockLibraryIdentitiesTx(ctx, tx, libraryID); err != nil {
		return result, err
	}
	for _, id := range []string{sourceID, canonicalID} {
		var sceneLibrary string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT library_id FROM scenes WHERE id=?`), id).Scan(&sceneLibrary)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && sceneLibrary != libraryID) {
			return result, bloemCombineRefused(BloemCombineSceneNotFound, "Scene %s is not in this library.", id)
		}
		if err != nil {
			return result, fmt.Errorf("find scene: %w", err)
		}
	}
	if sourceID == canonicalID {
		return result, bloemCombineRefused(BloemCombineSameScene, "The two scenes are the same scene.")
	}
	resolvedSource, err := database.canonicalSceneIDTx(ctx, tx, sourceID)
	if err != nil {
		return result, err
	}
	resolvedCanonical, err := database.canonicalSceneIDTx(ctx, tx, canonicalID)
	if err != nil {
		return result, err
	}
	if resolvedSource != sourceID || resolvedCanonical != canonicalID {
		if resolvedSource == resolvedCanonical {
			return result, bloemCombineRefused(BloemCombineAlreadyCombined, "The scenes are already combined (into %s).",
				resolvedCanonical)
		}
		merged := canonicalID
		if resolvedSource != sourceID {
			merged = sourceID
		}
		return result, bloemCombineRefused(BloemCombineAlreadyCombined,
			"Scene %s was combined into another scene; name the scene it is now.", merged)
	}
	canonicalTMDB, err := database.bloemSceneAliases(ctx, tx, libraryID, canonicalID)
	if err != nil {
		return result, err
	}
	if len(canonicalTMDB) != 1 {
		return result, bloemCombineRefused(BloemCombineCanonicalNoTMDB,
			"The scene to keep must hold exactly one TMDB id; it holds %d.", len(canonicalTMDB))
	}
	result.TMDBID = canonicalTMDB[0]
	sourceTMDB, err := database.bloemSceneAliases(ctx, tx, libraryID, sourceID)
	if err != nil {
		return result, err
	}
	for _, id := range sourceTMDB {
		if id != result.TMDBID {
			return result, bloemCombineRefused(BloemCombineTMDBDiffers,
				"The scenes are different TMDB movies (%s and %s).", id, result.TMDBID)
		}
	}
	var sourceEditions int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT
		(SELECT COUNT(*) FROM editions WHERE scene_id=?), (SELECT COUNT(*) FROM editions WHERE scene_id=?)`),
		canonicalID, sourceID).Scan(&result.EditionsBefore, &sourceEditions); err != nil {
		return result, fmt.Errorf("count editions: %w", err)
	}
	if result.EditionsBefore+sourceEditions > bloemCombineMaxEditionsAfter {
		return result, bloemCombineRefused(BloemCombineTooManyEditions,
			"The combined scene would have %d editions (at most %d).", result.EditionsBefore+sourceEditions,
			bloemCombineMaxEditionsAfter)
	}
	if err := database.mergeSceneIdentityTx(ctx, tx, sourceID, canonicalID, bloemCombineNamespace,
		result.TMDBID); err != nil {
		return result, err
	}
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM editions WHERE scene_id=?`),
		canonicalID).Scan(&result.EditionsAfter); err != nil {
		return result, fmt.Errorf("count editions: %w", err)
	}
	if dryRun {
		return result, nil
	}
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.scenes",
		json.RawMessage(`{"operation":"update"}`)); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("commit scene combine: %w", err)
	}
	return result, nil
}

// bloemSceneAliases lists the TMDB ids a scene holds in the library.
func (database *Database) bloemSceneAliases(ctx context.Context, tx *sql.Tx, libraryID, sceneID string) ([]string,
	error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT external_id FROM scene_external_aliases
		WHERE library_id=? AND scene_id=? AND namespace=? ORDER BY external_id`), libraryID, sceneID,
		bloemCombineNamespace)
	if err != nil {
		return nil, fmt.Errorf("read scene aliases: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, strings.TrimSpace(id))
	}
	return ids, rows.Err()
}

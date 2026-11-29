package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Older provider studio logos are JPEGs: a transparent
// logo's alpha was flattened, so white lettering vanished on white.
// RegenerateStudioLogos remakes each one as a PNG from the provider image
// Core already stores (never fetched again), and swaps it in through the
// artwork candidates: the JPEG stays bound until its PNG is ready, so a
// studio never shows a broken image, and a PNG that fails leaves the JPEG.

// studioLogoRegenerationBatch is how many legacy logo candidates one pass
// moves to the PNG recipe.
const studioLogoRegenerationBatch = 250

// studioLogoRegenerationCursorSetting records how far an unfinished pass got,
// so a stopped pass resumes after its last committed candidate.
const studioLogoRegenerationCursorSetting = "studio_logo_regeneration_cursor"

// StudioLogoRegeneration is what one RegenerateStudioLogos pass did.
type StudioLogoRegeneration struct {
	// Requested is how many legacy candidates now wait for, or already
	// have, their PNG; each is bound once its PNG is ready.
	Requested int
	// Protected is how many were left because a person chose the studio's
	// logo themselves.
	Protected int
	// Unavailable is how many were left because their stored provider image
	// has no readable copy; they keep the JPEG and are tried again later.
	Unavailable int
	// Finished reports that the pass reached the last legacy candidate.
	Finished bool
	// MarksRequested is how many stored square provider images were made
	// their studio's mark candidate.
	MarksRequested int
}

type studioLogoRegenerationCursor struct {
	LibraryID   string `json:"libraryId"`
	TargetID    string `json:"targetId"`
	PriorityKey string `json:"priorityKey"`
}

type legacyStudioLogoCandidate struct {
	studioLogoRegenerationCursor
	assetID, blobID string
}

// protectedStudioLogoBindingSQL matches a studio logo a person chose: the
// manual recipe, or a selection not made by the system.
const protectedStudioLogoBindingSQL = `(b.recipe_version='` + manualArtworkRecipeVersion + `'
	OR (b.selected_by NOT LIKE 'system:%' AND b.selected_by<>'automatic'))`

// RegenerateStudioLogos moves up to limit legacy provider studio logo
// candidates (provider-studio-logo-v1) to ProviderStudioLogoRecipeVersion,
// in the order of their target, starting after the recorded cursor. Each
// candidate is one short transaction that also records the cursor, so a
// pass stopped by ctx or a restart resumes where it stopped; reaching the
// end clears the cursor. A studio whose logo a person chose is left as it
// is. Moving a candidate only requests its PNG, a background generated
// asset job; the job's completion binds it. With nothing left to move, a
// pass reads one empty page and writes nothing. The same pass makes marks
// from stored square studio images (bindStoredSquareStudioMarks).
func (database *Database) RegenerateStudioLogos(ctx context.Context, limit int) (StudioLogoRegeneration, error) {
	if limit < 1 {
		limit = studioLogoRegenerationBatch
	}
	var result StudioLogoRegeneration
	cursor, err := database.studioLogoRegenerationCursor(ctx)
	if err != nil {
		return result, err
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT c.library_id,c.target_id,c.priority_key,
		c.asset_id,a.blob_id FROM catalog_artwork_candidates c JOIN generated_assets a ON a.id=c.asset_id
		WHERE c.target_kind=? AND c.role=? AND c.recipe_version=? AND c.selected_by LIKE 'system:%'
		AND (c.library_id,c.target_id,c.priority_key) > (?,?,?)
		AND NOT EXISTS (SELECT 1 FROM catalog_artwork_bindings b WHERE b.library_id=c.library_id
			AND b.target_kind=c.target_kind AND b.target_id=c.target_id AND b.role=c.role
			AND `+protectedStudioLogoBindingSQL+`)
		ORDER BY c.library_id,c.target_id,c.priority_key LIMIT ?`), ArtworkTargetStudio, ArtworkRoleLogo,
		legacyProviderStudioLogoRecipeVersion, cursor.LibraryID, cursor.TargetID, cursor.PriorityKey, limit)
	if err != nil {
		return result, fmt.Errorf("list legacy studio logos: %w", err)
	}
	var page []legacyStudioLogoCandidate
	for rows.Next() {
		var candidate legacyStudioLogoCandidate
		if err := rows.Scan(&candidate.LibraryID, &candidate.TargetID, &candidate.PriorityKey,
			&candidate.assetID, &candidate.blobID); err != nil {
			_ = rows.Close()
			return result, fmt.Errorf("scan legacy studio logo: %w", err)
		}
		page = append(page, candidate)
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return result, fmt.Errorf("iterate legacy studio logos: %w", err)
	}
	// Each candidate runs to its commit or rollback; ctx is checked between
	// them, never inside one.
	work := context.WithoutCancel(ctx)
	for _, candidate := range page {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		outcome, err := database.regenerateStudioLogoCandidate(work, candidate)
		if err != nil {
			return result, err
		}
		switch outcome {
		case studioLogoRequested:
			result.Requested++
		case studioLogoProtected:
			result.Protected++
		case studioLogoUnavailable:
			result.Unavailable++
		}
	}
	if len(page) < limit {
		if _, err := database.sql.ExecContext(work, database.bind(`DELETE FROM server_settings WHERE key=?`),
			studioLogoRegenerationCursorSetting); err != nil {
			return result, fmt.Errorf("clear studio logo regeneration cursor: %w", err)
		}
		result.Finished = true
	}
	// Marks follow the logos: a square image among a studio's
	// stored logo images becomes its mark, from the bytes Core already has.
	// Cut emblems need the logo's pixels and come from DeriveStudioMarks.
	if result.MarksRequested, err = database.bindStoredSquareStudioMarks(ctx, limit); err != nil {
		return result, err
	}
	return result, nil
}

type studioLogoOutcome int

const (
	studioLogoRequested studioLogoOutcome = iota
	studioLogoProtected
	studioLogoUnavailable
	// studioLogoGone is a studio removed while the pass ran.
	studioLogoGone
)

// regenerateStudioLogoCandidate requests candidate's PNG from the stored
// provider image and points the candidate at it, then lets the target's
// binding follow the candidate rules: the JPEG stays bound while the PNG is
// pending, and the PNG's completion binds it.
func (database *Database) regenerateStudioLogoCandidate(ctx context.Context,
	candidate legacyStudioLogoCandidate) (studioLogoOutcome, error) {
	asset, _, _, err := database.RequestThumbnail(ctx, candidate.LibraryID, candidate.blobID,
		"provider-studio-logo-regenerate/"+candidate.blobID, ProviderStudioLogoThumbnail(false))
	if errors.Is(err, ErrGeneratedAssetNotFound) {
		// No readable copy of the stored image: the JPEG stays, and the
		// next pass tries again.
		return studioLogoUnavailable, database.writeStudioLogoRegenerationCursor(ctx, database.sql,
			candidate.studioLogoRegenerationCursor)
	}
	if err != nil {
		return 0, fmt.Errorf("request studio logo PNG: %w", err)
	}
	tx, err := database.sql.BeginTx(ctx, database.artworkTransactionOptions())
	if err != nil {
		return 0, fmt.Errorf("begin studio logo regeneration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	target := ArtworkRecipe{LibraryID: candidate.LibraryID, TargetKind: ArtworkTargetStudio,
		TargetID: candidate.TargetID, Role: string(ArtworkRoleLogo)}
	if err := database.lockArtworkTargetTx(ctx, tx, target); err != nil && !errors.Is(err, ErrArtworkNotFound) {
		return 0, err
	} else if err != nil {
		// The studio was removed meanwhile; its candidates went with it.
		return studioLogoGone, commitStudioLogoCursor(ctx, database, tx, candidate)
	}
	// A person may have chosen the logo since the page was read.
	var protected bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM catalog_artwork_bindings b
		WHERE b.library_id=? AND b.target_kind=? AND b.target_id=? AND b.role=? AND `+protectedStudioLogoBindingSQL+`)`),
		target.LibraryID, target.TargetKind, target.TargetID, target.Role).Scan(&protected); err != nil {
		return 0, fmt.Errorf("read studio logo choice: %w", err)
	}
	if protected {
		return studioLogoProtected, commitStudioLogoCursor(ctx, database, tx, candidate)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_artwork_candidates SET asset_id=?,recipe_version=?
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=? AND priority_key=? AND asset_id=?
		AND recipe_version=?`), asset.ID, ProviderStudioLogoRecipeVersion, target.LibraryID, target.TargetKind,
		target.TargetID, target.Role, candidate.PriorityKey, candidate.assetID,
		legacyProviderStudioLogoRecipeVersion); err != nil {
		return 0, fmt.Errorf("move studio logo candidate to PNG: %w", err)
	}
	// A PNG that is already ready (another studio shares the image) is bound
	// now; a pending one leaves the ready JPEG bound until it completes.
	if err := database.promoteArtworkCandidateTx(ctx, tx, target); err != nil {
		return 0, err
	}
	return studioLogoRequested, commitStudioLogoCursor(ctx, database, tx, candidate)
}

func commitStudioLogoCursor(ctx context.Context, database *Database, tx *sql.Tx,
	candidate legacyStudioLogoCandidate) error {
	if err := database.writeStudioLogoRegenerationCursor(ctx, tx, candidate.studioLogoRegenerationCursor); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit studio logo regeneration: %w", err)
	}
	return nil
}

type studioLogoCursorWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (database *Database) writeStudioLogoRegenerationCursor(ctx context.Context, runner studioLogoCursorWriter,
	cursor studioLogoRegenerationCursor) error {
	value, err := json.Marshal(cursor)
	if err != nil {
		return fmt.Errorf("encode studio logo regeneration cursor: %w", err)
	}
	if _, err := runner.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at)
		VALUES (?,?,?) ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`),
		studioLogoRegenerationCursorSetting, string(value), formatTime(time.Now().UTC())); err != nil {
		return fmt.Errorf("record studio logo regeneration progress: %w", err)
	}
	return nil
}

func (database *Database) studioLogoRegenerationCursor(ctx context.Context) (studioLogoRegenerationCursor, error) {
	var value string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT value FROM server_settings WHERE key=?`),
		studioLogoRegenerationCursorSetting).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return studioLogoRegenerationCursor{}, nil
	}
	if err != nil {
		return studioLogoRegenerationCursor{}, fmt.Errorf("read studio logo regeneration cursor: %w", err)
	}
	var cursor studioLogoRegenerationCursor
	if json.Unmarshal([]byte(value), &cursor) != nil {
		// An unreadable cursor restarts the pass; moving a candidate twice
		// is not possible, so only time is lost.
		return studioLogoRegenerationCursor{}, nil
	}
	return cursor, nil
}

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

// A studio's square mark is artwork in the studio's mark role,
// for chips and small tiles where a wide logo shrinks to illegible lines. In
// order, a studio's mark is:
//
//  1. a provider's own square image (ProviderStudioMarkRecipeVersion), routed
//     to the mark by its declared size when the provider's image set is
//     imported, or found among the studio's stored logo images by
//     RegenerateStudioLogos;
//  2. otherwise an emblem Velvet cuts from the studio's bound logo
//     (DerivedStudioMarkRecipeVersion), when the logo's alpha shows a part
//     clearly apart from its wordmark. DeriveStudioMarks looks at each bound
//     logo once, in the background, and an administrator may reject the
//     cut; a rejection holds until it is undone;
//  3. otherwise nothing: clients letterbox the logo or draw a monogram.
//
// The ranking (mainImageOrderSQL) and the protection of a person's choice
// are the logo's: a provider's image ranks before Velvet's own cut, and a
// transparent one first.

// derivedStudioMarkPriorityKey is the one candidate key of a studio's cut
// emblem, so a new logo's emblem replaces the old logo's.
const derivedStudioMarkPriorityKey = "derived/emblem"

// derivedStudioMarkSelectedBy is the system actor of a cut emblem.
const derivedStudioMarkSelectedBy = "system:studio-mark"

// studioMarkBatch bounds the studios one pass of DeriveStudioMarks, or the
// stored square images one pass of RegenerateStudioLogos, works through, and
// so announces one catalog change for.
const studioMarkBatch = 250

// StudioMarkCropWork is one studio whose bound logo has not been looked at
// for an emblem since it was bound.
type StudioMarkCropWork struct {
	LibraryID, StudioID string
	// LogoAssetID and LogoStorageKey are the bound logo's PNG; LogoBlobID is
	// the source image it was made from, which a cut is made from too.
	LogoAssetID, LogoStorageKey, LogoBlobID string
	// SourceWidth and SourceHeight are the source image's size, zero when
	// it is not known.
	SourceWidth, SourceHeight int64
}

// StudioMarkCropMeasure looks at work's logo and answers the emblem to cut,
// as fractions of the logo, or nil when the logo has none.
type StudioMarkCropMeasure func(context.Context, StudioMarkCropWork) (*ImageCrop, error)

// StudioMarkDerivation is what one DeriveStudioMarks pass did.
type StudioMarkDerivation struct {
	// Checked is how many studios' logos were looked at.
	Checked int
	// Cut is how many of them have an emblem now cut, or waiting to be.
	Cut int
	// Unreadable is how many logos could not be read; they count as having
	// no emblem until the studio's logo changes.
	Unreadable int
	// Changed is how many studios' marks changed binding; the pass
	// announced one catalog change for them.
	Changed int
	// Finished reports that no studio is left to look at.
	Finished bool
}

// DeriveStudioMarks looks for an emblem in up to limit studios' bound PNG
// logos that it has not looked at yet, skipping studios whose cut an
// administrator rejected. A logo with an emblem gets a derived mark
// candidate, a background PNG job cut from the logo's source; one without
// drops a cut made from an earlier logo. Each studio is one short
// transaction; the pass then announces one catalog change for every binding
// it changed, never one per studio. A studio is looked at once per bound
// logo, so the pass resumes where it stopped, and with nothing left it reads
// one empty page and writes nothing.
func (database *Database) DeriveStudioMarks(ctx context.Context, limit int,
	measure StudioMarkCropMeasure) (StudioMarkDerivation, error) {
	if limit < 1 {
		limit = studioMarkBatch
	}
	var result StudioMarkDerivation
	// Each studio is one bounded unit (beginBoundedTx, boundedWork): a stop
	// does not cut it off, its deadline and lock and statement timeouts end
	// it, and ctx is checked between studios. A unit that runs out rolls back
	// and ends the pass; the next pass resumes, as the studio was not marked
	// looked at.
	// A cut belongs to the logo it was cut from: once that logo is no longer
	// bound (replaced by an upload, by a logo that cannot be measured, or
	// removed), the cut goes, whatever the new logo is.
	dropped, err := database.dropStaleStudioMarkCuts(ctx, limit)
	if err != nil {
		return result, err
	}
	result.Changed += dropped
	page, err := database.listStudioMarkCropWork(ctx, limit)
	if err != nil {
		return result, err
	}
	for _, item := range page {
		if err := ctx.Err(); err != nil {
			break
		}
		crop, measureErr := measure(ctx, item)
		if measureErr != nil {
			if ctx.Err() != nil {
				break
			}
			result.Unreadable++
			crop = nil
		}
		cut, changed, err := database.recordStudioMarkCrop(ctx, item, crop)
		if err != nil {
			return result, err
		}
		result.Checked++
		if cut {
			result.Cut++
		}
		if changed {
			result.Changed++
		}
	}
	// One announcement for every change recorded since the last one,
	// including a pass that stopped before announcing.
	if err := database.announceStudioMarks(ctx, studioMarksDerived); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	result.Finished = len(page) < limit
	return result, nil
}

// staleStudioMarkCutSQL holds for a studio's cut emblem c when no crop check
// of the studio's currently bound logo made it: the logo it was cut from is
// no longer the studio's logo.
const staleStudioMarkCutSQL = `c.target_kind='` + string(ArtworkTargetStudio) + `' AND c.role='` +
	string(ArtworkRoleMark) + `' AND c.recipe_version='` + DerivedStudioMarkRecipeVersion + `'
	AND NOT EXISTS (SELECT 1 FROM studio_mark_crop_checks k JOIN catalog_artwork_bindings b
		ON b.library_id=k.library_id AND b.target_kind='` + string(ArtworkTargetStudio) + `' AND b.target_id=k.studio_id
		AND b.role='` + string(ArtworkRoleLogo) + `' AND b.asset_id=k.logo_asset_id
		WHERE k.library_id=c.library_id AND k.studio_id=c.target_id AND k.crop_json<>'')`

// dropStaleStudioMarkCuts removes up to limit studios' cut emblems whose logo
// is no longer bound, each in one short transaction that locks the studio and
// checks again, and reports how many mark bindings changed. Each change
// records its announcement (noteStudioMarksChangedTx); the pass that calls it
// announces once.
func (database *Database) dropStaleStudioMarkCuts(ctx context.Context, limit int) (int, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT DISTINCT c.library_id,c.target_id
		FROM catalog_artwork_candidates c WHERE `+staleStudioMarkCutSQL+` ORDER BY c.library_id,c.target_id LIMIT ?`),
		limit)
	if err != nil {
		return 0, fmt.Errorf("list stale studio mark cuts: %w", err)
	}
	type studio struct{ libraryID, studioID string }
	stale := []studio{}
	for rows.Next() {
		var item studio
		if err := rows.Scan(&item.libraryID, &item.studioID); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan stale studio mark cut: %w", err)
		}
		stale = append(stale, item)
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, fmt.Errorf("iterate stale studio mark cuts: %w", err)
	}
	changed := 0
	for _, item := range stale {
		if ctx.Err() != nil {
			break
		}
		moved, err := database.dropStaleStudioMarkCut(ctx, item.libraryID, item.studioID)
		if err != nil {
			return changed, err
		}
		if moved {
			changed++
		}
	}
	return changed, nil
}

// dropStaleStudioMarkCut is one bounded unit (beginBoundedTx).
func (database *Database) dropStaleStudioMarkCut(ctx context.Context, libraryID, studioID string) (bool, error) {
	tx, ctx, release, err := database.beginBoundedTx(ctx, "stale studio mark cut", database.artworkTransactionOptions())
	if err != nil {
		return false, err
	}
	defer release()
	target := ArtworkRecipe{LibraryID: libraryID, TargetKind: ArtworkTargetStudio, TargetID: studioID,
		Role: string(ArtworkRoleMark)}
	if err := database.lockArtworkTargetTx(ctx, tx, target); errors.Is(err, ErrArtworkNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var stillStale bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM catalog_artwork_candidates c
		WHERE c.library_id=? AND c.target_id=? AND `+staleStudioMarkCutSQL+`)`), libraryID, studioID).
		Scan(&stillStale); err != nil {
		return false, fmt.Errorf("check stale studio mark cut: %w", err)
	}
	if !stillStale {
		return false, tx.Commit()
	}
	changed, err := database.dropDerivedStudioMarkTx(ctx, tx, target)
	if err != nil {
		return false, err
	}
	if err := database.noteStudioMarksChangedTx(ctx, tx, studioMarksDerived, changed); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit stale studio mark cut: %w", err)
	}
	return changed, nil
}

// providerStudioLogoRecipesSQL lists the provider studio logo recipes.
const providerStudioLogoRecipesSQL = `'` + ProviderStudioLogoRecipeVersion + `','` +
	legacyProviderStudioLogoRecipeVersion + `'`

// retireStudioLogoCandidatesTx removes the studio's automatic provider logo
// candidates under priorityKeys, images that are its mark now that its
// provider also sends a wide logo, and ranks its logo again. A
// person's choice of logo is a binding, not a candidate, and is kept. It
// reports whether the logo binding changed; it announces nothing. Caller holds
// the studio's lock.
func (database *Database) retireStudioLogoCandidatesTx(ctx context.Context, tx *sql.Tx, libraryID, studioID string,
	priorityKeys []string) (bool, error) {
	if len(priorityKeys) == 0 {
		return false, nil
	}
	args := []any{libraryID, ArtworkTargetStudio, studioID, ArtworkRoleLogo}
	for _, key := range priorityKeys {
		args = append(args, key)
	}
	result, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_artwork_candidates
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=? AND recipe_version IN (`+
		providerStudioLogoRecipesSQL+`) AND selected_by LIKE 'system:%' AND priority_key IN (`+
		sqlPlaceholders(len(priorityKeys))+`)`), args...)
	if err != nil {
		return false, fmt.Errorf("retire square studio logo candidates: %w", err)
	}
	if removed, err := result.RowsAffected(); err != nil || removed == 0 {
		return false, err
	}
	logo := ArtworkRecipe{LibraryID: libraryID, TargetKind: ArtworkTargetStudio, TargetID: studioID,
		Role: string(ArtworkRoleLogo)}
	return database.rankStudioMarkTx(ctx, tx, logo)
}

// RetireStudioLogoCandidates removes the studio's automatic logo candidates for
// square images that are now only its mark, because the provider's set also
// has a wide image, and ranks the logo again, announcing one catalog change if
// the logo binding changed.
func (database *Database) RetireStudioLogoCandidates(ctx context.Context, libraryID, studioID string,
	priorityKeys []string) error {
	if len(priorityKeys) == 0 {
		return nil
	}
	tx, err := database.sql.BeginTx(ctx, database.artworkTransactionOptions())
	if err != nil {
		return fmt.Errorf("begin square studio logo retirement: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	logo := ArtworkRecipe{LibraryID: libraryID, TargetKind: ArtworkTargetStudio, TargetID: studioID,
		Role: string(ArtworkRoleLogo)}
	if err := database.lockArtworkTargetTx(ctx, tx, logo); errors.Is(err, ErrArtworkNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	changed, err := database.retireStudioLogoCandidatesTx(ctx, tx, libraryID, studioID, priorityKeys)
	if err != nil {
		return err
	}
	if changed {
		payload, _ := json.Marshal(map[string]string{"operation": "studio_marks_logo_retired"})
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.artwork", payload); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit square studio logo retirement: %w", err)
	}
	return nil
}

// listStudioMarkCropWork lists studios whose bound logo is a ready PNG not
// yet looked at for an emblem, and whose cut no administrator rejected.
func (database *Database) listStudioMarkCropWork(ctx context.Context, limit int) ([]StudioMarkCropWork, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT b.library_id,b.target_id,a.id,
		COALESCE(a.storage_key,''),a.blob_id,
		COALESCE((SELECT MAX(i.width) FROM catalog_images i WHERE i.blob_id=a.blob_id AND i.library_id=b.library_id),0),
		COALESCE((SELECT MAX(i.height) FROM catalog_images i WHERE i.blob_id=a.blob_id AND i.library_id=b.library_id),0)
		FROM catalog_artwork_bindings b JOIN generated_assets a ON a.id=b.asset_id
		WHERE b.target_kind=? AND b.role=? AND a.status=? AND a.asset_type='thumbnail'
		AND a.parameters_json LIKE '%"format":"png"%'
		AND NOT EXISTS (SELECT 1 FROM studio_mark_crop_rejections r
			WHERE r.library_id=b.library_id AND r.studio_id=b.target_id)
		AND NOT EXISTS (SELECT 1 FROM studio_mark_crop_checks c
			WHERE c.library_id=b.library_id AND c.studio_id=b.target_id AND c.logo_asset_id=b.asset_id)
		ORDER BY b.library_id,b.target_id LIMIT ?`), ArtworkTargetStudio, ArtworkRoleLogo, GeneratedAssetReady, limit)
	if err != nil {
		return nil, fmt.Errorf("list studio logos to look for an emblem: %w", err)
	}
	defer rows.Close()
	page := []StudioMarkCropWork{}
	for rows.Next() {
		var item StudioMarkCropWork
		if err := rows.Scan(&item.LibraryID, &item.StudioID, &item.LogoAssetID, &item.LogoStorageKey,
			&item.LogoBlobID, &item.SourceWidth, &item.SourceHeight); err != nil {
			return nil, fmt.Errorf("scan studio logo to look for an emblem: %w", err)
		}
		page = append(page, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate studio logos to look for an emblem: %w", err)
	}
	return page, nil
}

// recordStudioMarkCrop records that item's logo was looked at, and makes
// or drops its studio's cut emblem. It reports whether an emblem is cut and
// whether the studio's mark binding changed. A change records its
// announcement in its transaction (noteStudioMarksChangedTx); the pass
// announces once.
func (database *Database) recordStudioMarkCrop(ctx context.Context, item StudioMarkCropWork,
	crop *ImageCrop) (bool, bool, error) {
	var asset GeneratedAsset
	if crop != nil {
		if !crop.Valid() {
			crop = nil
		} else {
			request, cancelRequest := boundedWork(ctx)
			requested, _, _, err := database.RequestThumbnail(request, item.LibraryID, item.LogoBlobID,
				"derived-studio-mark/"+item.StudioID+"/"+item.LogoAssetID, DerivedStudioMarkThumbnail(*crop))
			cancelRequest()
			if errors.Is(err, ErrGeneratedAssetNotFound) {
				// The logo's source has no readable copy: nothing can be
				// cut until the studio's logo changes.
				crop = nil
			} else if err != nil {
				return false, false, fmt.Errorf("request studio mark cut: %w", err)
			} else {
				asset = requested
			}
		}
	}
	tx, ctx, release, err := database.beginBoundedTx(ctx, "studio mark cut", database.artworkTransactionOptions())
	if err != nil {
		return false, false, err
	}
	defer release()
	target := ArtworkRecipe{LibraryID: item.LibraryID, TargetKind: ArtworkTargetStudio, TargetID: item.StudioID,
		Role: string(ArtworkRoleMark)}
	if err := database.lockArtworkTargetTx(ctx, tx, target); errors.Is(err, ErrArtworkNotFound) {
		// The studio was removed meanwhile.
		return false, false, nil
	} else if err != nil {
		return false, false, err
	}
	// The logo may have changed, or the cut been rejected, since the page
	// was read: the next pass looks at the new logo, and a rejection wins.
	var logoAssetID string
	var rejected bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COALESCE((SELECT asset_id FROM catalog_artwork_bindings
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=?),''),
		EXISTS (SELECT 1 FROM studio_mark_crop_rejections WHERE library_id=? AND studio_id=?)`),
		item.LibraryID, ArtworkTargetStudio, item.StudioID, ArtworkRoleLogo, item.LibraryID,
		item.StudioID).Scan(&logoAssetID, &rejected); err != nil {
		return false, false, fmt.Errorf("read studio logo for its mark: %w", err)
	}
	if logoAssetID != item.LogoAssetID || rejected {
		return false, false, tx.Commit()
	}
	cropJSON := ""
	if crop != nil {
		encoded, _ := json.Marshal(crop)
		cropJSON = string(encoded)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO studio_mark_crop_checks
		(library_id,studio_id,logo_asset_id,crop_json,checked_at) VALUES (?,?,?,?,?)
		ON CONFLICT (library_id,studio_id) DO UPDATE SET logo_asset_id=excluded.logo_asset_id,
		crop_json=excluded.crop_json,checked_at=excluded.checked_at`), item.LibraryID, item.StudioID,
		item.LogoAssetID, cropJSON, formatTime(time.Now().UTC())); err != nil {
		return false, false, fmt.Errorf("record studio logo emblem check: %w", err)
	}
	var changed bool
	if crop == nil {
		changed, err = database.dropDerivedStudioMarkTx(ctx, tx, target)
		if err != nil {
			return false, false, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_artwork_candidates
			(library_id,target_kind,target_id,role,priority_key,asset_id,recipe_version,selected_by,requested_at)
			VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT (library_id,target_kind,target_id,role,priority_key)
			DO UPDATE SET asset_id=excluded.asset_id,recipe_version=excluded.recipe_version,
			selected_by=excluded.selected_by,requested_at=excluded.requested_at`), target.LibraryID, target.TargetKind,
			target.TargetID, target.Role, derivedStudioMarkPriorityKey, asset.ID, DerivedStudioMarkRecipeVersion,
			derivedStudioMarkSelectedBy, formatTime(time.Now().UTC())); err != nil {
			return false, false, fmt.Errorf("record studio mark cut candidate: %w", err)
		}
		if changed, err = database.rankStudioMarkTx(ctx, tx, target); err != nil {
			return false, false, err
		}
	}
	if err := database.noteStudioMarksChangedTx(ctx, tx, studioMarksDerived, changed); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, fmt.Errorf("commit studio mark cut: %w", err)
	}
	return crop != nil, changed, nil
}

// rankStudioMarkTx binds the studio's best mark candidate and reports whether
// the binding changed; it announces nothing.
func (database *Database) rankStudioMarkTx(ctx context.Context, tx *sql.Tx, target ArtworkRecipe) (bool, error) {
	ranks, err := database.mainImageProviderRanksTx(ctx, tx, target.LibraryID)
	if err != nil {
		return false, err
	}
	return database.rankArtworkCandidatesTx(ctx, tx, target, ranks)
}

// dropDerivedStudioMarkTx removes the studio's cut emblem: its candidate and,
// when it is bound, its binding, so the next best mark (a provider's square
// image) or none takes its place. A person's choice of mark is kept. It
// reports whether the binding changed; it announces nothing.
func (database *Database) dropDerivedStudioMarkTx(ctx context.Context, tx *sql.Tx, target ArtworkRecipe) (bool, error) {
	args := []any{target.LibraryID, target.TargetKind, target.TargetID, target.Role}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_artwork_candidates
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=? AND recipe_version=?`),
		append(args, DerivedStudioMarkRecipeVersion)...); err != nil {
		return false, fmt.Errorf("remove studio mark cut candidate: %w", err)
	}
	result, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_artwork_bindings
		WHERE library_id=? AND target_kind=? AND target_id=? AND role=? AND recipe_version=?`),
		append(args, DerivedStudioMarkRecipeVersion)...)
	if err != nil {
		return false, fmt.Errorf("remove studio mark cut: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count removed studio mark cut: %w", err)
	}
	ranked, err := database.rankStudioMarkTx(ctx, tx, target)
	if err != nil {
		return false, err
	}
	return removed > 0 || ranked, nil
}

// The studio mark passes change one studio per transaction and announce once
// per pass. So that a change is never committed without its
// announcement, each studio's transaction that changed a binding records a
// pending announcement for its pass, a server_settings row under
// studioMarksAnnouncementPending plus the pass's operation, and the pass
// announces by deleting that row and enqueuing the catalog event in one
// transaction. A pass that stopped before announcing, a crash included,
// leaves the row, and the next pass announces it.
const (
	studioMarksAnnouncementPending = "studio_marks_announcement_pending:"
	studioMarksDerived             = "derived"
	studioMarksStoredSquare        = "stored_square"
)

// noteStudioMarksChangedTx records, in the transaction of the change, that
// operation's pass has a change to announce, when changed.
func (database *Database) noteStudioMarksChangedTx(ctx context.Context, tx *sql.Tx, operation string,
	changed bool) error {
	if !changed {
		return nil
	}
	now := formatTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at)
		VALUES (?,?,?) ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`),
		studioMarksAnnouncementPending+operation, now, now); err != nil {
		return fmt.Errorf("record studio mark announcement: %w", err)
	}
	return nil
}

// announceStudioMarks announces operation's recorded changes once: it takes
// the pending announcement and enqueues one catalog event in the same
// transaction. With none recorded it writes nothing.
func (database *Database) announceStudioMarks(ctx context.Context, operation string) error {
	tx, ctx, release, err := database.beginBoundedTx(ctx, "studio mark announcement", nil)
	if err != nil {
		return err
	}
	defer release()
	result, err := tx.ExecContext(ctx, database.bind(`DELETE FROM server_settings WHERE key=?`),
		studioMarksAnnouncementPending+operation)
	if err != nil {
		return fmt.Errorf("take studio mark announcement: %w", err)
	}
	if taken, err := result.RowsAffected(); err != nil {
		return fmt.Errorf("take studio mark announcement: %w", err)
	} else if taken == 0 {
		return nil
	}
	payload, _ := json.Marshal(map[string]string{"operation": "studio_marks_" + operation})
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.artwork", payload); err != nil {
		return fmt.Errorf("announce studio marks: %w", err)
	}
	return tx.Commit()
}

// RejectStudioMarkCrop records an administrator's rejection of the studio's
// cut emblem and removes it, so the studio's mark falls back to a provider's
// square image or none. The rejection is the studio's, whatever its logo:
// no later pass, refresh or regeneration cuts an emblem for it again until
// UndoStudioMarkCropRejection. Rejecting twice is the same as once.
func (database *Database) RejectStudioMarkCrop(ctx context.Context, libraryID, studioID,
	actor string) (CatalogArtwork, error) {
	libraryID, studioID, actor = strings.TrimSpace(libraryID), strings.TrimSpace(studioID), strings.TrimSpace(actor)
	if actor == "" || len(actor) > 191 {
		return CatalogArtwork{}, ErrArtworkInvalid
	}
	if err := database.artworkTargetExists(ctx, libraryID, ArtworkTargetStudio, studioID,
		string(ArtworkRoleMark)); err != nil {
		return CatalogArtwork{}, err
	}
	tx, err := database.sql.BeginTx(ctx, database.artworkTransactionOptions())
	if err != nil {
		return CatalogArtwork{}, fmt.Errorf("begin studio mark rejection: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	target := ArtworkRecipe{LibraryID: libraryID, TargetKind: ArtworkTargetStudio, TargetID: studioID,
		Role: string(ArtworkRoleMark)}
	if err := database.lockArtworkTargetTx(ctx, tx, target); err != nil {
		return CatalogArtwork{}, err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO studio_mark_crop_rejections
		(library_id,studio_id,rejected_by,rejected_at) VALUES (?,?,?,?)
		ON CONFLICT (library_id,studio_id) DO NOTHING`), libraryID, studioID, actor,
		formatTime(time.Now().UTC())); err != nil {
		return CatalogArtwork{}, fmt.Errorf("record studio mark rejection: %w", err)
	}
	changed, err := database.dropDerivedStudioMarkTx(ctx, tx, target)
	if err != nil {
		return CatalogArtwork{}, err
	}
	if changed {
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.artwork",
			json.RawMessage(`{"operation":"studio_mark_rejected"}`)); err != nil {
			return CatalogArtwork{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return CatalogArtwork{}, fmt.Errorf("commit studio mark rejection: %w", err)
	}
	return database.GetArtwork(ctx, libraryID, ArtworkTargetStudio, studioID, string(ArtworkRoleMark))
}

// UndoStudioMarkCropRejection removes the studio's rejection and forgets
// that its logo was looked at, so the next DeriveStudioMarks pass may cut
// its emblem again. Undoing without a rejection changes nothing.
func (database *Database) UndoStudioMarkCropRejection(ctx context.Context, libraryID,
	studioID string) (CatalogArtwork, error) {
	libraryID, studioID = strings.TrimSpace(libraryID), strings.TrimSpace(studioID)
	if err := database.artworkTargetExists(ctx, libraryID, ArtworkTargetStudio, studioID,
		string(ArtworkRoleMark)); err != nil {
		return CatalogArtwork{}, err
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return CatalogArtwork{}, fmt.Errorf("begin studio mark rejection undo: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, database.bind(`DELETE FROM studio_mark_crop_rejections
		WHERE library_id=? AND studio_id=?`), libraryID, studioID)
	if err != nil {
		return CatalogArtwork{}, fmt.Errorf("remove studio mark rejection: %w", err)
	}
	if removed, err := result.RowsAffected(); err != nil {
		return CatalogArtwork{}, fmt.Errorf("count removed studio mark rejection: %w", err)
	} else if removed > 0 {
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM studio_mark_crop_checks
			WHERE library_id=? AND studio_id=?`), libraryID, studioID); err != nil {
			return CatalogArtwork{}, fmt.Errorf("forget studio logo emblem check: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return CatalogArtwork{}, fmt.Errorf("commit studio mark rejection undo: %w", err)
	}
	return database.GetArtwork(ctx, libraryID, ArtworkTargetStudio, studioID, string(ArtworkRoleMark))
}

// studioMarkCropRejected reports whether an administrator rejected the
// studio's cut emblem.
func (database *Database) studioMarkCropRejected(ctx context.Context, libraryID, studioID string) (bool, error) {
	var rejected bool
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1
		FROM studio_mark_crop_rejections WHERE library_id=? AND studio_id=?)`), libraryID,
		studioID).Scan(&rejected); err != nil {
		return false, fmt.Errorf("read studio mark rejection: %w", err)
	}
	return rejected, nil
}

// storedSquareStudioImage is a provider studio logo candidate whose stored
// source image is square enough to be the studio's mark.
type storedSquareStudioImage struct {
	libraryID, studioID, priorityKey, blobID string
	sourcePosition                           sql.NullInt64
}

// bindStoredSquareStudioMarks makes a mark candidate from up to limit of the
// studios' stored provider logo images whose recorded size is square
// (IsSquareStudioImage) and that are not yet a mark candidate: a background
// PNG job from the image Core already stores, never fetched again, under the
// same provider key and place, so it ranks like any provider mark. Each is
// one short transaction, and the pass announces one catalog change for the
// bindings it changed. It reports how many it requested.
func (database *Database) bindStoredSquareStudioMarks(ctx context.Context, limit int) (int, error) {
	if limit < 1 {
		limit = studioMarkBatch
	}
	cursor, err := database.storedSquareStudioMarkCursor(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT c.library_id,c.target_id,c.priority_key,
		a.blob_id,c.source_position
		FROM catalog_artwork_candidates c JOIN generated_assets a ON a.id=c.asset_id
		WHERE c.target_kind=? AND c.role=? AND c.recipe_version IN (?,?) AND a.status=?
		AND (c.library_id,c.target_id,c.priority_key) > (?,?,?)
		AND EXISTS (SELECT 1 FROM catalog_images i WHERE i.blob_id=a.blob_id AND i.library_id=c.library_id
			AND i.width>=? AND i.height>=? AND i.width*100>=i.height*? AND i.width*100<=i.height*?)
		AND NOT EXISTS (SELECT 1 FROM catalog_artwork_candidates m WHERE m.library_id=c.library_id
			AND m.target_kind=c.target_kind AND m.target_id=c.target_id AND m.role=? AND m.priority_key=c.priority_key)
		ORDER BY c.library_id,c.target_id,c.priority_key LIMIT ?`), ArtworkTargetStudio, ArtworkRoleLogo,
		ProviderStudioLogoRecipeVersion, legacyProviderStudioLogoRecipeVersion, GeneratedAssetReady,
		cursor.LibraryID, cursor.TargetID, cursor.PriorityKey,
		studioMarkMinSide, studioMarkMinSide, int(studioMarkMinAspect*100), int(studioMarkMaxAspect*100),
		ArtworkRoleMark, limit)
	if err != nil {
		return 0, fmt.Errorf("list stored square studio images: %w", err)
	}
	var page []storedSquareStudioImage
	for rows.Next() {
		var item storedSquareStudioImage
		if err := rows.Scan(&item.libraryID, &item.studioID, &item.priorityKey, &item.blobID,
			&item.sourcePosition); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan stored square studio image: %w", err)
		}
		page = append(page, item)
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, fmt.Errorf("iterate stored square studio images: %w", err)
	}
	// Each image is one bounded unit (beginBoundedTx, boundedWork), and ctx
	// is checked between them; a unit that runs out ends the pass, and the
	// next resumes from the cursor.
	requested, changed := 0, 0
	for _, item := range page {
		if ctx.Err() != nil {
			break
		}
		request, cancelRequest := boundedWork(ctx)
		asset, _, _, err := database.RequestThumbnail(request, item.libraryID, item.blobID,
			"provider-studio-mark/"+item.studioID+"/"+item.blobID, ProviderStudioMarkThumbnail(false))
		if errors.Is(err, ErrGeneratedAssetNotFound) {
			// No readable copy of the stored image: the cursor passes it, so the
			// rest of the studios are not held behind it, and the next cycle,
			// after the cursor wraps, tries it again.
			err = database.writeStoredSquareStudioMarkCursor(request, database.sql, item)
			cancelRequest()
			if err != nil {
				return requested, err
			}
			continue
		}
		cancelRequest()
		if err != nil {
			return requested, fmt.Errorf("request stored square studio mark: %w", err)
		}
		moved, err := database.retainStoredSquareStudioMark(ctx, item, asset.ID)
		if err != nil {
			return requested, err
		}
		requested++
		if moved {
			changed++
		}
	}
	if len(page) < limit && ctx.Err() == nil {
		// The end: the next pass starts again from the first studio, which
		// retries the stored images that had no readable copy.
		clear, cancelClear := boundedWork(ctx)
		_, err := database.sql.ExecContext(clear, database.bind(`DELETE FROM server_settings WHERE key=?`),
			storedSquareStudioMarkCursorSetting)
		cancelClear()
		if err != nil {
			return requested, fmt.Errorf("clear stored square studio mark cursor: %w", err)
		}
	}
	if err := database.announceStudioMarks(ctx, studioMarksStoredSquare); err != nil {
		return requested, err
	}
	return requested, nil
}

func (database *Database) retainStoredSquareStudioMark(ctx context.Context, item storedSquareStudioImage,
	assetID string) (bool, error) {
	tx, ctx, release, err := database.beginBoundedTx(ctx, "stored square studio mark",
		database.artworkTransactionOptions())
	if err != nil {
		return false, err
	}
	defer release()
	target := ArtworkRecipe{LibraryID: item.libraryID, TargetKind: ArtworkTargetStudio, TargetID: item.studioID,
		Role: string(ArtworkRoleMark)}
	if err := database.lockArtworkTargetTx(ctx, tx, target); errors.Is(err, ErrArtworkNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var position any
	if item.sourcePosition.Valid {
		position = item.sourcePosition.Int64
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_artwork_candidates
		(library_id,target_kind,target_id,role,priority_key,asset_id,recipe_version,selected_by,requested_at,source_position)
		VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT (library_id,target_kind,target_id,role,priority_key) DO NOTHING`),
		target.LibraryID, target.TargetKind, target.TargetID, target.Role, item.priorityKey, assetID,
		ProviderStudioMarkRecipeVersion, "system:metadata-provider", formatTime(time.Now().UTC()), position); err != nil {
		return false, fmt.Errorf("record stored square studio mark: %w", err)
	}
	changed, err := database.rankStudioMarkTx(ctx, tx, target)
	if err != nil {
		return false, err
	}
	// The square image is the studio's mark; while the studio also has a
	// wide logo it is not a logo candidate any more.
	var hasWideLogo bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM catalog_artwork_candidates l
		JOIN generated_assets la ON la.id=l.asset_id
		WHERE l.library_id=? AND l.target_kind=? AND l.target_id=? AND l.role=? AND l.priority_key<>?
		AND l.recipe_version IN (`+providerStudioLogoRecipesSQL+`)
		AND NOT EXISTS (SELECT 1 FROM catalog_images i WHERE i.blob_id=la.blob_id AND i.library_id=l.library_id
			AND i.width>=? AND i.height>=? AND i.width*100>=i.height*? AND i.width*100<=i.height*?))`),
		item.libraryID, ArtworkTargetStudio, item.studioID, ArtworkRoleLogo, item.priorityKey,
		studioMarkMinSide, studioMarkMinSide, int(studioMarkMinAspect*100), int(studioMarkMaxAspect*100)).
		Scan(&hasWideLogo); err != nil {
		return false, fmt.Errorf("find a studio's wide logo: %w", err)
	}
	if hasWideLogo {
		retired, err := database.retireStudioLogoCandidatesTx(ctx, tx, item.libraryID, item.studioID,
			[]string{item.priorityKey})
		if err != nil {
			return false, err
		}
		changed = changed || retired
	}
	if err := database.noteStudioMarksChangedTx(ctx, tx, studioMarksStoredSquare, changed); err != nil {
		return false, err
	}
	if err := database.writeStoredSquareStudioMarkCursor(ctx, tx, item); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit stored square studio mark: %w", err)
	}
	return changed, nil
}

// storedSquareStudioMarkCursorSetting records how far the stored square image
// pass has gone, so images with no readable copy never hold the rest back.
const storedSquareStudioMarkCursorSetting = "studio_mark_stored_square_cursor"

func (database *Database) storedSquareStudioMarkCursor(ctx context.Context) (studioLogoRegenerationCursor, error) {
	var value string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT value FROM server_settings WHERE key=?`),
		storedSquareStudioMarkCursorSetting).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return studioLogoRegenerationCursor{}, nil
	}
	if err != nil {
		return studioLogoRegenerationCursor{}, fmt.Errorf("read stored square studio mark cursor: %w", err)
	}
	var cursor studioLogoRegenerationCursor
	if err := json.Unmarshal([]byte(value), &cursor); err != nil {
		return studioLogoRegenerationCursor{}, nil
	}
	return cursor, nil
}

func (database *Database) writeStoredSquareStudioMarkCursor(ctx context.Context, runner studioLogoCursorWriter,
	item storedSquareStudioImage) error {
	value, err := json.Marshal(studioLogoRegenerationCursor{LibraryID: item.libraryID, TargetID: item.studioID,
		PriorityKey: item.priorityKey})
	if err != nil {
		return fmt.Errorf("encode stored square studio mark cursor: %w", err)
	}
	if _, err := runner.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at)
		VALUES (?,?,?) ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`),
		storedSquareStudioMarkCursorSetting, string(value), formatTime(time.Now().UTC())); err != nil {
		return fmt.Errorf("record stored square studio mark progress: %w", err)
	}
	return nil
}

// StudioMarkCensus counts a library's studios by the mark they have or would
// have, read only: a provider square image, a cut emblem, or
// none. Studios whose logo has not been looked at yet are counted apart, as
// are studios with a rejected cut.
type StudioMarkCensus struct {
	Studios, ProviderSquare, Cut, Rejected, NotYetChecked, None int64
}

// CountStudioMarks answers the census across every library. It writes
// nothing, so it serves as the backfill's dry run.
func (database *Database) CountStudioMarks(ctx context.Context) (StudioMarkCensus, error) {
	var census StudioMarkCensus
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*),
		COUNT(*) FILTER (WHERE square),
		COUNT(*) FILTER (WHERE NOT square AND NOT rejected AND checked AND cut),
		COUNT(*) FILTER (WHERE NOT square AND rejected),
		COUNT(*) FILTER (WHERE NOT square AND NOT rejected AND NOT checked),
		COUNT(*) FILTER (WHERE NOT square AND NOT rejected AND checked AND NOT cut)
		FROM (SELECT
			EXISTS (SELECT 1 FROM catalog_artwork_candidates c JOIN generated_assets a ON a.id=c.asset_id
				JOIN catalog_images i ON i.blob_id=a.blob_id AND i.library_id=c.library_id
				WHERE c.library_id=e.library_id AND c.target_kind=? AND c.target_id=e.id
				AND c.recipe_version IN (?,?,?)
				AND i.width>=? AND i.height>=? AND i.width*100>=i.height*? AND i.width*100<=i.height*?) AS square,
			EXISTS (SELECT 1 FROM studio_mark_crop_rejections r
				WHERE r.library_id=e.library_id AND r.studio_id=e.id) AS rejected,
			EXISTS (SELECT 1 FROM studio_mark_crop_checks k JOIN catalog_artwork_bindings b
				ON b.library_id=k.library_id AND b.target_kind=? AND b.target_id=k.studio_id AND b.role=?
				AND b.asset_id=k.logo_asset_id
				WHERE k.library_id=e.library_id AND k.studio_id=e.id) AS checked,
			EXISTS (SELECT 1 FROM studio_mark_crop_checks k
				WHERE k.library_id=e.library_id AND k.studio_id=e.id AND k.crop_json<>'') AS cut
			FROM catalog_entities e WHERE e.kind=?) studios`),
		ArtworkTargetStudio, ProviderStudioLogoRecipeVersion, legacyProviderStudioLogoRecipeVersion,
		ProviderStudioMarkRecipeVersion, studioMarkMinSide, studioMarkMinSide, int(studioMarkMinAspect*100),
		int(studioMarkMaxAspect*100), ArtworkTargetStudio, ArtworkRoleLogo, CatalogEntityStudio).Scan(
		&census.Studios, &census.ProviderSquare, &census.Cut, &census.Rejected, &census.NotYetChecked, &census.None)
	if err != nil {
		return StudioMarkCensus{}, fmt.Errorf("count studio marks: %w", err)
	}
	return census, nil
}

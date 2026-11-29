package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ProcessingStage is an explanation of existing durable facts, not another job lifecycle.
type ProcessingStage struct {
	State   string `json:"state"`
	Message string `json:"message"`
	AssetID string `json:"assetId,omitempty"`
}

type SceneProcessingStatus struct {
	File        ProcessingStage `json:"file"`
	Fingerprint ProcessingStage `json:"fingerprint"`
	Metadata    ProcessingStage `json:"metadata"`
	Artwork     ProcessingStage `json:"artwork"`
}

func (database *Database) GetSceneProcessingStatus(ctx context.Context, libraryID, sceneID string) (SceneProcessingStatus, error) {
	result := SceneProcessingStatus{
		File:        ProcessingStage{State: "unavailable", Message: "No verified media location is currently available from an enabled source."},
		Fingerprint: ProcessingStage{State: "missing", Message: "No fingerprint has been recorded."},
		Metadata:    ProcessingStage{State: "missing", Message: "No provider metadata has been imported. Search a provider to review a match."},
		Artwork:     ProcessingStage{State: "missing", Message: "No scene cover has been selected or generated."},
	}
	graph, err := database.GetCanonicalSceneGraph(ctx, sceneID)
	if err != nil {
		return result, err
	}
	if graph.Scene.LibraryID != libraryID {
		return result, ErrSceneNotFound
	}
	for _, edition := range graph.Editions {
		for _, presentation := range edition.Presentations {
			for _, rendition := range presentation.Renditions {
				for _, location := range rendition.Availability.AvailableLocations {
					if location.Available && location.SourceEnabled && rendition.Availability.SHA256 != "" {
						result.File = ProcessingStage{State: "ready", Message: "At least one rendition has verified byte identity and an available media location."}
					}
				}
			}
		}
	}
	const blobs = `SELECT r.blob_id FROM renditions r JOIN presentations p ON p.id=r.presentation_id JOIN editions e ON e.id=p.edition_id WHERE e.scene_id=?`
	// Any usable pHash makes the fingerprint ready: matching can use an older
	// recipe's value while the background backfill moves the blob to the
	// preferred recipe (see usablePHashRowFilter).
	var current, anyFingerprint, oldPHash, metadata bool
	usable, usableArgs := usablePHashRowFilter("processing_phash")
	args := append(append([]any{sceneID}, usableArgs...),
		sceneID, sceneID, FingerprintStashVideoPHash, sceneID)
	err = database.sql.QueryRowContext(ctx, database.bind(`SELECT
		EXISTS(SELECT 1 FROM media_fingerprints processing_phash WHERE processing_phash.blob_id IN (`+blobs+`) AND `+usable+`),
		EXISTS(SELECT 1 FROM media_fingerprints WHERE blob_id IN (`+blobs+`)),
		EXISTS(SELECT 1 FROM media_fingerprints WHERE blob_id IN (`+blobs+`) AND algorithm=?),
		EXISTS(SELECT 1 FROM scene_provider_metadata_claims WHERE scene_id=?)`),
		args...).
		Scan(&current, &anyFingerprint, &oldPHash, &metadata)
	if err != nil {
		return result, fmt.Errorf("read scene processing evidence: %w", err)
	}
	if current {
		result.Fingerprint = ProcessingStage{State: "ready", Message: "A current Stash-compatible perceptual fingerprint is stored for at least one rendition."}
	} else if oldPHash {
		result.Fingerprint = ProcessingStage{State: "outdated", Message: "The stored perceptual fingerprint uses an older algorithm version. Regenerate it to use the current version."}
	} else if anyFingerprint {
		result.Fingerprint = ProcessingStage{State: "partial", Message: "Byte hashes are stored; a current Stash-compatible perceptual fingerprint is still needed."}
	}
	if metadata {
		result.Metadata = ProcessingStage{State: "ready", Message: "Provider metadata is stored. This is separate from file verification and artwork readiness."}
	}
	var state, assetID, failureCode, retryAfter string
	var slowSeekDeferred bool
	err = database.sql.QueryRowContext(ctx, database.bind(`SELECT status,id,COALESCE(error_code,''),COALESCE(retry_after,''),slow_seek_deferred FROM generated_assets WHERE library_id=? AND blob_id IN (`+blobs+`)
		AND asset_type=? AND generator_version=? ORDER BY updated_at DESC,id DESC LIMIT 1`), libraryID, sceneID, SeekAssetFingerprint, preferredPHashGenerator()).Scan(&state, &assetID, &failureCode, &retryAfter, &slowSeekDeferred)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, fmt.Errorf("read fingerprint work: %w", err)
	}
	if err == nil && !current {
		switch state {
		case "pending", "running":
			result.Fingerprint = ProcessingStage{State: state, Message: "Perceptual fingerprint generation is waiting or running. Existing hashes are preserved."}
		case "failed":
			message := GeneratedAssetFailureMessage(failureCode)
			if failureCode == FingerprintDeferredSlowSeek || slowSeekDeferred {
				// A deferred pHash whose later run was cancelled or abandoned
				// is still deferred: its marker outlives the code.
				message = GeneratedAssetFailureMessage(FingerprintDeferredSlowSeek)
				if next, err := time.Parse(holdTimeLayout, retryAfter); err == nil {
					message += " " + fingerprintNextTry(next)
				}
			}
			if result.File.State == "unavailable" {
				message += " The source video is currently unavailable. Restore access to the file and rescan its location before retrying."
			}
			result.Fingerprint = ProcessingStage{State: "failed", Message: message}
		}
	}
	err = database.sql.QueryRowContext(ctx, database.bind(`SELECT a.status,a.id FROM catalog_artwork_bindings b JOIN generated_assets a ON a.id=b.asset_id
		WHERE b.library_id=? AND b.target_kind='scene' AND b.target_id=? AND b.role='cover'`), libraryID, sceneID).Scan(&state, &assetID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, fmt.Errorf("read scene artwork state: %w", err)
	}
	if err == nil {
		result.Artwork = ProcessingStage{State: state, AssetID: assetID, Message: "The selected cover is not ready. Check its generation status in Activity."}
		if state == "ready" {
			result.Artwork.Message = "The selected scene cover is ready for delivery."
		}
		if state == "failed" {
			result.Artwork.Message = "The selected cover failed to generate. Retry artwork without repeating metadata matching."
		}
	}
	return result, nil
}

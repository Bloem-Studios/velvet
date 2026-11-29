package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

var extensionProposalIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,159}$`)

type ExtensionRelationshipProposal struct {
	ID, ExtensionID, LibraryID, TargetKind, TargetID, EntityID, DetectionID, EvidenceDigest, Status string
	ReviewedByDigest                                                                                string
	Confidence, Separation                                                                          float64
	CreatedAt, UpdatedAt                                                                            time.Time
	ReviewedAt                                                                                      *time.Time
}

type UpsertExtensionRelationshipProposalParams struct {
	ExtensionID, LibraryID, TargetKind, TargetID, EntityID, DetectionID, EvidenceDigest, Status, GenerationID string
	Confidence, Separation                                                                                    float64
}

func (database *Database) UpsertExtensionRelationshipProposal(ctx context.Context,
	params UpsertExtensionRelationshipProposalParams) (ExtensionRelationshipProposal, error) {
	if !validExtensionProposal(params) {
		return ExtensionRelationshipProposal{}, ErrInvalidJob
	}
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return ExtensionRelationshipProposal{}, fmt.Errorf("begin relationship proposal: %w", err)
	}
	defer transaction.Rollback()
	var found int
	if err := transaction.QueryRowContext(ctx, database.bind(`SELECT 1 FROM catalog_images WHERE id=? AND library_id=?`),
		params.TargetID, params.LibraryID).Scan(&found); err != nil {
		return ExtensionRelationshipProposal{}, normalizeProposalReferenceError(err)
	}
	if err := transaction.QueryRowContext(ctx, database.bind(`SELECT 1 FROM catalog_entities
		WHERE id=? AND library_id=? AND kind='performer'`), params.EntityID, params.LibraryID).Scan(&found); err != nil {
		return ExtensionRelationshipProposal{}, normalizeProposalReferenceError(err)
	}
	now := time.Now().UTC()
	id := extensionProposalID(params.ExtensionID, params.EvidenceDigest)
	query := `INSERT INTO extension_relationship_proposals
		(id,extension_id,library_id,target_kind,target_id,entity_id,detection_id,evidence_digest,
		confidence,separation,status,generation_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(extension_id,evidence_digest) DO UPDATE SET library_id=excluded.library_id,
		target_kind=excluded.target_kind,target_id=excluded.target_id,entity_id=excluded.entity_id,
		detection_id=excluded.detection_id,confidence=excluded.confidence,separation=excluded.separation,
		status=excluded.status,generation_id=excluded.generation_id,updated_at=excluded.updated_at
		WHERE extension_relationship_proposals.status NOT IN ('confirmed','rejected')
		AND (excluded.status<>'staged' OR extension_relationship_proposals.status IN ('staged','invalidated'))`
	if _, err := transaction.ExecContext(ctx, database.bind(query), id, params.ExtensionID, params.LibraryID,
		params.TargetKind, params.TargetID, params.EntityID, params.DetectionID, params.EvidenceDigest,
		params.Confidence, params.Separation, params.Status, params.GenerationID, formatTime(now), formatTime(now)); err != nil {
		return ExtensionRelationshipProposal{}, fmt.Errorf("upsert relationship proposal: %w", err)
	}
	proposal, err := scanExtensionProposal(transaction.QueryRowContext(ctx, database.bind(`SELECT
		id,extension_id,library_id,target_kind,target_id,entity_id,detection_id,evidence_digest,
		confidence,separation,status,created_at,updated_at,reviewed_by_digest,reviewed_at FROM extension_relationship_proposals
		WHERE extension_id=? AND evidence_digest=?`), params.ExtensionID, params.EvidenceDigest))
	if err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	if params.Status == "auto_apply_requested" && proposal.Status == "auto_apply_requested" {
		var manuallyRejected bool
		if err := transaction.QueryRowContext(ctx, database.bind(`SELECT EXISTS(SELECT 1
			FROM catalog_manual_relationship_rejections WHERE target_kind=? AND target_id=? AND entity_id=?
			AND extension_id IN ('*',?))`), proposal.TargetKind, proposal.TargetID, proposal.EntityID,
			proposal.ExtensionID).Scan(&manuallyRejected); err != nil {
			return ExtensionRelationshipProposal{}, fmt.Errorf("check manual relationship rejection: %w", err)
		}
		if manuallyRejected {
			actor := sha256.Sum256([]byte("manual-relationship-rejection:" + proposal.ExtensionID))
			if _, err := transaction.ExecContext(ctx, database.bind(`UPDATE extension_relationship_proposals SET
				status='rejected',reviewed_by_digest=?,reviewed_at=?,updated_at=? WHERE library_id=? AND id=?
				AND status='auto_apply_requested'`), hex.EncodeToString(actor[:]), formatTime(now), formatTime(now),
				proposal.LibraryID, proposal.ID); err != nil {
				return ExtensionRelationshipProposal{}, err
			}
		} else {
			relationshipQuery := `INSERT INTO image_catalog_entities(image_id,entity_id) VALUES(?,?)
			ON CONFLICT(image_id,entity_id) DO NOTHING`
			if _, err := transaction.ExecContext(ctx, database.bind(relationshipQuery), proposal.TargetID,
				proposal.EntityID); err != nil {
				return ExtensionRelationshipProposal{}, fmt.Errorf("apply automatic relationship: %w", err)
			}
			actor := sha256.Sum256([]byte("extension-auto:" + proposal.ExtensionID))
			actorDigest := hex.EncodeToString(actor[:])
			result, err := transaction.ExecContext(ctx, database.bind(`UPDATE extension_relationship_proposals SET
			status='confirmed',reviewed_by_digest=?,reviewed_at=?,updated_at=? WHERE library_id=? AND id=?
			AND status='auto_apply_requested'`), actorDigest, formatTime(now), formatTime(now), proposal.LibraryID,
				proposal.ID)
			if err != nil {
				return ExtensionRelationshipProposal{}, err
			}
			changed, err := result.RowsAffected()
			if err != nil || changed != 1 {
				return ExtensionRelationshipProposal{}, ErrJobConflict
			}
			eventPayload, err := json.Marshal(map[string]any{"operation": "extension_proposal_auto_apply",
				"extensionId": proposal.ExtensionID, "libraryId": proposal.LibraryID, "imageId": proposal.TargetID,
				"performerId": proposal.EntityID, "evidenceDigest": proposal.EvidenceDigest, "decision": "confirmed"})
			if err != nil {
				return ExtensionRelationshipProposal{}, err
			}
			if err := database.enqueueCatalogChangedTx(ctx, transaction, "catalog.relationships", eventPayload); err != nil {
				return ExtensionRelationshipProposal{}, err
			}
		}
		proposal, err = scanExtensionProposal(transaction.QueryRowContext(ctx, database.bind(`SELECT
			id,extension_id,library_id,target_kind,target_id,entity_id,detection_id,evidence_digest,
			confidence,separation,status,created_at,updated_at,reviewed_by_digest,reviewed_at
			FROM extension_relationship_proposals WHERE extension_id=? AND evidence_digest=?`),
			params.ExtensionID, params.EvidenceDigest))
		if err != nil {
			return ExtensionRelationshipProposal{}, err
		}
	}
	if err := transaction.Commit(); err != nil {
		return ExtensionRelationshipProposal{}, fmt.Errorf("commit relationship proposal: %w", err)
	}
	return proposal, nil
}

func (database *Database) ResolveExtensionRelationshipProposalGeneration(ctx context.Context,
	extensionID, libraryID, generationID, decision string) error {
	if !extensionProposalIdentifier.MatchString(extensionID) || !extensionProposalIdentifier.MatchString(libraryID) ||
		len(generationID) != 64 || !isLowerHex(generationID) || (decision != "activate" && decision != "invalidate") {
		return ErrInvalidJob
	}
	status := "invalidated"
	if decision == "activate" {
		status = "review_required"
	}
	_, err := database.sql.ExecContext(ctx, database.bind(`UPDATE extension_relationship_proposals SET status=?,updated_at=?
		WHERE extension_id=? AND library_id=? AND generation_id=? AND status='staged'`), status,
		formatTime(time.Now().UTC()), extensionID, libraryID, generationID)
	return err
}

func (database *Database) ListExtensionRelationshipProposals(ctx context.Context, libraryID, extensionID,
	status string, limit int) ([]ExtensionRelationshipProposal, error) {
	items, _, err := database.ListExtensionRelationshipProposalPage(ctx, libraryID, extensionID, status, "", limit)
	return items, err
}

func (database *Database) ListExtensionRelationshipProposalPage(ctx context.Context, libraryID, extensionID,
	status, cursor string, limit int) ([]ExtensionRelationshipProposal, string, error) {
	if !extensionProposalIdentifier.MatchString(libraryID) || limit < 1 || limit > 200 ||
		(extensionID != "" && !extensionProposalIdentifier.MatchString(extensionID)) ||
		(status != "" && status != "review_required" && status != "auto_apply_requested" &&
			status != "confirmed" && status != "rejected") {
		return nil, "", ErrInvalidJob
	}
	position, err := decodeRelationshipCursor(cursor)
	if err != nil {
		return nil, "", ErrInvalidJob
	}
	query := `SELECT id,extension_id,library_id,target_kind,target_id,entity_id,detection_id,evidence_digest,
		confidence,separation,status,created_at,updated_at,reviewed_by_digest,reviewed_at
		FROM extension_relationship_proposals WHERE library_id=?`
	arguments := []any{libraryID}
	if extensionID != "" {
		query += ` AND extension_id=?`
		arguments = append(arguments, extensionID)
	}
	if status != "" {
		query += ` AND status=?`
		arguments = append(arguments, status)
	} else {
		query += ` AND status NOT IN ('staged','invalidated')`
	}
	if position.UpdatedAt != "" {
		query += ` AND (updated_at<? OR (updated_at=? AND id>?))`
		arguments = append(arguments, position.UpdatedAt, position.UpdatedAt, position.ID)
	}
	query += ` ORDER BY updated_at DESC,id LIMIT ?`
	arguments = append(arguments, limit+1)
	rows, err := database.sql.QueryContext(ctx, database.bind(query), arguments...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	items := make([]ExtensionRelationshipProposal, 0, limit+1)
	for rows.Next() {
		item, err := scanExtensionProposal(rows)
		if err != nil {
			return nil, "", err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	nextCursor := ""
	if hasMore {
		nextCursor = encodeRelationshipCursor(relationshipCursor{UpdatedAt: formatTime(items[len(items)-1].UpdatedAt),
			ID: items[len(items)-1].ID})
	}
	return items, nextCursor, nil
}

type relationshipCursor struct {
	UpdatedAt string `json:"updatedAt"`
	ID        string `json:"id"`
}

func encodeRelationshipCursor(cursor relationshipCursor) string {
	payload, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeRelationshipCursor(cursor string) (relationshipCursor, error) {
	if cursor == "" {
		return relationshipCursor{}, nil
	}
	if len(cursor) > 512 {
		return relationshipCursor{}, ErrInvalidJob
	}
	payload, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return relationshipCursor{}, err
	}
	var result relationshipCursor
	if json.Unmarshal(payload, &result) != nil || !extensionProposalIdentifier.MatchString(result.ID) {
		return relationshipCursor{}, ErrInvalidJob
	}
	if _, err := parseTime(result.UpdatedAt); err != nil {
		return relationshipCursor{}, ErrInvalidJob
	}
	return result, nil
}

func (database *Database) ReviewExtensionRelationshipProposal(ctx context.Context, libraryID, proposalID,
	decision, actorDigest string) (ExtensionRelationshipProposal, error) {
	if !extensionProposalIdentifier.MatchString(libraryID) || !extensionProposalIdentifier.MatchString(proposalID) ||
		(decision != "confirmed" && decision != "rejected") || len(actorDigest) != 64 || !isLowerHex(actorDigest) {
		return ExtensionRelationshipProposal{}, ErrInvalidJob
	}
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	defer transaction.Rollback()
	proposal, err := scanExtensionProposal(transaction.QueryRowContext(ctx, database.bind(`SELECT
		id,extension_id,library_id,target_kind,target_id,entity_id,detection_id,evidence_digest,
		confidence,separation,status,created_at,updated_at,reviewed_by_digest,reviewed_at
		FROM extension_relationship_proposals WHERE library_id=? AND id=?`), libraryID, proposalID))
	if errors.Is(err, sql.ErrNoRows) {
		return ExtensionRelationshipProposal{}, ErrJobNotFound
	}
	if err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	if proposal.Status == "confirmed" || proposal.Status == "rejected" {
		if proposal.Status == decision {
			return proposal, nil
		}
		return ExtensionRelationshipProposal{}, ErrJobConflict
	}
	now := time.Now().UTC()
	result, err := transaction.ExecContext(ctx, database.bind(`UPDATE extension_relationship_proposals SET
		status=?,reviewed_by_digest=?,reviewed_at=?,updated_at=? WHERE library_id=? AND id=?
		AND status IN ('review_required','auto_apply_requested')`),
		decision, actorDigest, formatTime(now), formatTime(now), libraryID, proposalID)
	if err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	if changed != 1 {
		current, loadErr := scanExtensionProposal(transaction.QueryRowContext(ctx, database.bind(`SELECT
			id,extension_id,library_id,target_kind,target_id,entity_id,detection_id,evidence_digest,
			confidence,separation,status,created_at,updated_at,reviewed_by_digest,reviewed_at
			FROM extension_relationship_proposals WHERE library_id=? AND id=?`), libraryID, proposalID))
		if loadErr != nil {
			return ExtensionRelationshipProposal{}, loadErr
		}
		if current.Status == decision {
			return current, nil
		}
		return ExtensionRelationshipProposal{}, ErrJobConflict
	}
	if decision == "confirmed" {
		relationshipQuery := `INSERT INTO image_catalog_entities(image_id,entity_id) VALUES(?,?)
			ON CONFLICT(image_id,entity_id) DO NOTHING`
		authorityQuery := `INSERT INTO catalog_manual_relationship_authority
			(target_kind,target_id,entity_id,updated_at) VALUES('image',?,?,?)
			ON CONFLICT(target_kind,target_id,entity_id) DO UPDATE SET updated_at=excluded.updated_at`
		if _, err := transaction.ExecContext(ctx, database.bind(relationshipQuery), proposal.TargetID, proposal.EntityID); err != nil {
			return ExtensionRelationshipProposal{}, fmt.Errorf("apply reviewed relationship: %w", err)
		}
		if _, err := transaction.ExecContext(ctx, database.bind(authorityQuery), proposal.TargetID, proposal.EntityID,
			formatTime(now)); err != nil {
			return ExtensionRelationshipProposal{}, fmt.Errorf("record manual relationship authority: %w", err)
		}
		if _, err := transaction.ExecContext(ctx, database.bind(`DELETE FROM catalog_manual_relationship_rejections
			WHERE extension_id IN ('*',?) AND target_kind=? AND target_id=? AND entity_id=?`), proposal.ExtensionID,
			proposal.TargetKind, proposal.TargetID, proposal.EntityID); err != nil {
			return ExtensionRelationshipProposal{}, fmt.Errorf("clear manual relationship rejection: %w", err)
		}
	} else {
		query := `INSERT INTO catalog_manual_relationship_rejections
			(extension_id,target_kind,target_id,entity_id,created_at) VALUES (?,?,?,?,?)
			ON CONFLICT(extension_id,target_kind,target_id,entity_id) DO UPDATE SET created_at=excluded.created_at`
		if _, err := transaction.ExecContext(ctx, database.bind(query), proposal.ExtensionID, proposal.TargetKind,
			proposal.TargetID, proposal.EntityID, formatTime(now)); err != nil {
			return ExtensionRelationshipProposal{}, fmt.Errorf("record manual relationship rejection: %w", err)
		}
	}
	eventPayload, err := json.Marshal(map[string]any{"operation": "extension_proposal_review",
		"extensionId": proposal.ExtensionID, "libraryId": proposal.LibraryID, "imageId": proposal.TargetID,
		"performerId": proposal.EntityID, "evidenceDigest": proposal.EvidenceDigest, "decision": decision})
	if err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	if err := database.enqueueCatalogChangedTx(ctx, transaction, "catalog.relationships", eventPayload); err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	proposal.Status, proposal.ReviewedByDigest, proposal.UpdatedAt, proposal.ReviewedAt = decision, actorDigest, now, &now
	if err := transaction.Commit(); err != nil {
		return ExtensionRelationshipProposal{}, err
	}
	return proposal, nil
}

func validExtensionProposal(params UpsertExtensionRelationshipProposalParams) bool {
	return extensionProposalIdentifier.MatchString(params.ExtensionID) &&
		extensionProposalIdentifier.MatchString(params.LibraryID) && params.TargetKind == "image" &&
		extensionProposalIdentifier.MatchString(params.TargetID) && extensionProposalIdentifier.MatchString(params.EntityID) &&
		extensionProposalIdentifier.MatchString(params.DetectionID) && len(params.EvidenceDigest) == 64 &&
		isLowerHex(params.EvidenceDigest) && (params.Status == "review_required" || params.Status == "auto_apply_requested" ||
		(params.Status == "staged" && len(params.GenerationID) == 64 && isLowerHex(params.GenerationID))) &&
		(params.GenerationID == "" || len(params.GenerationID) == 64 && isLowerHex(params.GenerationID)) &&
		!math.IsNaN(params.Confidence) && !math.IsInf(params.Confidence, 0) && params.Confidence >= -1 && params.Confidence <= 1 &&
		!math.IsNaN(params.Separation) && !math.IsInf(params.Separation, 0) && params.Separation >= 0 && params.Separation <= 2
}

func isLowerHex(value string) bool {
	_, err := hex.DecodeString(value)
	return err == nil && strings.ToLower(value) == value
}

func extensionProposalID(extensionID, evidenceDigest string) string {
	digest := sha256.Sum256([]byte(extensionID + "\x00" + evidenceDigest))
	value := hex.EncodeToString(digest[:16])
	return value[:8] + "-" + value[8:12] + "-4" + value[13:16] + "-a" + value[17:20] + "-" + value[20:32]
}

func normalizeProposalReferenceError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidJob
	}
	return err
}

type extensionProposalScanner interface{ Scan(...any) error }

func scanExtensionProposal(scanner extensionProposalScanner) (ExtensionRelationshipProposal, error) {
	var proposal ExtensionRelationshipProposal
	var createdAt, updatedAt string
	var reviewedAt sql.NullString
	err := scanner.Scan(&proposal.ID, &proposal.ExtensionID, &proposal.LibraryID, &proposal.TargetKind,
		&proposal.TargetID, &proposal.EntityID, &proposal.DetectionID, &proposal.EvidenceDigest,
		&proposal.Confidence, &proposal.Separation, &proposal.Status, &createdAt, &updatedAt,
		&proposal.ReviewedByDigest, &reviewedAt)
	if err != nil {
		return proposal, err
	}
	proposal.CreatedAt, err = parseTime(createdAt)
	if err != nil {
		return proposal, err
	}
	proposal.UpdatedAt, err = parseTime(updatedAt)
	if err == nil && reviewedAt.Valid {
		value, parseErr := parseTime(reviewedAt.String)
		if parseErr != nil {
			return proposal, parseErr
		}
		proposal.ReviewedAt = &value
	}
	return proposal, err
}

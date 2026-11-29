package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

type ProviderPortraitCandidate struct {
	LibraryID, ImageID, PerformerID, ProviderID, ProviderName, EvidenceDigest string
	// Namespace and ExternalID are the provider record the image was
	// imported from.
	Namespace, ExternalID string
}

func (database *Database) ListProviderPortraitCandidates(ctx context.Context, libraryID string,
	limit int) ([]ProviderPortraitCandidate, error) {
	items, _, err := database.ListProviderPortraitCandidatePage(ctx, libraryID, "", limit)
	return items, err
}

func (database *Database) ListProviderPortraitCandidatePage(ctx context.Context, libraryID string,
	cursor string, limit int) ([]ProviderPortraitCandidate, string, error) {
	return database.listProviderPortraitCandidatePage(ctx, libraryID, "", cursor, limit)
}

func (database *Database) ListProviderPortraitCandidatePageForPerformer(ctx context.Context, libraryID,
	performerID, cursor string, limit int) ([]ProviderPortraitCandidate, string, error) {
	if !extensionProposalIdentifier.MatchString(performerID) {
		return nil, "", ErrMetadataClaimInvalid
	}
	return database.listProviderPortraitCandidatePage(ctx, libraryID, performerID, cursor, limit)
}

func (database *Database) listProviderPortraitCandidatePage(ctx context.Context, libraryID, performerID,
	cursor string, limit int) ([]ProviderPortraitCandidate, string, error) {
	if !extensionProposalIdentifier.MatchString(libraryID) || limit < 1 || limit > 200 {
		return nil, "", ErrMetadataClaimInvalid
	}
	position, err := decodePortraitCursor(cursor)
	if err != nil {
		return nil, "", ErrMetadataClaimInvalid
	}
	query := `SELECT i.library_id,i.id,e.resolved_entity_id,p.id,p.name,e.namespace,e.external_id,e.evidence_json,
		i.updated_at
		FROM catalog_relationship_evidence e
		JOIN catalog_images i ON i.id=e.target_id AND e.target_kind='image'
		JOIN metadata_providers p ON p.library_id=i.library_id AND p.provider_key=e.namespace
		JOIN metadata_provider_relationship_ownership o ON o.provider_id=p.id AND o.target_kind='image'
			AND o.target_id=i.id AND o.entity_id=e.resolved_entity_id
		WHERE i.library_id=? AND o.active=?`
	arguments := []any{libraryID, true}
	if performerID != "" {
		query += ` AND e.resolved_entity_id=?`
		arguments = append(arguments, performerID)
	}
	if position.UpdatedAt != "" {
		query += ` AND (i.updated_at<? OR (i.updated_at=? AND (i.id>? OR (i.id=? AND
			(e.resolved_entity_id>? OR (e.resolved_entity_id=? AND
			(e.namespace>? OR (e.namespace=? AND e.external_id>?))))))))`
		arguments = append(arguments, position.UpdatedAt, position.UpdatedAt, position.ImageID,
			position.ImageID, position.PerformerID, position.PerformerID, position.Namespace,
			position.Namespace, position.ExternalID)
	}
	query += ` ORDER BY i.updated_at DESC,i.id,e.resolved_entity_id,e.namespace,e.external_id LIMIT ?`
	arguments = append(arguments, limit+1)
	rows, err := database.sql.QueryContext(ctx, database.bind(query), arguments...)
	if err != nil {
		return nil, "", fmt.Errorf("list provider portrait candidates: %w", err)
	}
	defer rows.Close()
	items := make([]ProviderPortraitCandidate, 0, limit+1)
	rowsRead := 0
	boundary := portraitCursor{}
	for rows.Next() {
		rowsRead++
		var item ProviderPortraitCandidate
		var namespace, externalID string
		var evidenceText string
		var updatedAtText string
		if err := rows.Scan(&item.LibraryID, &item.ImageID, &item.PerformerID, &item.ProviderID,
			&item.ProviderName, &namespace, &externalID, &evidenceText, &updatedAtText); err != nil {
			return nil, "", err
		}
		if rowsRead > limit {
			continue
		}
		boundary = portraitCursor{UpdatedAt: updatedAtText, ImageID: item.ImageID, PerformerID: item.PerformerID,
			Namespace: namespace, ExternalID: externalID}
		evidence := json.RawMessage(evidenceText)
		var facts struct {
			PortraitCandidate bool `json:"portraitCandidate"`
		}
		if json.Unmarshal(evidence, &facts) != nil || !facts.PortraitCandidate {
			continue
		}
		item.EvidenceDigest = providerPortraitEvidenceDigest(namespace, externalID, item.PerformerID, evidence)
		item.Namespace, item.ExternalID = namespace, externalID
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	hasMore := rowsRead > limit
	nextCursor := ""
	if hasMore {
		nextCursor = encodePortraitCursor(boundary)
	}
	return items, nextCursor, nil
}

type portraitCursor struct {
	UpdatedAt   string `json:"updatedAt"`
	ImageID     string `json:"imageId"`
	PerformerID string `json:"performerId"`
	Namespace   string `json:"namespace"`
	ExternalID  string `json:"externalId"`
}

func encodePortraitCursor(cursor portraitCursor) string {
	payload, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodePortraitCursor(cursor string) (portraitCursor, error) {
	if cursor == "" {
		return portraitCursor{}, nil
	}
	if len(cursor) > 1024 {
		return portraitCursor{}, ErrMetadataClaimInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return portraitCursor{}, err
	}
	var result portraitCursor
	if json.Unmarshal(payload, &result) != nil || !extensionProposalIdentifier.MatchString(result.ImageID) ||
		!extensionProposalIdentifier.MatchString(result.PerformerID) || strings.TrimSpace(result.Namespace) == "" ||
		len(result.Namespace) > 120 || strings.ContainsAny(result.Namespace, "\x00\r\n") ||
		strings.TrimSpace(result.ExternalID) == "" || len(result.ExternalID) > 2048 ||
		strings.ContainsAny(result.ExternalID, "\x00\r\n") {
		return portraitCursor{}, ErrMetadataClaimInvalid
	}
	if _, err := parseTime(result.UpdatedAt); err != nil {
		return portraitCursor{}, ErrMetadataClaimInvalid
	}
	return result, nil
}

func (database *Database) ValidateProviderPortraitEvidence(ctx context.Context, libraryID, imageID,
	performerID, evidenceDigest string) (bool, error) {
	if !extensionProposalIdentifier.MatchString(libraryID) || !extensionProposalIdentifier.MatchString(imageID) ||
		!extensionProposalIdentifier.MatchString(performerID) || len(evidenceDigest) != 64 || !isLowerHex(evidenceDigest) {
		return false, ErrMetadataClaimInvalid
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT e.namespace,e.external_id,e.evidence_json
		FROM catalog_relationship_evidence e
		JOIN catalog_images i ON i.id=e.target_id AND e.target_kind='image'
		JOIN metadata_providers p ON p.library_id=i.library_id AND p.provider_key=e.namespace
		JOIN metadata_provider_relationship_ownership o ON o.provider_id=p.id AND o.target_kind='image'
			AND o.target_id=i.id AND o.entity_id=e.resolved_entity_id
		WHERE i.library_id=? AND i.id=? AND e.resolved_entity_id=? AND o.active=?`),
		libraryID, imageID, performerID, true)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var namespace, externalID string
		var evidenceText string
		if err := rows.Scan(&namespace, &externalID, &evidenceText); err != nil {
			return false, err
		}
		evidence := json.RawMessage(evidenceText)
		var facts struct {
			PortraitCandidate bool `json:"portraitCandidate"`
		}
		if json.Unmarshal(evidence, &facts) == nil && facts.PortraitCandidate &&
			providerPortraitEvidenceDigest(namespace, externalID, performerID, evidence) == evidenceDigest {
			return true, nil
		}
	}
	return false, rows.Err()
}

func providerPortraitEvidenceDigest(namespace, externalID, performerID string, evidence json.RawMessage) string {
	digest := sha256.New()
	for _, value := range [][]byte{[]byte(namespace), []byte(externalID), []byte(performerID), evidence} {
		_, _ = digest.Write(value)
		_, _ = digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

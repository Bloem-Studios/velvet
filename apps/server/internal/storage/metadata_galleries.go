package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ProviderGalleryExists reports whether the provider already imported the
// gallery with this provider gallery ID.
func (database *Database) ProviderGalleryExists(ctx context.Context, providerID, galleryExternalID string) (bool, error) {
	var found int
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT 1 FROM catalog_galleries g
		JOIN metadata_providers p ON p.library_id=g.library_id
		WHERE p.id=? AND g.identity_namespace=p.provider_key || ':gallery' AND g.identity_key=?`),
		providerID, galleryExternalID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find provider gallery: %w", err)
	}
	return true, nil
}

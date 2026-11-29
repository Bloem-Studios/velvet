package storage

import (
	"context"
	"database/sql"
)

// studioProviderGallerySQL selects g, a catalog_galleries row, when it is a
// metadata provider's import of a studio's image set. Those images are the
// studio's logo, its artwork, and never a gallery: a provider
// owns the gallery's link to a studio, the gallery is in that provider's
// namespace, it is not a photo set, it is linked to no other kind of entity,
// and every image in it is the provider's download (on a system-managed
// source), so a gallery a person added their own images to is kept. All
// names are fixed; no provider or customer text enters this SQL.
const studioProviderGallerySQL = `g.provider_content_role<>'` + GalleryContentPhotoSet + `'
	AND EXISTS (SELECT 1 FROM metadata_providers provider
		JOIN metadata_provider_relationship_ownership ownership ON ownership.provider_id=provider.id
			AND ownership.target_kind='gallery' AND ownership.target_id=g.id
		JOIN catalog_entities owner ON owner.id=ownership.entity_id AND owner.kind='studio'
		WHERE provider.library_id=g.library_id AND g.identity_namespace=provider.provider_key||':gallery')
	AND NOT EXISTS (SELECT 1 FROM gallery_catalog_entities related
		JOIN catalog_entities entity ON entity.id=related.entity_id
		WHERE related.gallery_id=g.id AND entity.kind<>'studio')
	AND NOT EXISTS (SELECT 1 FROM gallery_items item JOIN catalog_images image ON image.id=item.image_id
		WHERE item.gallery_id=g.id AND NOT EXISTS (SELECT 1 FROM file_locations location
			JOIN library_sources source ON source.id=location.source_id
			WHERE location.blob_id=image.blob_id AND location.library_id=image.library_id
			AND source.system_managed=TRUE))`

// removeStudioProviderGalleriesTx removes the studio provider galleries that
// match filter, an AND clause over g with args, and reports how many it
// removed. Only the gallery and what describes it go; the images, their blobs
// and locations stay, so the studio's logo artwork, which is made from them,
// is untouched. Running it again removes nothing.
func (database *Database) removeStudioProviderGalleriesTx(ctx context.Context, tx *sql.Tx, filter string,
	args ...any) (int, error) {
	ids, err := database.providerGalleryIDsTx(ctx, tx, studioProviderGallerySQL, nil, filter, args...)
	if err != nil {
		return 0, err
	}
	return database.deleteProviderGalleriesTx(ctx, tx, ids)
}

// repairStudioProviderGalleries removes every studio provider gallery an
// earlier version recorded (migrationStudioProviderGalleries). New imports
// record none, and an import removes its own if one is left.
func repairStudioProviderGalleries(ctx context.Context, database *Database, transaction *sql.Tx) error {
	_, err := database.removeStudioProviderGalleriesTx(ctx, transaction, "")
	return err
}

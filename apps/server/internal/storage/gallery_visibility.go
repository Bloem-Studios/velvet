package storage

import (
	"path/filepath"
	"strings"
)

// Provider gallery roles. Artwork is addressable for entity editing and is
// not library media. A photo set is library media even when the bytes live
// on a system-managed source.
const (
	GalleryContentArtwork  = "artwork"
	GalleryContentPhotoSet = "photo_set"
)

// BrowsableGallerySQL is the gallery half of "is this library media". Gallery
// discovery and statistics share it. Scanned folders group the independent
// images already counted as library media.
const BrowsableGallerySQL = `gallery_kind<>'folder' AND provider_content_role<>'` + GalleryContentArtwork + `'`

// Folder photo collections remain browsable; artwork-only folders do not.
const BrowsableProviderGallerySQL = `provider_content_role<>'` + GalleryContentArtwork + `'`

// A PhotoAlbums provider (Babepedia's plugin) distinguishes linked photo
// albums from profile image sets by the gallery identity it emits. The
// capability must match too: another source's similarly named identifier
// does not turn its logos or portraits into an album.
const babepediaAlbumPrefix = "babepedia-gallery:"

func providerGalleryContentRole(provider MetadataProvider, externalID string) string {
	capabilities := provider.Capabilities()
	if capabilities.PhotoSetGalleries ||
		(capabilities.PhotoAlbums && strings.HasPrefix(externalID, babepediaAlbumPrefix) && len(externalID) > len(babepediaAlbumPrefix)) {
		return GalleryContentPhotoSet
	}
	return GalleryContentArtwork
}

// These conventional artwork filenames are not standalone photo albums. A
// folder with any ordinary photo name remains a photo collection.
const scannerArtworkNames = "backdrop,banner,clearlogo,cover,fanart,folder,landscape,logo,poster,thumb,thumbnail"

func folderGalleryContentRole(candidates []folderGalleryCandidate) string {
	if len(candidates) == 0 {
		return ""
	}
	for _, candidate := range candidates {
		stem, _, _ := strings.Cut(strings.ToLower(filepath.Base(candidate.relativePath)), ".")
		if !strings.Contains(","+scannerArtworkNames+",", ","+stem+",") {
			return ""
		}
	}
	return GalleryContentArtwork
}

// All names are fixed above; no provider or customer text enters this SQL.
func scannerArtworkPathPredicateSQL() string {
	prefix := `CASE WHEN sf.directory_path='' THEN '' ELSE LOWER(sf.directory_path)||'/' END`
	basename := `SUBSTR(LOWER(fl.relative_path),LENGTH(` + prefix + `)+1)`
	predicates := []string{}
	for _, name := range strings.Split(scannerArtworkNames, ",") {
		predicates = append(predicates, basename+` LIKE '`+name+`.%'`)
	}
	return `SUBSTR(LOWER(fl.relative_path),1,LENGTH(` + prefix + `))=(` + prefix + `) AND (` + strings.Join(predicates, " OR ") + `)`
}

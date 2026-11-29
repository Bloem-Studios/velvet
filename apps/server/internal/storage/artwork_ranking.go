package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// mainImageProvider is one entry of mainImageProviderOrder.
type mainImageProvider struct {
	name    string
	matches func(MetadataProvider) bool
}

// mainImageProviderOrder is the default order of the providers whose images
// become a performer's portrait, a scene's cover or a studio's logo by
// themselves. The first listed wins. A provider not listed ranks
// after all of them, and artwork Velvet generates itself (a scene's frame
// cover) after every provider. A manual pick is never replaced, and a ready
// image always beats one that is not ready. The owner may change this order;
// it is this one table.
var mainImageProviderOrder = []mainImageProvider{
	{"StashDB", stashBoxEndpoint("stashdb.org")},
	{"ThePornDB", stashBoxEndpoint("theporndb.net")},
	{"other stash-box endpoints", func(provider MetadataProvider) bool {
		return provider.claimAdapter() == MetadataProviderAdapterStashBox
	}},
	{"timestamp.trade", metadataPlugin(MetadataTimestampTradePluginID)},
	{"Babepedia", metadataPlugin(MetadataBabepediaPluginID)},
	{"Boobpedia", metadataPlugin(MetadataBoobpediaPluginID)},
}

// stashBoxEndpoint matches a stash-box provider whose endpoint is on host.
func stashBoxEndpoint(host string) func(MetadataProvider) bool {
	return func(provider MetadataProvider) bool {
		if provider.claimAdapter() != MetadataProviderAdapterStashBox {
			return false
		}
		parsed, err := url.Parse(strings.TrimSpace(provider.Endpoint))
		if err != nil {
			return false
		}
		return strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.") == host
	}
}

// metadataPlugin matches a provider the plugin runs, including one still
// stored under the built-in adapter the plugin replaced.
func metadataPlugin(pluginID string) func(MetadataProvider) bool {
	return func(provider MetadataProvider) bool {
		return (provider.Adapter == MetadataProviderAdapterPlugin && provider.PluginID == pluginID) ||
			retiredMetadataAdapterPlugins[provider.Adapter] == pluginID
	}
}

// mainImageProviderRank is the provider's place in mainImageProviderOrder;
// an unlisted provider ranks after every listed one.
func mainImageProviderRank(provider MetadataProvider) int {
	for rank, entry := range mainImageProviderOrder {
		if entry.matches(provider) {
			return rank
		}
	}
	return len(mainImageProviderOrder)
}

// unknownSourcePosition sorts a candidate whose place in its provider's set
// is not known after every known one.
const unknownSourcePosition = 2147483647

// mainImageOrderSQL is the ORDER BY that picks a target's automatic artwork
// among its candidates c (with their assets a), best first:
//
//  1. ready before not ready;
//  2. a provider's image before artwork Velvet generates itself;
//  3. the provider's place in mainImageProviderOrder;
//  4. for a studio logo, a transparent one first;
//  5. the provider's own order of its images (its first is its primary),
//     unknown last;
//  6. of Velvet's own artwork, the most recently requested;
//  7. the larger source image;
//  8. a stable key.
//
// ranks maps provider keys to their rank; each key is a bound argument.
func mainImageOrderSQL(ranks map[string]int) (string, []any) {
	keys := make([]string, 0, len(ranks))
	for key := range ranks {
		keys = append(keys, key)
	}
	// A stable statement for the same providers.
	sort.Strings(keys)
	rank := strconv.Itoa(len(mainImageProviderOrder))
	args := make([]any, 0, len(keys))
	if len(keys) > 0 {
		cases := make([]string, 0, len(keys))
		for _, key := range keys {
			cases = append(cases, `WHEN ? THEN `+strconv.Itoa(ranks[key]))
			args = append(args, key)
		}
		rank = `CASE split_part(c.priority_key,'/',1) ` + strings.Join(cases, ` `) + ` ELSE ` + rank + ` END`
	}
	provider := `c.recipe_version IN (` + providerArtworkRecipesSQL + `)`
	return `CASE WHEN a.status='ready' THEN 0 ELSE 1 END,
		CASE WHEN ` + provider + ` THEN 0 ELSE 1 END,
		CASE WHEN ` + provider + ` THEN ` + rank + ` ELSE 0 END,
		CASE WHEN c.target_kind='` + string(ArtworkTargetStudio) + `' AND COALESCE(a.image_tone,'')<>'' THEN 0 ELSE 1 END,
		COALESCE(c.source_position,` + strconv.Itoa(unknownSourcePosition) + `),
		CASE WHEN ` + provider + ` THEN '1970-01-01T00:00:00Z' ELSE c.requested_at END DESC,
		COALESCE((SELECT MAX(CAST(i.width AS BIGINT)*i.height) FROM catalog_images i
			WHERE i.blob_id=a.blob_id AND i.library_id=c.library_id),0) DESC,
		c.priority_key,c.asset_id`, args
}

// mainImageProviderRanksTx ranks the library's metadata providers by their key,
// which is how a provider candidate's priority key names its provider.
func (database *Database) mainImageProviderRanksTx(ctx context.Context, tx *sql.Tx,
	libraryID string) (map[string]int, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT provider_key,adapter_kind,plugin_id,endpoint
		FROM metadata_providers WHERE library_id=?`), libraryID)
	if err != nil {
		return nil, fmt.Errorf("list providers to rank artwork: %w", err)
	}
	defer rows.Close()
	ranks := map[string]int{}
	for rows.Next() {
		var provider MetadataProvider
		if err := rows.Scan(&provider.Key, &provider.Adapter, &provider.PluginID, &provider.Endpoint); err != nil {
			return nil, fmt.Errorf("scan provider to rank artwork: %w", err)
		}
		ranks[provider.Key] = mainImageProviderRank(provider)
	}
	return ranks, rows.Err()
}

const (
	// mainImageRankingRepair is the catalog data repair that ranks every
	// target's automatic artwork again (migrationMainImageRanking).
	mainImageRankingRepair = "main_image_ranking"
	// mainImageRankingBatch bounds the targets one batch locks, ranks and
	// announces once for, in one short transaction.
	mainImageRankingBatch = 200
)

// mainImageRankingPause is the pause between batches.
var mainImageRankingPause = 20 * time.Millisecond

// mainImageRankingLockedTarget is a test seam run inside a batch, after a
// target is locked and before it is read and ranked.
var mainImageRankingLockedTarget func(*sql.Tx, ArtworkRecipe)

// providerGalleryPlacementSQL answers, for the candidates of the targets it
// filters (an AND clause over c2) whose place is unknown, the provider's own
// order where a provider gallery holds it: the image's position in the
// provider's gallery linked to the target (a performer's, a studio's or a
// scene's).
const providerGalleryPlacementSQL = `SELECT c2.library_id,c2.target_kind,c2.target_id,c2.role,c2.priority_key,
		MIN(gi.position) AS position
		FROM catalog_artwork_candidates c2
		JOIN catalog_galleries g ON g.library_id=c2.library_id
			AND g.identity_namespace=split_part(c2.priority_key,'/',1)||':gallery'
		JOIN gallery_items gi ON gi.gallery_id=g.id AND gi.image_id=split_part(c2.priority_key,'/',2)
		WHERE c2.source_position IS NULL AND c2.recipe_version IN (` + providerArtworkRecipesSQL + `)
			AND (EXISTS (SELECT 1 FROM gallery_catalog_entities link
					WHERE link.gallery_id=g.id AND link.entity_id=c2.target_id)
				OR EXISTS (SELECT 1 FROM catalog_gallery_scenes link
					WHERE link.gallery_id=g.id AND link.scene_id=c2.target_id))
			%s
		GROUP BY c2.library_id,c2.target_kind,c2.target_id,c2.role,c2.priority_key`

// providerGalleryPositionSQL records the placements providerGalleryPlacementSQL
// answers. The updated row's own place must still be unknown: a refresh that
// recorded the provider's current order after this statement's snapshot,
// and that this statement waited for, keeps it.
// Callers hold the targets' artwork locks, the lock a refresh takes.
const providerGalleryPositionSQL = `UPDATE catalog_artwork_candidates c SET source_position=placed.position
	FROM (` + providerGalleryPlacementSQL + `) placed
	WHERE c.library_id=placed.library_id AND c.target_kind=placed.target_kind AND c.target_id=placed.target_id
		AND c.role=placed.role AND c.priority_key=placed.priority_key AND c.source_position IS NULL`

// recordTargetSourcePositionsTx records the provider order a provider gallery
// still holds for one target's candidates. Caller holds the target's lock.
func (database *Database) recordTargetSourcePositionsTx(ctx context.Context, tx *sql.Tx, target ArtworkRecipe) error {
	if _, err := tx.ExecContext(ctx, database.bind(fmt.Sprintf(providerGalleryPositionSQL,
		`AND c2.library_id=? AND c2.target_kind=? AND c2.target_id=? AND c2.role=?`)), target.LibraryID,
		target.TargetKind, target.TargetID, target.Role); err != nil {
		return fmt.Errorf("record provider artwork positions: %w", err)
	}
	return nil
}

// recordGallerySourcePositionsTx records the order the galleries ids hold for
// their targets' candidates, before the galleries are removed: a portrait
// gallery's positions are the only record of the provider's order for the
// portraits an earlier version imported. It takes
// each target's artwork lock first, in target order, so it never writes a
// candidate a refresh is writing; the update then reads the refresh's order
// and leaves it.
func (database *Database) recordGallerySourcePositionsTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	filter := `AND g.id IN (` + sqlPlaceholders(len(ids)) + `)`
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT DISTINCT library_id,target_kind,target_id,role FROM (`+
		fmt.Sprintf(providerGalleryPlacementSQL, filter)+`) placed ORDER BY library_id,target_kind,target_id,role`),
		args...)
	if err != nil {
		return fmt.Errorf("list portrait gallery targets: %w", err)
	}
	targets := []ArtworkRecipe{}
	for rows.Next() {
		var target ArtworkRecipe
		if err := rows.Scan(&target.LibraryID, &target.TargetKind, &target.TargetID, &target.Role); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan portrait gallery target: %w", err)
		}
		targets = append(targets, target)
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("iterate portrait gallery targets: %w", err)
	}
	for _, target := range targets {
		if err := database.lockArtworkTargetTx(ctx, tx, target); err != nil && !errors.Is(err, ErrArtworkNotFound) {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, database.bind(fmt.Sprintf(providerGalleryPositionSQL, filter)), args...); err != nil {
		return fmt.Errorf("record portrait gallery positions: %w", err)
	}
	return nil
}

// mainImageRankingCursor encodes a target as the repair's cursor.
func mainImageRankingCursor(target ArtworkRecipe) string {
	return strings.Join([]string{target.LibraryID, string(target.TargetKind), target.TargetID, target.Role}, "|")
}

// RankMainImagesBatch ranks the automatic artwork of up to limit targets after
// the repair's cursor again (migrationMainImageRanking), in one transaction:
// each target is locked (lockArtworkTargetTx), so a person's selection made
// meanwhile either commits first and is kept or waits for the batch, then its
// provider order is recorded where a provider gallery still holds it, and it
// is ranked by mainImageOrderSQL. A manual or a person's selection is never
// replaced, and a ready binding never gives way to one that is not ready. The
// batch announces one catalog change if it changed anything and advances the
// cursor. It waits for the portrait gallery cleanup, which records the order
// those galleries hold before removing them. It reports whether the repair is
// complete and how many bindings it changed.
func (database *Database) RankMainImagesBatch(ctx context.Context, limit int) (bool, int, error) {
	if limit < 1 {
		limit = mainImageRankingBatch
	}
	batch, err := database.beginCatalogDataRepairBatch(ctx, mainImageRankingRepair)
	if err != nil {
		return false, 0, err
	}
	defer batch.release()
	if !batch.pending {
		return true, 0, nil
	}
	tx, work := batch.tx, batch.work
	after := strings.SplitN(batch.cursor, "|", 4)
	for len(after) < 4 {
		after = append(after, "")
	}
	rows, err := tx.QueryContext(work, database.bind(`SELECT DISTINCT library_id,target_kind,target_id,role
		FROM catalog_artwork_candidates WHERE (library_id,target_kind,target_id,role) > (?,?,?,?)
		ORDER BY library_id,target_kind,target_id,role LIMIT ?`), after[0], after[1], after[2], after[3], limit)
	if err != nil {
		return false, 0, fmt.Errorf("list artwork targets to rank: %w", err)
	}
	targets := []ArtworkRecipe{}
	for rows.Next() {
		var target ArtworkRecipe
		if err := rows.Scan(&target.LibraryID, &target.TargetKind, &target.TargetID, &target.Role); err != nil {
			_ = rows.Close()
			return false, 0, fmt.Errorf("scan artwork target to rank: %w", err)
		}
		targets = append(targets, target)
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, 0, fmt.Errorf("iterate artwork targets to rank: %w", err)
	}
	if len(targets) == 0 {
		if err := batch.complete(database, mainImageRankingRepair); err != nil {
			return false, 0, err
		}
		return true, 0, batch.commit(mainImageRankingRepair)
	}
	ranks := map[string]map[string]int{}
	changed := 0
	for _, target := range targets {
		if err := database.lockArtworkTargetTx(work, tx, target); errors.Is(err, ErrArtworkNotFound) {
			continue
		} else if err != nil {
			return false, 0, err
		}
		if mainImageRankingLockedTarget != nil {
			mainImageRankingLockedTarget(tx, target)
		}
		libraryRanks, known := ranks[target.LibraryID]
		if !known {
			if libraryRanks, err = database.mainImageProviderRanksTx(work, tx, target.LibraryID); err != nil {
				return false, 0, err
			}
			ranks[target.LibraryID] = libraryRanks
		}
		if err := database.recordTargetSourcePositionsTx(work, tx, target); err != nil {
			return false, 0, err
		}
		moved, err := database.rankArtworkCandidatesTx(work, tx, target, libraryRanks)
		if err != nil {
			return false, 0, err
		}
		if moved {
			changed++
		}
	}
	if changed > 0 {
		if err := database.enqueueCatalogChangedTx(work, tx, "catalog.artwork",
			json.RawMessage(`{"operation":"provider_selected"}`)); err != nil {
			return false, 0, fmt.Errorf("announce re-ranked artwork: %w", err)
		}
	}
	if err := batch.advance(database, mainImageRankingRepair, mainImageRankingCursor(targets[len(targets)-1])); err != nil {
		return false, 0, err
	}
	if err := batch.commit(mainImageRankingRepair); err != nil {
		return false, 0, err
	}
	return false, changed, nil
}

// RunMainImageRanking ranks every target's automatic artwork again, batch by
// batch, until the repair is complete or ctx ends, and reports how many
// bindings it changed. It does nothing while the portrait gallery cleanup is
// still pending, so the order those galleries hold is recorded first.
func (database *Database) RunMainImageRanking(ctx context.Context) (int, error) {
	if cleaned, err := database.CatalogDataRepairComplete(ctx, performerPortraitGalleryRepair); err != nil || !cleaned {
		return 0, err
	}
	total := 0
	err := runCatalogDataRepair(ctx, mainImageRankingPause, func(ctx context.Context) (bool, error) {
		done, changed, err := database.RankMainImagesBatch(ctx, 0)
		total += changed
		return done, err
	})
	return total, err
}

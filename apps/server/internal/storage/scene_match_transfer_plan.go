package storage

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const sceneMatchTransferVersion = 1

// SceneMatchTransferPreview describes the shared video evidence and the
// identities an apply would attach. Fingerprint also covers the provider
// configuration and current alias ownership the plan was based on.
type SceneMatchTransferPreview struct {
	Version         int                          `json:"version"`
	SourceLibraryID string                       `json:"sourceLibraryId"`
	TargetLibraryID string                       `json:"targetLibraryId"`
	Fingerprint     string                       `json:"fingerprint"`
	Totals          SceneMatchTransferTotals     `json:"totals"`
	Pairs           []SceneMatchTransferPair     `json:"pairs"`
	Ambiguous       []SceneMatchTransferBlob     `json:"ambiguous"`
	Attachments     []SceneMatchTransferAction   `json:"attachments"`
	Conflicts       []SceneMatchTransferConflict `json:"conflicts"`
}

type SceneMatchTransferTotals struct {
	Pairs                int            `json:"pairs"`
	Ambiguous            int            `json:"ambiguousBlobs"`
	AttachByProvider     map[string]int `json:"attachByProvider"`
	WithoutRefresh       int            `json:"withoutRefresh"`
	Conflicts            int            `json:"conflicts"`
	ScenesAlreadyMatched int            `json:"scenesAlreadyMatched"`
}

type SceneMatchTransferPair struct {
	SourceSceneID string   `json:"sourceSceneId"`
	TargetSceneID string   `json:"targetSceneId"`
	BlobIDs       []string `json:"blobIds"`
}

type SceneMatchTransferBlob struct {
	BlobID         string   `json:"blobId"`
	SourceSceneIDs []string `json:"sourceSceneIds"`
	TargetSceneIDs []string `json:"targetSceneIds"`
}

type SceneMatchTransferAction struct {
	SourceSceneID string `json:"sourceSceneId"`
	TargetSceneID string `json:"targetSceneId"`
	Provider      string `json:"provider"`
	Namespace     string `json:"namespace"`
	ExternalID    string `json:"externalId"`
	ProviderID    string `json:"providerId,omitempty"`
}

type SceneMatchTransferConflict struct {
	SourceSceneID     string   `json:"sourceSceneId"`
	TargetSceneID     string   `json:"targetSceneId"`
	Provider          string   `json:"provider"`
	Reason            string   `json:"reason"`
	SourceExternalIDs []string `json:"sourceExternalIds"`
	TargetExternalIDs []string `json:"targetExternalIds,omitempty"`
	OtherTargetScenes []string `json:"otherTargetScenes,omitempty"`
}

type sceneTransferProvider struct {
	LibraryID, ID, Key, Endpoint, Adapter, PluginID, RefreshPolicy, UpdatedAt string
}

type sceneTransferAlias struct {
	LibraryID, SceneID, Provider, Namespace, ExternalID, CreatedAt string
}

type sceneTransferDecision struct {
	ProviderID, SceneID, ExternalID, Status string
}

type sceneMatchTransferInputs struct {
	Blobs     []SceneMatchTransferBlob
	Providers []sceneTransferProvider
	Aliases   []sceneTransferAlias
	Decisions []sceneTransferDecision
}

func (database *Database) planSceneMatchTransferTx(ctx context.Context, tx *sql.Tx, source, target string) (
	SceneMatchTransferPreview, map[string]sceneTransferProvider, error) {
	var libraryCount int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM libraries WHERE id IN (?,?)`), source, target).
		Scan(&libraryCount); err != nil {
		return SceneMatchTransferPreview{}, nil, fmt.Errorf("find scene match transfer libraries: %w", err)
	}
	if libraryCount != 2 {
		return SceneMatchTransferPreview{}, nil, ErrLibraryNotFound
	}
	blobs, err := database.sceneTransferBlobsTx(ctx, tx, source, target)
	if err != nil {
		return SceneMatchTransferPreview{}, nil, err
	}
	providers, err := database.sceneTransferProvidersTx(ctx, tx, source, target)
	if err != nil {
		return SceneMatchTransferPreview{}, nil, err
	}
	providerGroups := map[string]map[string]string{source: {}, target: {}}
	providersByID := make(map[string]sceneTransferProvider, len(providers))
	targetProviders := map[string][]sceneTransferProvider{}
	for _, provider := range providers {
		endpoint := StashBoxEndpointNamespace(provider.Endpoint, "scene")
		group := sceneTransferProviderGroup(provider.Key)
		if group == "" {
			group = endpoint
			if group == "" {
				group = provider.Key
			}
			if canonical := sceneTransferProviderGroup(group); canonical != "" {
				group = canonical
			}
		}
		providerGroups[provider.LibraryID][provider.Key] = group
		if endpoint != "" && metadataClaimAdapter(provider.Adapter, provider.PluginID) == MetadataProviderAdapterStashBox {
			providerGroups[provider.LibraryID][endpoint] = group
		}
		providersByID[provider.ID] = provider
		if provider.LibraryID == target {
			targetProviders[group] = append(targetProviders[group], provider)
		}
	}

	aliases, err := database.sceneTransferAliasesTx(ctx, tx, source, target, providerGroups)
	if err != nil {
		return SceneMatchTransferPreview{}, nil, err
	}
	inputs := sceneMatchTransferInputs{Blobs: blobs, Providers: providers, Aliases: aliases}
	preview, err := database.buildSceneMatchTransferPreview(ctx, tx, source, target, &inputs, targetProviders)
	if err != nil {
		return SceneMatchTransferPreview{}, nil, err
	}
	encoded, err := json.Marshal(struct {
		Preview SceneMatchTransferPreview
		Inputs  sceneMatchTransferInputs
	}{preview, inputs})
	if err != nil {
		return SceneMatchTransferPreview{}, nil, fmt.Errorf("encode scene match transfer inputs: %w", err)
	}
	digest := sha256.Sum256(encoded)
	preview.Fingerprint = hex.EncodeToString(digest[:])
	return preview, providersByID, nil
}

func (database *Database) sceneTransferBlobsTx(ctx context.Context, tx *sql.Tx, source, target string) ([]SceneMatchTransferBlob, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`WITH shared AS (
			SELECT blob_id FROM scanner_renditions WHERE library_id=?
			INTERSECT
			SELECT blob_id FROM scanner_renditions WHERE library_id=?
		)
		SELECT DISTINCT r.blob_id,r.library_id,r.scene_id FROM scanner_renditions r
		JOIN shared ON shared.blob_id=r.blob_id
		JOIN scenes s ON s.id=r.scene_id AND s.library_id=r.library_id
		WHERE r.library_id IN (?,?)
			AND NOT EXISTS (SELECT 1 FROM scene_identity_merges m WHERE m.source_scene_id=s.id)
		ORDER BY r.blob_id,r.library_id,r.scene_id`), source, target, source, target)
	if err != nil {
		return nil, fmt.Errorf("read shared scene video blobs: %w", err)
	}
	defer rows.Close()
	blobs := []SceneMatchTransferBlob{}
	for rows.Next() {
		var blobID, libraryID, sceneID string
		if err := rows.Scan(&blobID, &libraryID, &sceneID); err != nil {
			return nil, fmt.Errorf("scan shared scene video blob: %w", err)
		}
		if len(blobs) == 0 || blobs[len(blobs)-1].BlobID != blobID {
			blobs = append(blobs, SceneMatchTransferBlob{BlobID: blobID, SourceSceneIDs: []string{}, TargetSceneIDs: []string{}})
		}
		blob := &blobs[len(blobs)-1]
		if libraryID == source {
			blob.SourceSceneIDs = append(blob.SourceSceneIDs, sceneID)
		} else {
			blob.TargetSceneIDs = append(blob.TargetSceneIDs, sceneID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate shared scene video blobs: %w", err)
	}
	return blobs, nil
}

func (database *Database) sceneTransferProvidersTx(ctx context.Context, tx *sql.Tx, source, target string) ([]sceneTransferProvider, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT library_id,id,provider_key,endpoint,adapter_kind,plugin_id,refresh_policy,updated_at
		FROM metadata_providers WHERE library_id IN (?,?) AND (
			provider_key IN ('stashdb','theporndb','fansdb') OR adapter_kind=? OR plugin_id=?
		) ORDER BY library_id,provider_key,id`), source, target, MetadataProviderAdapterStashBox, MetadataStashBoxPluginID)
	if err != nil {
		return nil, fmt.Errorf("read scene match transfer providers: %w", err)
	}
	defer rows.Close()
	providers := []sceneTransferProvider{}
	for rows.Next() {
		var provider sceneTransferProvider
		if err := rows.Scan(&provider.LibraryID, &provider.ID, &provider.Key, &provider.Endpoint, &provider.Adapter,
			&provider.PluginID, &provider.RefreshPolicy, &provider.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan scene match transfer provider: %w", err)
		}
		providers = append(providers, provider)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scene match transfer providers: %w", err)
	}
	return providers, nil
}

func (database *Database) sceneTransferAliasesTx(ctx context.Context, tx *sql.Tx, source, target string,
	providerGroups map[string]map[string]string) ([]sceneTransferAlias, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT a.library_id,a.scene_id,a.namespace,a.external_id,a.created_at
		FROM scene_external_aliases a
		WHERE a.library_id IN (?,?)
		ORDER BY a.library_id,a.scene_id,a.namespace,a.external_id`), source, target)
	if err != nil {
		return nil, fmt.Errorf("read scene match transfer identities: %w", err)
	}
	defer rows.Close()
	aliases := []sceneTransferAlias{}
	for rows.Next() {
		var alias sceneTransferAlias
		if err := rows.Scan(&alias.LibraryID, &alias.SceneID, &alias.Namespace, &alias.ExternalID, &alias.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan scene match transfer identity: %w", err)
		}
		alias.Provider = providerGroups[alias.LibraryID][alias.Namespace]
		if alias.Provider == "" {
			alias.Provider = sceneTransferProviderGroup(alias.Namespace)
		}
		if alias.Provider != "" {
			aliases = append(aliases, alias)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scene match transfer identities: %w", err)
	}
	return aliases, nil
}

func sceneTransferProviderGroup(namespace string) string {
	switch namespace {
	case "stashdb", "stash-box:stashdb.org:scene":
		return "stashdb"
	case "theporndb", "stash-box:theporndb.net:scene", "stash-box:theporndb.com:scene":
		return "theporndb"
	case "fansdb", "stash-box:fansdb.cc:scene":
		return "fansdb"
	}
	if strings.HasPrefix(namespace, "stash-box:") && strings.HasSuffix(namespace, ":scene") {
		return namespace
	}
	return ""
}

// Pair each scene with a single counterpart even if they share several
// renditions. A shared blob with multiple owners or competing counterparts
// would let the same target receive incompatible scene identities.
func pairSceneTransferBlobs(blobs []SceneMatchTransferBlob) ([]SceneMatchTransferPair, []SceneMatchTransferBlob) {
	type scenePair struct{ source, target string }
	sources, targets := map[string]string{}, map[string]string{}
	for _, blob := range blobs {
		for _, source := range blob.SourceSceneIDs {
			if len(blob.SourceSceneIDs) != 1 || len(blob.TargetSceneIDs) != 1 {
				sources[source] = ""
			} else if previous, exists := sources[source]; !exists || previous == blob.TargetSceneIDs[0] {
				sources[source] = blob.TargetSceneIDs[0]
			} else {
				sources[source] = ""
			}
		}
		for _, target := range blob.TargetSceneIDs {
			if len(blob.SourceSceneIDs) != 1 || len(blob.TargetSceneIDs) != 1 {
				targets[target] = ""
			} else if previous, exists := targets[target]; !exists || previous == blob.SourceSceneIDs[0] {
				targets[target] = blob.SourceSceneIDs[0]
			} else {
				targets[target] = ""
			}
		}
	}
	matched := map[scenePair][]string{}
	ambiguous := []SceneMatchTransferBlob{}
	for _, blob := range blobs {
		if len(blob.SourceSceneIDs) != 1 || len(blob.TargetSceneIDs) != 1 ||
			sources[blob.SourceSceneIDs[0]] == "" || targets[blob.TargetSceneIDs[0]] == "" {
			ambiguous = append(ambiguous, blob)
			continue
		}
		key := scenePair{blob.SourceSceneIDs[0], blob.TargetSceneIDs[0]}
		matched[key] = append(matched[key], blob.BlobID)
	}
	pairs := make([]SceneMatchTransferPair, 0, len(matched))
	for pair, blobIDs := range matched {
		pairs = append(pairs, SceneMatchTransferPair{pair.source, pair.target, blobIDs})
	}
	slices.SortFunc(pairs, func(a, b SceneMatchTransferPair) int { return cmp.Compare(a.SourceSceneID, b.SourceSceneID) })
	return pairs, ambiguous
}

func (database *Database) buildSceneMatchTransferPreview(ctx context.Context, tx *sql.Tx, source, target string,
	inputs *sceneMatchTransferInputs, targetProviders map[string][]sceneTransferProvider) (SceneMatchTransferPreview, error) {
	pairs, ambiguous := pairSceneTransferBlobs(inputs.Blobs)
	report := SceneMatchTransferPreview{
		Version: sceneMatchTransferVersion, SourceLibraryID: source, TargetLibraryID: target,
		Pairs: pairs, Ambiguous: ambiguous, Attachments: []SceneMatchTransferAction{}, Conflicts: []SceneMatchTransferConflict{},
		Totals: SceneMatchTransferTotals{Pairs: len(pairs), Ambiguous: len(ambiguous), AttachByProvider: map[string]int{}},
	}
	type providerIdentity struct{ library, provider, externalID string }
	byScene := map[string]map[string][]sceneTransferAlias{}
	owners := map[providerIdentity][]string{}
	for _, alias := range inputs.Aliases {
		if byScene[alias.SceneID] == nil {
			byScene[alias.SceneID] = map[string][]sceneTransferAlias{}
		}
		byScene[alias.SceneID][alias.Provider] = append(byScene[alias.SceneID][alias.Provider], alias)
		identity := providerIdentity{alias.LibraryID, alias.Provider, alias.ExternalID}
		owners[identity] = append(owners[identity], alias.SceneID)
	}
	for _, pair := range pairs {
		sourceAliases, targetAliases := byScene[pair.SourceSceneID], byScene[pair.TargetSceneID]
		if len(targetAliases) > 0 {
			report.Totals.ScenesAlreadyMatched++
		}
		for _, provider := range slices.Sorted(maps.Keys(sourceAliases)) {
			sourceIDs := sceneTransferExternalIDs(sourceAliases[provider])
			targetIDs := sceneTransferExternalIDs(targetAliases[provider])
			otherOwners := sortedUniqueStrings(owners[providerIdentity{target, provider, sourceIDs[0]}])
			sourceOwners := sortedUniqueStrings(owners[providerIdentity{source, provider, sourceIDs[0]}])
			configured := targetProviders[provider]

			reason := ""
			switch {
			case len(sourceIDs) != 1:
				reason = "multiple_source_ids"
			case len(targetIDs) == 1 && targetIDs[0] == sourceIDs[0]:
				continue
			case len(targetIDs) != 0:
				reason = "target_has_different_id"
			case len(sourceOwners) != 1:
				reason = "id_owned_by_multiple_source_scenes"
			case len(otherOwners) != 0:
				reason = "id_owned_by_another_target_scene"
			}
			if reason != "" {
				report.Conflicts = append(report.Conflicts, SceneMatchTransferConflict{
					pair.SourceSceneID, pair.TargetSceneID, provider, reason, sourceIDs, targetIDs, otherOwners,
				})
				continue
			}
			for _, config := range configured {
				decision, err := database.metadataMatchDecision(ctx, tx, config.ID, pair.TargetSceneID, sourceIDs[0], false)
				if err != nil {
					return SceneMatchTransferPreview{}, err
				}
				inputs.Decisions = append(inputs.Decisions, sceneTransferDecision{config.ID, pair.TargetSceneID, sourceIDs[0], decision})
				if decision == MetadataMatchUnmatched || decision == MetadataMatchKeepSeparate {
					reason = "target_match_rejected"
				}
			}
			providerIndex := slices.IndexFunc(configured, func(p sceneTransferProvider) bool { return p.Key == provider })
			if reason == "" && providerIndex < 0 && len(configured) > 1 {
				reason = "multiple_target_providers"
			}
			if reason != "" {
				report.Conflicts = append(report.Conflicts, SceneMatchTransferConflict{
					SourceSceneID: pair.SourceSceneID, TargetSceneID: pair.TargetSceneID, Provider: provider,
					Reason: reason, SourceExternalIDs: sourceIDs,
				})
				continue
			}
			action := SceneMatchTransferAction{
				SourceSceneID: pair.SourceSceneID, TargetSceneID: pair.TargetSceneID, Provider: provider,
				Namespace: sourceAliases[provider][0].Namespace, ExternalID: sourceIDs[0],
			}
			if providerIndex < 0 && len(configured) == 1 {
				providerIndex = 0
			}
			if providerIndex >= 0 {
				action.Namespace, action.ProviderID = configured[providerIndex].Key, configured[providerIndex].ID
			} else {
				report.Totals.WithoutRefresh++
			}
			report.Attachments = append(report.Attachments, action)
			report.Totals.AttachByProvider[provider]++
		}
	}
	report.Totals.Conflicts = len(report.Conflicts)
	return report, nil
}

func sceneTransferExternalIDs(aliases []sceneTransferAlias) []string {
	ids := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		ids = append(ids, alias.ExternalID)
	}
	return sortedUniqueStrings(ids)
}

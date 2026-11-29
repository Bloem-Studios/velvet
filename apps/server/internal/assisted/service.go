package assisted

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/filenameparser"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	filenameParser        = "velvet-filename"
	filenameParserVersion = filenameparser.Version
	autoTagParser         = "velvet-path-match"
	autoTagParserVersion  = "1.0.0"
	maximumPreviewScenes  = 500
	maximumPreviewSources = 100
	maximumExclusions     = 500
)

type SceneInput struct {
	SceneID         string
	Title           string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Managed         bool
	Locations       []SceneLocationInput
	RelationshipIDs []string
	ExistingClaims  []ExistingClaim
}

type ExistingClaim struct {
	Kind, Field, TargetEntityID, Provider, ProviderVersion, EvidenceDigest string
}

type SceneLocationInput struct {
	SourceID     string
	RelativePath string
}

type PreviewTarget struct {
	ID       string
	Kind     storage.CatalogEntityKind
	Name     string
	ParentID string
}

type CreatePreviewParams struct {
	LibraryID      string
	Type           PreviewType
	Parser         string
	ParserVersion  string
	ScopeJSON      []byte
	EvidenceDigest string
	Counts         PreviewCounts
	Proposals      []Proposal
}

type Repository interface {
	ListAssistedSceneInputs(context.Context, string, []string, []string, string, string, int) ([]SceneInput, error)
	ListAssistedTargets(context.Context, string, []storage.CatalogEntityKind) ([]PreviewTarget, error)
	CreateAssistedPreview(context.Context, CreatePreviewParams) (Preview, error)
	GetAssistedPreview(context.Context, string, string) (Preview, error)
}

type Service struct {
	repository Repository
}

func New(repository Repository) *Service {
	return &Service{repository: repository}
}

func (service *Service) GetPreview(ctx context.Context, libraryID, previewID string) (Preview, error) {
	libraryID = strings.TrimSpace(libraryID)
	previewID = strings.TrimSpace(previewID)
	if libraryID == "" || previewID == "" {
		return Preview{}, ErrInvalidPreview
	}
	return service.repository.GetAssistedPreview(ctx, libraryID, previewID)
}

func (service *Service) PreviewFilename(
	ctx context.Context,
	libraryID string,
	params FilenamePreviewParams,
) (Preview, error) {
	libraryID = strings.TrimSpace(libraryID)
	if libraryID == "" || invalidIdentifiers(params.SceneIDs, maximumPreviewScenes) {
		return Preview{}, ErrInvalidPreview
	}
	scenes, err := service.repository.ListAssistedSceneInputs(
		ctx, libraryID, normalizedIdentifiers(params.SceneIDs), nil, filenameParser,
		filenameParserVersion, maximumPreviewScenes)
	if err != nil {
		return Preview{}, err
	}
	targets, err := service.repository.ListAssistedTargets(ctx, libraryID,
		[]storage.CatalogEntityKind{storage.CatalogEntityPerformer, storage.CatalogEntityStudio, storage.CatalogEntityTag})
	if err != nil {
		return Preview{}, err
	}
	proposals := filterExistingChanges(filenameProposals(scenes, targets), scenes,
		filenameParser, filenameParserVersion)
	scope, err := json.Marshal(struct {
		SceneIDs []string `json:"sceneIds"`
	}{SceneIDs: normalizedIdentifiers(params.SceneIDs)})
	if err != nil {
		return Preview{}, err
	}
	counts := countProposals(proposals)
	counts.Scenes = int64(len(scenes))
	digest := proposalDigest(proposals)
	preview, err := service.repository.CreateAssistedPreview(ctx, CreatePreviewParams{
		LibraryID: libraryID, Type: PreviewFilename, Parser: filenameParser,
		ParserVersion: filenameParserVersion, ScopeJSON: scope, EvidenceDigest: digest,
		Counts: counts, Proposals: proposals,
	})
	if err != nil {
		return Preview{}, err
	}
	preview.EvidenceDigest = digest
	preview.Counts = counts
	return preview, nil
}

func (service *Service) PreviewAutoTag(
	ctx context.Context,
	libraryID string,
	params AutoTagPreviewParams,
) (Preview, error) {
	libraryID = strings.TrimSpace(libraryID)
	kinds, validKinds := normalizeTargetKinds(params.TargetKinds)
	if libraryID == "" || !params.DryRun || !validKinds ||
		invalidIdentifiers(params.SceneIDs, maximumPreviewScenes) ||
		invalidIdentifiers(params.SourceIDs, maximumPreviewSources) ||
		invalidIdentifiers(params.ExcludedEntityIDs, maximumExclusions) {
		return Preview{}, ErrInvalidPreview
	}
	sceneIDs := normalizedIdentifiers(params.SceneIDs)
	sourceIDs := normalizedIdentifiers(params.SourceIDs)
	excludedIDs := normalizedIdentifiers(params.ExcludedEntityIDs)
	scenes, err := service.repository.ListAssistedSceneInputs(
		ctx, libraryID, sceneIDs, sourceIDs, autoTagParser, autoTagParserVersion,
		maximumPreviewScenes)
	if err != nil {
		return Preview{}, err
	}
	targets, err := service.repository.ListAssistedTargets(ctx, libraryID, kinds)
	if err != nil {
		return Preview{}, err
	}
	proposals := filterExistingChanges(
		autoTagProposals(scenes, targets, kinds, excludedIDs, params.IncludeAncestors),
		scenes, autoTagParser, autoTagParserVersion)
	scope, err := json.Marshal(struct {
		SceneIDs          []string `json:"sceneIds"`
		SourceIDs         []string `json:"sourceIds"`
		TargetKinds       []string `json:"targetKinds"`
		ExcludedEntityIDs []string `json:"excludedEntityIds"`
		IncludeAncestors  bool     `json:"includeAncestors"`
		DryRun            bool     `json:"dryRun"`
	}{SceneIDs: sceneIDs, SourceIDs: sourceIDs, TargetKinds: catalogKindStrings(kinds),
		ExcludedEntityIDs: excludedIDs, IncludeAncestors: params.IncludeAncestors, DryRun: true})
	if err != nil {
		return Preview{}, err
	}
	counts := countProposals(proposals)
	counts.Scenes = int64(len(scenes))
	digest := proposalDigest(proposals)
	preview, err := service.repository.CreateAssistedPreview(ctx, CreatePreviewParams{
		LibraryID: libraryID, Type: PreviewAutoTag, Parser: autoTagParser,
		ParserVersion: autoTagParserVersion, ScopeJSON: scope, EvidenceDigest: digest,
		Counts: counts, Proposals: proposals,
	})
	if err != nil {
		return Preview{}, err
	}
	preview.EvidenceDigest = digest
	preview.Counts = counts
	return preview, nil
}

func autoTagProposals(scenes []SceneInput, targets []PreviewTarget, kinds []storage.CatalogEntityKind,
	excludedIDs []string, includeAncestors bool) []Proposal {
	allowedKinds := map[storage.CatalogEntityKind]bool{}
	for _, kind := range kinds {
		allowedKinds[kind] = true
	}
	byID := make(map[string]PreviewTarget, len(targets))
	children := map[string][]string{}
	for _, target := range targets {
		if !allowedKinds[target.Kind] {
			continue
		}
		byID[target.ID] = target
		if target.ParentID != "" {
			children[target.ParentID] = append(children[target.ParentID], target.ID)
		}
	}
	excluded := map[string]bool{}
	var excludeTree func(string)
	excludeTree = func(id string) {
		if excluded[id] {
			return
		}
		excluded[id] = true
		for _, childID := range children[id] {
			excludeTree(childID)
		}
	}
	for _, id := range excludedIDs {
		excludeTree(id)
	}
	sortedScenes := append([]SceneInput(nil), scenes...)
	sort.Slice(sortedScenes, func(left, right int) bool { return sortedScenes[left].SceneID < sortedScenes[right].SceneID })
	proposals := []Proposal{}
	for _, scene := range sortedScenes {
		locations := append([]SceneLocationInput(nil), scene.Locations...)
		sort.Slice(locations, func(left, right int) bool {
			if locations[left].RelativePath == locations[right].RelativePath {
				return locations[left].SourceID < locations[right].SourceID
			}
			return locations[left].RelativePath < locations[right].RelativePath
		})
		for _, location := range locations {
			for _, target := range targets {
				if !allowedKinds[target.Kind] || excluded[target.ID] || !pathContainsName(location.RelativePath, target.Name) {
					continue
				}
				evidence := autoTagEvidence(location.RelativePath, target.Name)
				proposals = append(proposals, targetProposal(scene.SceneID, target, evidence))
				if includeAncestors {
					visited := map[string]bool{target.ID: true}
					parentID := target.ParentID
					for parentID != "" && !visited[parentID] {
						visited[parentID] = true
						parent, exists := byID[parentID]
						if !exists || excluded[parentID] {
							break
						}
						ancestorEvidence := evidence
						ancestorEvidence.MatchedValue = target.Name + " → " + parent.Name
						proposals = append(proposals, targetProposal(scene.SceneID, parent, ancestorEvidence))
						parentID = parent.ParentID
					}
				}
			}
		}
	}
	sort.SliceStable(proposals, func(left, right int) bool {
		return proposalSortKey(proposals[left]) < proposalSortKey(proposals[right])
	})
	return deduplicateProposals(proposals)
}

func targetProposal(sceneID string, target PreviewTarget, evidence ProposalEvidence) Proposal {
	return Proposal{SceneID: sceneID, Kind: ProposalRelationship, TargetEntityID: target.ID,
		TargetKind: string(target.Kind), TargetName: target.Name, ValueJSON: json.RawMessage("null"),
		Confidence: 0.9, Evidence: evidence}
}

func filterExistingChanges(proposals []Proposal, scenes []SceneInput, provider,
	providerVersion string) []Proposal {
	byScene := make(map[string]SceneInput, len(scenes))
	for _, scene := range scenes {
		byScene[scene.SceneID] = scene
	}
	result := make([]Proposal, 0, len(proposals))
	for _, proposal := range proposals {
		scene, exists := byScene[proposal.SceneID]
		if !exists || proposal.Conflict {
			result = append(result, proposal)
			continue
		}
		claimExists := false
		for _, claim := range scene.ExistingClaims {
			if claim.Kind == string(proposal.Kind) && claim.Field == proposal.Field &&
				claim.TargetEntityID == proposal.TargetEntityID && claim.Provider == provider &&
				claim.ProviderVersion == providerVersion &&
				claim.EvidenceDigest == proposal.Evidence.InputDigest {
				claimExists = true
				break
			}
		}
		if proposal.Kind == ProposalRelationship {
			proposal.RelationshipPresent = containsIdentifier(scene.RelationshipIDs, proposal.TargetEntityID)
			// An exact historical claim with no current relationship means an administrator
			// removed the assisted relationship. That removal is authoritative on reruns.
			if claimExists {
				continue
			}
		} else if claimExists {
			if proposal.Field != "title" || proposalTitleEquals(proposal, scene.Title) {
				continue
			}
		}
		result = append(result, proposal)
	}
	return result
}

func containsIdentifier(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func proposalTitleEquals(proposal Proposal, title string) bool {
	var proposed string
	return json.Unmarshal(proposal.ValueJSON, &proposed) == nil &&
		normalizeMatch(proposed) == normalizeMatch(title)
}

func autoTagEvidence(relativePath, matchedValue string) ProposalEvidence {
	evidence := filenameEvidence(relativePath)
	evidence.Origin = "auto_tag"
	evidence.Version = autoTagParserVersion
	evidence.MatchedValue = matchedValue
	return evidence
}

func pathContainsName(relativePath, name string) bool {
	normalizePath := func(value string) string {
		value = strings.Map(func(character rune) rune {
			if (character >= 'a' && character <= 'z') ||
				(character >= 'A' && character <= 'Z') ||
				(character >= '0' && character <= '9') {
				return character
			}
			return ' '
		}, value)
		return normalizeMatch(value)
	}
	pathWords := " " + normalizePath(relativePath) + " "
	nameWords := normalizePath(name)
	return nameWords != "" && strings.Contains(pathWords, " "+nameWords+" ")
}

func normalizeTargetKinds(values []string) ([]storage.CatalogEntityKind, bool) {
	if len(values) < 1 || len(values) > 3 {
		return nil, false
	}
	seen := map[storage.CatalogEntityKind]bool{}
	result := make([]storage.CatalogEntityKind, 0, len(values))
	for _, value := range values {
		kind := storage.CatalogEntityKind(strings.TrimSpace(value))
		if kind != storage.CatalogEntityPerformer && kind != storage.CatalogEntityStudio &&
			kind != storage.CatalogEntityTag {
			return nil, false
		}
		if seen[kind] {
			return nil, false
		}
		seen[kind] = true
		result = append(result, kind)
	}
	sort.Slice(result, func(left, right int) bool { return result[left] < result[right] })
	return result, true
}

func catalogKindStrings(values []storage.CatalogEntityKind) []string {
	result := make([]string, len(values))
	for index, value := range values {
		result[index] = string(value)
	}
	return result
}

func filenameProposals(scenes []SceneInput, targets []PreviewTarget) []Proposal {
	targetIndex := make(map[string]PreviewTarget, len(targets))
	for _, target := range targets {
		key := string(target.Kind) + ":" + normalizeMatch(target.Name)
		if _, exists := targetIndex[key]; !exists {
			targetIndex[key] = target
		}
	}
	sortedScenes := append([]SceneInput(nil), scenes...)
	sort.Slice(sortedScenes, func(left, right int) bool { return sortedScenes[left].SceneID < sortedScenes[right].SceneID })
	proposals := []Proposal{}
	for _, scene := range sortedScenes {
		locations := append([]SceneLocationInput(nil), scene.Locations...)
		sort.Slice(locations, func(left, right int) bool {
			if locations[left].RelativePath == locations[right].RelativePath {
				return locations[left].SourceID < locations[right].SourceID
			}
			return locations[left].RelativePath < locations[right].RelativePath
		})
		for _, location := range locations {
			parsed := filenameparser.Parse(filenameparser.Input{RelativePath: location.RelativePath})
			evidence := filenameEvidence(location.RelativePath)
			if parsed.Title != "" {
				conflict := !scene.Managed || !scene.CreatedAt.Equal(scene.UpdatedAt)
				reason := ""
				if conflict {
					reason = "scene title has an authoritative edit"
				}
				proposals = append(proposals, fieldProposal(scene.SceneID, "title", parsed.Title,
					parsed.Confidence, conflict, reason, evidence))
			}
			if parsed.Date != "" {
				proposals = append(proposals, fieldProposal(scene.SceneID, "date", parsed.Date, 0.98, false, "", evidence))
			}
			proposals = append(proposals, relationshipProposal(scene.SceneID, storage.CatalogEntityStudio,
				parsed.Studio, targetIndex, evidence)...)
			for _, name := range parsed.Performers {
				proposals = append(proposals, relationshipProposal(scene.SceneID, storage.CatalogEntityPerformer,
					name, targetIndex, evidence)...)
			}
			for _, name := range parsed.Tags {
				proposals = append(proposals, relationshipProposal(scene.SceneID, storage.CatalogEntityTag,
					name, targetIndex, evidence)...)
			}
		}
	}
	markDivergentFields(proposals)
	sort.SliceStable(proposals, func(left, right int) bool {
		leftKey := proposalSortKey(proposals[left])
		rightKey := proposalSortKey(proposals[right])
		return leftKey < rightKey
	})
	return deduplicateProposals(proposals)
}

func fieldProposal(sceneID, field, value string, confidence float64, conflict bool, reason string,
	evidence ProposalEvidence) Proposal {
	encoded, _ := json.Marshal(value)
	return Proposal{SceneID: sceneID, Kind: ProposalField, Field: field, ValueJSON: encoded,
		Confidence: confidence, Conflict: conflict, ConflictReason: reason, Evidence: evidence}
}

func relationshipProposal(sceneID string, kind storage.CatalogEntityKind, name string,
	targets map[string]PreviewTarget, evidence ProposalEvidence) []Proposal {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	target, found := targets[string(kind)+":"+normalizeMatch(name)]
	proposal := Proposal{SceneID: sceneID, Kind: ProposalRelationship, TargetKind: string(kind),
		TargetName: name, ValueJSON: json.RawMessage("null"), Confidence: 0.9, Evidence: evidence}
	if found {
		proposal.TargetEntityID = target.ID
	} else {
		proposal.Conflict = true
		proposal.ConflictReason = "no canonical " + string(kind) + " matches the filename value"
	}
	return []Proposal{proposal}
}

func filenameEvidence(relativePath string) ProposalEvidence {
	digest := sha256.Sum256([]byte(relativePath))
	return ProposalEvidence{Origin: "filename", Version: filenameParserVersion,
		InputDigest: hex.EncodeToString(digest[:]), Filename: filepath.Base(relativePath)}
}

func normalizeMatch(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

func normalizedIdentifiers(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, strings.TrimSpace(value))
	}
	sort.Strings(result)
	return result
}

func invalidIdentifiers(values []string, maximum int) bool {
	if len(values) > maximum {
		return true
	}
	seen := map[string]struct{}{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return true
		}
		if _, exists := seen[value]; exists {
			return true
		}
		seen[value] = struct{}{}
	}
	return false
}

func markDivergentFields(proposals []Proposal) {
	values := map[string]map[string]struct{}{}
	for _, proposal := range proposals {
		if proposal.Kind != ProposalField {
			continue
		}
		key := proposal.SceneID + ":" + proposal.Field
		if values[key] == nil {
			values[key] = map[string]struct{}{}
		}
		values[key][string(proposal.ValueJSON)] = struct{}{}
	}
	for index := range proposals {
		key := proposals[index].SceneID + ":" + proposals[index].Field
		if proposals[index].Kind == ProposalField && len(values[key]) > 1 {
			proposals[index].Conflict = true
			proposals[index].ConflictReason = "available filenames propose different values"
		}
	}
}

func proposalSortKey(proposal Proposal) string {
	return proposal.SceneID + "\x00" + string(proposal.Kind) + "\x00" + proposal.Field + "\x00" +
		proposal.TargetKind + "\x00" + normalizeMatch(proposal.TargetName) + "\x00" +
		string(proposal.ValueJSON) + "\x00" + proposal.Evidence.InputDigest
}

func deduplicateProposals(proposals []Proposal) []Proposal {
	result := make([]Proposal, 0, len(proposals))
	seen := map[string]struct{}{}
	for _, proposal := range proposals {
		key := proposal.SceneID + "\x00" + string(proposal.Kind) + "\x00" + proposal.Field + "\x00" +
			proposal.TargetEntityID + "\x00" + normalizeMatch(proposal.TargetName) + "\x00" +
			string(proposal.ValueJSON)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, proposal)
	}
	return result
}

func countProposals(proposals []Proposal) PreviewCounts {
	counts := PreviewCounts{Proposals: int64(len(proposals))}
	seenScenes := map[string]struct{}{}
	for _, proposal := range proposals {
		seenScenes[proposal.SceneID] = struct{}{}
		if proposal.Conflict {
			counts.Conflicts++
		}
		if proposal.Kind == ProposalField {
			counts.Fields++
		} else {
			counts.Relations++
		}
	}
	counts.Scenes = int64(len(seenScenes))
	return counts
}

func proposalDigest(proposals []Proposal) string {
	encoded, _ := json.Marshal(proposals)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

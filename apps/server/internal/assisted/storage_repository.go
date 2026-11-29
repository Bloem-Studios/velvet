package assisted

import (
	"context"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type storageRepository struct {
	database *storage.Database
}

func NewStorageService(database *storage.Database) *Service {
	return New(&storageRepository{database: database})
}

func (repository *storageRepository) ListAssistedSceneInputs(ctx context.Context, libraryID string,
	sceneIDs, sourceIDs []string, provider, providerVersion string, limit int) ([]SceneInput, error) {
	values, err := repository.database.ListAssistedSceneInputs(
		ctx, libraryID, sceneIDs, sourceIDs, provider, providerVersion, limit)
	if err != nil {
		return nil, err
	}
	result := make([]SceneInput, len(values))
	for index, value := range values {
		locations := make([]SceneLocationInput, len(value.Locations))
		for locationIndex, location := range value.Locations {
			locations[locationIndex] = SceneLocationInput{SourceID: location.SourceID,
				RelativePath: location.RelativePath}
		}
		claims := make([]ExistingClaim, len(value.ExistingClaims))
		for claimIndex, claim := range value.ExistingClaims {
			claims[claimIndex] = ExistingClaim{Kind: claim.Kind, Field: claim.Field,
				TargetEntityID: claim.TargetEntityID, Provider: claim.Provider,
				ProviderVersion: claim.ProviderVersion, EvidenceDigest: claim.EvidenceDigest}
		}
		result[index] = SceneInput{SceneID: value.SceneID, Title: value.Title,
			CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt, Managed: value.Managed,
			Locations: locations, RelationshipIDs: append([]string(nil), value.RelationshipIDs...),
			ExistingClaims: claims}
	}
	return result, nil
}

func (repository *storageRepository) ListAssistedTargets(ctx context.Context, libraryID string,
	kinds []storage.CatalogEntityKind) ([]PreviewTarget, error) {
	values, err := repository.database.ListAssistedTargets(ctx, libraryID, kinds)
	if err != nil {
		return nil, err
	}
	result := make([]PreviewTarget, len(values))
	for index, value := range values {
		result[index] = PreviewTarget{ID: value.ID, Kind: value.Kind, Name: value.Name,
			ParentID: value.ParentID}
	}
	return result, nil
}

func (repository *storageRepository) CreateAssistedPreview(ctx context.Context,
	params CreatePreviewParams) (Preview, error) {
	proposals := make([]storage.AssistedProposal, len(params.Proposals))
	for index, proposal := range params.Proposals {
		proposals[index] = toStorageProposal(proposal)
	}
	stored, err := repository.database.CreateAssistedPreview(ctx, storage.CreateAssistedPreviewParams{
		LibraryID: params.LibraryID, Type: string(params.Type), Parser: params.Parser,
		ParserVersion: params.ParserVersion, ScopeJSON: params.ScopeJSON,
		EvidenceDigest: params.EvidenceDigest,
		Counts: storage.AssistedPreviewCounts{Scenes: params.Counts.Scenes,
			Proposals: params.Counts.Proposals, Conflicts: params.Counts.Conflicts,
			Fields: params.Counts.Fields, Relations: params.Counts.Relations},
		Proposals: proposals,
	})
	if err != nil {
		return Preview{}, err
	}
	return fromStoragePreview(stored), nil
}

func (repository *storageRepository) GetAssistedPreview(
	ctx context.Context,
	libraryID string,
	previewID string,
) (Preview, error) {
	value, err := repository.database.GetAssistedPreview(ctx, libraryID, previewID)
	if err != nil {
		if err == storage.ErrAssistedPreviewNotFound {
			return Preview{}, ErrPreviewNotFound
		}
		return Preview{}, err
	}
	return fromStoragePreview(value), nil
}

func toStorageProposal(value Proposal) storage.AssistedProposal {
	return storage.AssistedProposal{ID: value.ID, SceneID: value.SceneID, Kind: string(value.Kind),
		Field: value.Field, TargetEntityID: value.TargetEntityID, TargetKind: value.TargetKind,
		TargetName: value.TargetName, ValueJSON: value.ValueJSON, Confidence: value.Confidence,
		Conflict: value.Conflict, ConflictReason: value.ConflictReason,
		RelationshipPresent: value.RelationshipPresent,
		Evidence: storage.AssistedProposalEvidence{Origin: value.Evidence.Origin,
			Version: value.Evidence.Version, InputDigest: value.Evidence.InputDigest,
			Filename: value.Evidence.Filename, MatchedValue: value.Evidence.MatchedValue}}
}

func fromStoragePreview(value storage.AssistedPreview) Preview {
	proposals := make([]Proposal, len(value.Proposals))
	for index, proposal := range value.Proposals {
		proposals[index] = Proposal{ID: proposal.ID, SceneID: proposal.SceneID,
			Kind: ProposalKind(proposal.Kind), Field: proposal.Field,
			TargetEntityID: proposal.TargetEntityID, TargetKind: proposal.TargetKind,
			TargetName: proposal.TargetName, ValueJSON: proposal.ValueJSON,
			Confidence: proposal.Confidence, Conflict: proposal.Conflict,
			ConflictReason: proposal.ConflictReason, RelationshipPresent: proposal.RelationshipPresent,
			Evidence: ProposalEvidence{Origin: proposal.Evidence.Origin,
				Version: proposal.Evidence.Version, InputDigest: proposal.Evidence.InputDigest,
				Filename: proposal.Evidence.Filename, MatchedValue: proposal.Evidence.MatchedValue}}
	}
	return Preview{ID: value.ID, LibraryID: value.LibraryID, Type: PreviewType(value.Type),
		Parser: value.Parser, ParserVersion: value.ParserVersion, ScopeJSON: value.ScopeJSON,
		EvidenceDigest: value.EvidenceDigest,
		Counts: PreviewCounts{Scenes: value.Counts.Scenes, Proposals: value.Counts.Proposals,
			Conflicts: value.Counts.Conflicts, Fields: value.Counts.Fields,
			Relations: value.Counts.Relations},
		Proposals: proposals, CreatedAt: value.CreatedAt}
}

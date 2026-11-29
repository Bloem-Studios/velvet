package assisted

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var ErrInvalidPreview = errors.New("invalid assisted preview")
var ErrPreviewNotFound = errors.New("assisted preview not found")

type PreviewType string

const (
	PreviewFilename PreviewType = "filename"
	PreviewAutoTag  PreviewType = "auto_tag"
)

type ProposalKind string

const (
	ProposalField        ProposalKind = "field"
	ProposalRelationship ProposalKind = "relationship"
)

type PreviewCounts struct {
	Scenes    int64
	Proposals int64
	Conflicts int64
	Fields    int64
	Relations int64
}

type ProposalEvidence struct {
	Origin       string
	Version      string
	InputDigest  string
	Filename     string
	MatchedValue string
}

type Proposal struct {
	ID                  string
	SceneID             string
	Kind                ProposalKind
	Field               string
	TargetEntityID      string
	TargetKind          string
	TargetName          string
	ValueJSON           json.RawMessage
	Confidence          float64
	Conflict            bool
	ConflictReason      string
	RelationshipPresent bool
	Evidence            ProposalEvidence
}

type Preview struct {
	ID             string
	LibraryID      string
	Type           PreviewType
	Parser         string
	ParserVersion  string
	ScopeJSON      json.RawMessage
	EvidenceDigest string
	Counts         PreviewCounts
	Proposals      []Proposal
	CreatedAt      time.Time
}

type FilenamePreviewParams struct {
	SceneIDs []string
}

type AutoTagPreviewParams struct {
	SceneIDs          []string
	SourceIDs         []string
	TargetKinds       []string
	ExcludedEntityIDs []string
	IncludeAncestors  bool
	DryRun            bool
}

type PreviewService interface {
	PreviewFilename(context.Context, string, FilenamePreviewParams) (Preview, error)
	PreviewAutoTag(context.Context, string, AutoTagPreviewParams) (Preview, error)
	GetPreview(context.Context, string, string) (Preview, error)
}

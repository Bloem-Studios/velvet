package metadata

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// maximumImageSetRefsPerRun bounds how many gallery calls one run makes; the
// rest continue in a requeued run.
const maximumImageSetRefsPerRun = 8

// imageSetRefReserve is the part of a run's deadline the gallery walk never
// uses, so the run can still store its claims and queue its images after a
// slow walk.
var imageSetRefReserve = time.Minute

type imageSetRef struct {
	ExternalID        string `json:"externalId"`
	GalleryExternalID string `json:"galleryExternalId"`
}

// refWalk says whether galleries remain and, after a rate limit, when to
// try. requests counts the outbound requests the gallery calls made.
type refWalk struct {
	remaining bool
	failed    bool
	retryAt   time.Time
	requests  int
}

type providerGalleryLookup interface {
	ProviderGalleryExists(context.Context, string, string) (bool, error)
}

var _ providerGalleryLookup = (*storage.Database)(nil)

// followImageSetRefs fetches galleries a website plugin listed but Core has
// not imported, one plugin call each: a call is stateless and bounded, so a
// plugin cannot gather several gallery pages itself.
//
// The walk continues only while it makes progress: it reports remaining
// galleries only when a call this run returned the gallery its ref named,
// or when a rate limit cut the run short (then retryAt is when the
// provider's hold ends). A run in which every call failed ends the walk, so
// a gallery that always fails cannot requeue the performer forever.
func (service *Service) followImageSetRefs(ctx context.Context, provider storage.MetadataProvider, requestBody providerRequest,
	claims []storage.ProviderMetadataClaim, secret string) ([]storage.ProviderMetadataClaim, refWalk) {
	lookup, ok := service.repository.(providerGalleryLookup)
	if !ok || service.plugins == nil {
		return nil, refWalk{}
	}
	refs := []imageSetRef{}
	for _, item := range claims {
		if item.Field == "image_set_refs" {
			_ = json.Unmarshal(item.ValueJSON, &refs)
		}
	}
	extra := []storage.ProviderMetadataClaim{}
	walk := refWalk{}
	manual, _ := ctx.Value(manualGalleryPullContextKey{}).(*manualGalleryPullState)
	fetched, pending, progressed, stopped := 0, false, false, false
	for _, ref := range refs {
		if ref.ExternalID == "" || ref.GalleryExternalID == "" {
			continue
		}
		if manual != nil {
			if manual.visited[ref.GalleryExternalID] {
				continue
			}
		} else {
			if exists, err := lookup.ProviderGalleryExists(ctx, provider.ID, ref.GalleryExternalID); err != nil || exists {
				walk.failed = walk.failed || err != nil
				continue
			}
		}
		if stopped || fetched == maximumImageSetRefsPerRun {
			pending = true
			continue
		}
		now := time.Now().UTC()
		if held := service.providerHold(ctx, provider); held.After(now) {
			// A hold set by an earlier call (or another run) stops the walk.
			walk.retryAt, stopped, pending = held, true, true
			continue
		}
		// Each call may use only the time before the reserve, so one slow
		// gallery cannot leave the run without time to save.
		callContext, cancel := ctx, context.CancelFunc(func() {})
		if deadline, ok := ctx.Deadline(); ok {
			left := time.Until(deadline) - imageSetRefReserve
			if left <= 0 {
				stopped, pending = true, true
				continue
			}
			callContext, cancel = context.WithTimeout(ctx, left)
		}
		fetched++
		if manual != nil {
			manual.visited[ref.GalleryExternalID] = true
		}
		refRequest := requestBody
		refRequest.Entity.ProviderID = ref.ExternalID
		refRequest.Entity.HoldForReview = false
		refRequest.Entity.Cursor = ""
		result, err := service.plugins.InvokeMetadataProvider(callContext, provider.PluginID, extensions.MetadataProviderCall{
			Request: pluginFetchRequest(provider, refRequest), Credential: secret, ApprovedHosts: approvedPluginHosts(provider),
			MaxRequests: provider.RequestBudget, MaxResultBytes: provider.MaxResultBytes,
			LocalNetwork: provider.Connection.LocalNetwork()})
		cancel()
		now = time.Now().UTC()
		walk.requests += result.Requests
		service.holdForThrottle(ctx, provider, result.Throttle, now)
		if err != nil {
			walk.failed = true
			// The plugin is unavailable or the call reached the reserve: stop.
			stopped, pending = true, true
			continue
		}
		if result.Outcome == extensions.MetadataOutcomeFailed && result.Failure != nil && result.Failure.Code == "rate_limited" {
			until := now.Add(time.Minute)
			if result.Failure.RetryAfterSeconds > 0 {
				until = now.Add(time.Duration(result.Failure.RetryAfterSeconds) * time.Second)
			}
			walk.retryAt, stopped, pending = service.holdProvider(ctx, provider, until,
				holdReason(result.Failure.RetryAfterSeconds > 0)), true, true
			continue
		}
		if result.Outcome != extensions.MetadataOutcomeMatched {
			walk.failed = true
			continue
		}
		accepted := false
		for _, value := range result.Claims {
			var set providerEntityImageSet
			if value.Field != "performer_image_set" || json.Unmarshal(value.Value, &set) != nil ||
				set.GalleryExternalID != ref.GalleryExternalID || set.externalID() == "" || len(set.Images) == 0 {
				continue
			}
			extra = append(extra, storage.ProviderMetadataClaim{Field: value.Field, ValueJSON: value.Value,
				EvidenceJSON: pluginEvidence(result.Plugin, result.Contract, value.Evidence), Confidence: value.Confidence,
				Authority: value.Authority, ObservedAt: now})
			progressed = true
			accepted = true
		}
		walk.failed = walk.failed || !accepted
	}
	walk.remaining = pending && (progressed || !walk.retryAt.IsZero())
	return permittedClaims(provider.AllowedFields, extra), walk
}

// requeueInterest puts the entity back in the provider's interest queue at
// dueAt, so a website gallery walk resumes. Repositories that cannot requeue
// leave the walk to the next refresh.
func (service *Service) requeueInterest(ctx context.Context, provider storage.MetadataProvider, entityID string,
	dueAt time.Time) {
	if requeuer, ok := service.repository.(metadataInterestRequeuer); ok {
		_ = requeuer.RequeueMetadataInterest(ctx, provider.ID, entityID, dueAt)
	}
}

func withoutField(claims []storage.ProviderMetadataClaim, field string) []storage.ProviderMetadataClaim {
	kept := claims[:0:0]
	for _, item := range claims {
		if item.Field != field {
			kept = append(kept, item)
		}
	}
	return kept
}

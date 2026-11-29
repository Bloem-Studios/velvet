package jobs

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// On-demand seek video requests are bounded: a player's
// credential may submit SeekVideoSubmissionLimit requests per
// SeekVideoSubmissionWindow, an account may have SeekVideoAccountQuota
// on-demand seek videos queued or running, and the whole server
// SeekVideoGlobalQuota. A request beyond a bound is refused with
// ErrSeekVideoQuota and queues nothing, so a catalog reader cannot queue the
// whole flat library. The background VR walk is not counted. The ledger is
// held in memory: a restart forgets it, and the bounds apply again from there.
const (
	SeekVideoSubmissionLimit  = 30
	SeekVideoSubmissionWindow = 10 * time.Minute
	SeekVideoAccountQuota     = 10
	SeekVideoGlobalQuota      = 50
)

// ErrSeekVideoQuota refuses an on-demand seek video beyond its bounds.
var ErrSeekVideoQuota = errors.New("seek video request quota exceeded")

// SeekVideoRequester names who asks for an on-demand seek video: the player
// credential the rate limit counts, and the account the quota counts.
type SeekVideoRequester struct {
	Credential, Account string
}

// seekVideoCredentialLimit bounds the credentials whose submission windows
// the ledger keeps; beyond it the least recently active is forgotten.
const seekVideoCredentialLimit = 10_000

type seekVideoLedger struct {
	mu          sync.Mutex
	submissions map[string][]time.Time
	// outstanding maps an account to its on-demand seek videos: asset ID to library ID.
	outstanding map[string]map[string]string
}

func (ledger *seekVideoLedger) allowSubmission(credential string, now time.Time) bool {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if ledger.submissions == nil {
		ledger.submissions = make(map[string][]time.Time)
	}
	kept := ledger.submissions[credential][:0]
	for _, at := range ledger.submissions[credential] {
		if now.Sub(at) < SeekVideoSubmissionWindow {
			kept = append(kept, at)
		}
	}
	if len(kept) >= SeekVideoSubmissionLimit {
		ledger.submissions[credential] = kept
		return false
	}
	ledger.submissions[credential] = append(kept, now)
	if len(ledger.submissions) > seekVideoCredentialLimit {
		ledger.evictLeastRecentLocked(credential)
	}
	return true
}

// evictLeastRecentLocked forgets the credential whose last submission is the
// oldest, never keep, so one new credential never wipes everyone's windows.
func (ledger *seekVideoLedger) evictLeastRecentLocked(keep string) {
	oldest, oldestAt := "", time.Time{}
	for credential, times := range ledger.submissions {
		if credential == keep {
			continue
		}
		last := time.Time{}
		if len(times) > 0 {
			last = times[len(times)-1]
		}
		if oldest == "" || last.Before(oldestAt) {
			oldest, oldestAt = credential, last
		}
	}
	if oldest != "" {
		delete(ledger.submissions, oldest)
	}
}

// prune forgets the on-demand seek videos that reached a terminal status or
// no longer exist. Only a definite answer releases a reservation: a read that
// fails for any other reason, a cancellation or a database error, keeps it.
func (ledger *seekVideoLedger) prune(ctx context.Context, repository Repository) (account map[string]int, global int) {
	ledger.mu.Lock()
	snapshot := make(map[string]map[string]string, len(ledger.outstanding))
	for owner, assets := range ledger.outstanding {
		snapshot[owner] = make(map[string]string, len(assets))
		for assetID, libraryID := range assets {
			snapshot[owner][assetID] = libraryID
		}
	}
	ledger.mu.Unlock()
	finished := make(map[string]bool)
	for _, assets := range snapshot {
		for assetID, libraryID := range assets {
			asset, err := repository.GetGeneratedAsset(ctx, libraryID, assetID)
			if errors.Is(err, storage.ErrGeneratedAssetNotFound) ||
				(err == nil && asset.Status != string(storage.GeneratedAssetPending) &&
					asset.Status != string(storage.GeneratedAssetRunning)) {
				finished[assetID] = true
			}
		}
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	account = make(map[string]int)
	for owner, assets := range ledger.outstanding {
		for assetID := range assets {
			if finished[assetID] {
				delete(assets, assetID)
			}
		}
		if len(assets) == 0 {
			delete(ledger.outstanding, owner)
			continue
		}
		account[owner] = len(assets)
		global += len(assets)
	}
	return account, global
}

func (ledger *seekVideoLedger) record(account, assetID, libraryID string) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if ledger.outstanding == nil {
		ledger.outstanding = make(map[string]map[string]string)
	}
	if ledger.outstanding[account] == nil {
		ledger.outstanding[account] = make(map[string]string)
	}
	ledger.outstanding[account][assetID] = libraryID
}

// RequestSeekVideoFor is RequestSeekVideo within the on-demand bounds. A
// rendition whose seek video already exists counts against the submission
// rate only; one that needs a new or repaired job also counts against the
// account and server quotas, which refuse it before it is queued.
func (service *Service) RequestSeekVideoFor(ctx context.Context, requester SeekVideoRequester, sceneID,
	renditionID string) error {
	resolver, ok := service.repository.(seekVideoRenditionResolver)
	if service.generatedAssets == nil || !ok {
		return ErrSeekVideoUnavailable
	}
	if !service.seekVideoRequests.allowSubmission(requester.Credential, time.Now()) {
		return ErrSeekVideoQuota
	}
	rendition, err := resolver.ResolveSeekVideoRendition(ctx, sceneID, renditionID)
	if err != nil {
		return err
	}
	// Serialize the quota check and the request, so concurrent requests cannot
	// both pass a quota with one place left.
	service.seekVideoQuota.Lock()
	defer service.seekVideoQuota.Unlock()
	account, global := service.seekVideoRequests.prune(ctx, service.repository)
	if account[requester.Account] >= SeekVideoAccountQuota || global >= SeekVideoGlobalQuota {
		existing, existingErr := service.existingSeekVideoNeedsNoWork(ctx, rendition)
		if existingErr != nil || !existing {
			return ErrSeekVideoQuota
		}
	}
	asset, job, created, err := service.repository.RequestSeekAsset(ctx, rendition.LibraryID, rendition.BlobID,
		seekVideoKey(rendition.RenditionID), storage.SeekAssetParameters{Kind: storage.SeekAssetVideo,
			RenditionID: rendition.RenditionID})
	if err != nil {
		return err
	}
	launched, err := service.launchPresentationAsset(ctx, rendition.LibraryID, asset, job, created)
	if launched > 0 {
		service.seekVideoRequests.record(requester.Account, asset.ID, rendition.LibraryID)
	}
	return err
}

// existingSeekVideoNeedsNoWork reports whether asking for the rendition's
// seek video again would queue nothing: it is queued, running, ready, or
// failed past the automatic attempt limit. Such a request passes a full quota.
func (service *Service) existingSeekVideoNeedsNoWork(ctx context.Context, rendition storage.SeekVideoRendition) (bool, error) {
	finder, ok := service.repository.(interface {
		FindSeekVideo(context.Context, string, string) (storage.GeneratedAsset, bool, error)
	})
	if !ok {
		return false, nil
	}
	asset, found, err := finder.FindSeekVideo(ctx, rendition.LibraryID, rendition.RenditionID)
	if err != nil || !found {
		return false, err
	}
	switch asset.Status {
	case string(storage.GeneratedAssetPending), string(storage.GeneratedAssetRunning), string(storage.GeneratedAssetReady):
		return true, nil
	case string(storage.GeneratedAssetFailed):
		return asset.AttemptCount >= storage.AutomaticPresentationAssetAttemptLimit, nil
	}
	return false, nil
}

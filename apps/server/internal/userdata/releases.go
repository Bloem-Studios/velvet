package userdata

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/releases"
)

// Release following is the provider's second resource, beside Home Rails:
// per-account performer follows and discovery choices, plus the system-only
// release-schedule task that leases due follows. Account commands go out under
// release-following.v2, which adds clear generations: follow, unfollow and
// state carry the release_following generation and are checked, erase bumps
// it, and every answer, refusals included, carries the account's generations. The
// schedule task keeps its release-following.v1 bytes. There is no default:
// the provider must declare v2 for account commands, and v1 and the task for
// the schedule. The outbound performer-release source fetch is not a
// user-data operation and stays behind releases.Backend.
const (
	ReleaseResource     = "release-following"
	ReleaseScheduleTask = "release-schedule"
	// ReleaseContractV2 is the account commands' contract; releases.Contract
	// (v1) stays the schedule task's.
	ReleaseContractV2 = "release-following.v2"
	// ClearGenerationsTask is the system-only task that advances every
	// account's clear generations after an owned-data restore.
	ClearGenerationsTask = "clear-generations"

	maximumReleaseFollows = 100
	maximumReleaseItems   = 500
	maximumReleaseChoices = 2000
)

// SystemTask reports whether the provider task name is system-only: Core
// sends it only as the provider's own system actor, and no account may reach
// it through the generic task path. The switch is the catalog's one list of
// such tasks. operation is the closed-set audit operation for a refused call
// carrying payload, matching the catalog's own audit rows for that task.
func SystemTask(name string, payload json.RawMessage) (operation string, systemOnly bool) {
	switch name {
	case ReleaseScheduleTask:
		var command struct {
			Operation string `json:"operation"`
		}
		_ = json.Unmarshal(payload, &command)
		if command.Operation == "due" || command.Operation == "complete" {
			return command.Operation, true
		}
		return "invalid", true
	case ClearGenerationsTask:
		var command struct {
			Operation string `json:"operation"`
		}
		_ = json.Unmarshal(payload, &command)
		if command.Operation == OpAdvanceAllClearGenerations {
			return command.Operation, true
		}
		return "invalid", true
	}
	return "", false
}

// invocation is one audited release call. It records exactly one event when
// finished, whether the call failed before the transport was reached or
// after; until classified it is failed.
type invocation struct {
	catalog     *Catalog
	extensionID string
	surface     string
	operation   string
	requestID   string
	outcome     string
}

// begin starts an audited call. operation must come from a closed set.
func (catalog *Catalog) begin(surface, operation string) *invocation {
	return &invocation{catalog: catalog, extensionID: PluginID, surface: surface, operation: operation,
		requestID: NewRequestID(), outcome: "failed"}
}

func (invocation *invocation) finish(ctx context.Context) {
	invocation.catalog.record(ctx, invocation.extensionID, invocation.surface, invocation.operation,
		invocation.requestID, invocation.outcome)
}

// InvokeReleaseFollowing sends one follow-state command for subject (an
// extension actor subject) under release-following.v2. Roles other than admin
// reach the provider as user. Every failure is ErrUnavailable; an undeclared
// contract is ErrUpgradeRequired, a command Core refuses is ErrInvalid, and
// the plugin's refusal of a write made before a clear is *ErrCleared.
func (catalog *Catalog) InvokeReleaseFollowing(ctx context.Context, subject, role string, command releases.Command) (releases.Snapshot, error) {
	invocation := catalog.begin(auditReleaseFollowing, releaseFollowStateOperation(command.Operation))
	defer invocation.finish(ctx)
	checked := releaseChecked(command.Operation)
	if !releases.ValidCommand(command) || subject == "" || checked != (command.ClearGeneration != nil) ||
		(checked && !ValidClearGeneration(*command.ClearGeneration)) {
		invocation.outcome = "rejected"
		return releases.Snapshot{}, ErrInvalid
	}
	if role != "admin" {
		role = "user"
	}
	payload, err := catalog.release(ctx, invocation, Call{Kind: "resource", Name: ReleaseResource, Subject: subject, Role: role}, command)
	if err != nil {
		return releases.Snapshot{}, err
	}
	snapshot, err := decodeReleaseSnapshot(command.Operation, payload)
	var cleared *ErrCleared
	if errors.As(err, &cleared) {
		return releases.Snapshot{}, cleared
	}
	if err != nil {
		invocation.outcome = "failed"
		return releases.Snapshot{}, ErrUnavailable
	}
	return snapshot, nil
}

// releaseChecked reports whether a follow-state command is a checked write:
// it carries the release_following generation and the plugin may refuse it.
func releaseChecked(operation string) bool {
	return operation == "follow" || operation == "unfollow" || operation == "state"
}

// TakeDueReleaseCheck leases at most one due follow from the release-schedule
// task. A nil job means nothing is due.
func (catalog *Catalog) TakeDueReleaseCheck(ctx context.Context, at time.Time) (*releases.Job, error) {
	invocation := catalog.begin(auditReleaseSchedule, "due")
	defer invocation.finish(ctx)
	payload, err := catalog.release(ctx, invocation, Call{Kind: "task", Name: ReleaseScheduleTask}, releases.Command{Operation: "due", At: at})
	if err != nil {
		return nil, err
	}
	job, ok := decodeReleaseJob(payload)
	if !ok {
		invocation.outcome = "failed"
		return nil, ErrUnavailable
	}
	return job, nil
}

// CompleteReleaseCheck reports the source result for a leased job. The
// provider's answer is not read beyond acceptance.
func (catalog *Catalog) CompleteReleaseCheck(ctx context.Context, at time.Time, job *releases.Job, result releases.Result) error {
	invocation := catalog.begin(auditReleaseSchedule, "complete")
	defer invocation.finish(ctx)
	if job == nil || !releases.ValidResult(result) {
		invocation.outcome = "rejected"
		return ErrInvalid
	}
	_, err := catalog.release(ctx, invocation, Call{Kind: "task", Name: ReleaseScheduleTask},
		releases.Command{Operation: "complete", At: at, Job: job, Result: &result})
	return err
}

// release delivers one release command to call's surface and returns the
// accepted answer: an account command under release-following.v2, a task
// under release-following.v1. A task call runs as the provider's system actor
// and needs the task declared. It classifies invocation by the transport's
// answer; failures before the transport leave it denied (no provider, or an
// undeclared contract or task) or failed.
func (catalog *Catalog) release(ctx context.Context, invocation *invocation, call Call, command releases.Command) (json.RawMessage, error) {
	provider, err := catalog.host.Provider(ctx)
	if err != nil {
		invocation.outcome = "denied"
		return nil, err
	}
	invocation.extensionID = provider.ID
	task := call.Kind == "task"
	contract := ReleaseContractV2
	if task {
		contract = releases.Contract
	}
	if !provider.declares(releaseFollowing, contract) || task && !containsString(provider.Tasks, ReleaseScheduleTask) {
		invocation.outcome = "denied"
		return nil, ErrUpgradeRequired
	}
	if task {
		call.Subject, call.Role = "system:extension:"+provider.ID, "system"
	}
	payload, err := releasePayload(command, contract)
	if err != nil {
		return nil, ErrUnavailable
	}
	call.RequestID, call.Method, call.Payload = invocation.requestID, "PUT", payload
	ctx, cancel := context.WithTimeout(ctx, catalog.timeoutFor(provider, releaseFollowing))
	defer cancel()
	reply, err := catalog.host.Invoke(ctx, provider, call)
	invocation.outcome = classify(ctx, reply, err)
	if err != nil || !reply.OK {
		return nil, ErrUnavailable
	}
	return reply.Payload, nil
}

// releasePayload is the command with the contract added, keys in the order
// release-following plugins have always received (alphabetical).
func releasePayload(command releases.Command, contract string) (json.RawMessage, error) {
	raw, err := json.Marshal(command)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["contract"] = contract
	return json.Marshal(fields)
}

// decodeReleaseSnapshot accepts a release-following.v2 answer that echoes the
// contract and stays within the list bounds. Every answer must carry the
// account's clear generations, checked strictly as on home-rails.v6. A get
// answer is validated row by row; other commands' answers are returned as sent.
// A refusal (status "erased", category release_following) of a checked write
// is *ErrCleared. Empty lists are never null.
func decodeReleaseSnapshot(operation string, payload json.RawMessage) (releases.Snapshot, error) {
	invalid := errors.New("release following answer is invalid")
	var answer struct {
		Contract string `json:"contract"`
		releases.Snapshot
	}
	if json.Unmarshal(payload, &answer) != nil || answer.Contract != ReleaseContractV2 {
		return releases.Snapshot{}, invalid
	}
	generations, err := decodeClearAnswer(payload, ReleaseContractV2, true, func(category string) bool {
		return releaseChecked(operation) && category == CategoryReleaseFollowing
	})
	if err != nil {
		return releases.Snapshot{}, err
	}
	answer.ClearGenerations = generations
	if len(answer.Follows) > maximumReleaseFollows || len(answer.Items) > maximumReleaseItems || len(answer.Choices) > maximumReleaseChoices {
		return releases.Snapshot{}, invalid
	}
	if operation == "get" {
		for id, state := range answer.Choices {
			if !releases.PageID.MatchString(id) || (state != "wanted" && state != "ignored") {
				return releases.Snapshot{}, invalid
			}
		}
		for _, follow := range answer.Follows {
			if !releases.ValidCommand(releases.Command{Operation: "follow", At: time.Now(), Follow: &follow}) || follow.NextCheckAt.IsZero() {
				return releases.Snapshot{}, invalid
			}
		}
		for _, item := range answer.Items {
			if !releases.ValidResult(releases.Result{Outcome: "ok", Items: []releases.Entry{item.Entry}}) ||
				(item.State != "new" && item.State != "wanted" && item.State != "ignored") || len(item.FollowIDs) > maximumReleaseFollows {
				return releases.Snapshot{}, invalid
			}
		}
	}
	if answer.Follows == nil {
		answer.Follows = []releases.Follow{}
	}
	if answer.Items == nil {
		answer.Items = []releases.Item{}
	}
	return answer.Snapshot, nil
}

// decodeReleaseJob accepts an answer that echoes the contract and carries
// either no job or one whose identifiers are well formed: an opaque actor
// pseudonym, follow, source actor and a bounded lease.
func decodeReleaseJob(payload json.RawMessage) (*releases.Job, bool) {
	var answer struct {
		Contract string        `json:"contract"`
		Job      *releases.Job `json:"job"`
	}
	if json.Unmarshal(payload, &answer) != nil || answer.Contract != releases.Contract {
		return nil, false
	}
	if job := answer.Job; job != nil && (!opaqueActorID(job.ActorID) || !releases.ID.MatchString(job.FollowID) ||
		!releases.PageID.MatchString(job.SourceActorID) || len(job.Lease) > 64 || job.Lease == "") {
		return nil, false
	}
	return answer.Job, true
}

// opaqueActorID is a lowercase hex SHA-256 pseudonym.
func opaqueActorID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, character := range id {
		if !(character >= 'a' && character <= 'f' || character >= '0' && character <= '9') {
			return false
		}
	}
	return true
}

// releaseFollowStateOperation bounds the audited operation name to the
// release-following.v1 command set; anything else is recorded as invalid.
func releaseFollowStateOperation(operation string) string {
	switch operation {
	case "get", "erase", "follow", "unfollow", "state":
		return operation
	}
	return "invalid"
}

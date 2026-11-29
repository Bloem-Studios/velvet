package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The summary turns a repair preview into a Markdown document an administrator reads and approves
// before --apply-repair-preview. It opens no database. Every name, ID and studio in
// it is data from the library, so each is escaped: none can end a list item, open a link or carry
// HTML into the document.

const runbookPath = "docs/operations/performer-identity-backfill.md"

// readRepairPreview decodes a preview file as --apply-repair-preview does, and refuses one the
// apply would refuse, so a document is only ever made from a file that can be applied.
func readRepairPreview(path string) (storage.PerformerIdentityRepairPreview, error) {
	var preview storage.PerformerIdentityRepairPreview
	file, err := os.Open(path)
	if err != nil {
		return preview, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&preview); err != nil {
		return preview, fmt.Errorf("read repair preview: %w", err)
	}
	if !preview.Valid() {
		return preview, errors.New("the repair preview does not match its digest or is from another version; " +
			"the apply would refuse it: run --repair-preview again")
	}
	return preview, nil
}

// performerPageBase checks --base-url: the Web address performer pages are under.
func performerPageBase(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("--base-url must be an http or https address with no user, query or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

type repairSummary struct {
	preview storage.PerformerIdentityRepairPreview
	source  string
	base    string
	// created holds the performers the preview creates. Their IDs are the preview's: the
	// performers do not exist until it is applied, so they are never linked.
	created map[string]bool
	names   map[string]string
	// origin is the performer each created performer is split from.
	origin map[string]string
	// heldBack is a preview of held-back actions an approved apply wrote: it is
	// approved for --apply-approved, as the exact apply refuses it once anything was applied.
	heldBack bool
	out      strings.Builder
}

// source is the preview file's path as the administrator gave it; the apply command names it.
func renderRepairSummary(w io.Writer, preview storage.PerformerIdentityRepairPreview, source, base string) error {
	return renderRepairReview(w, preview, source, base, false)
}

// renderHeldBackSummary is the review of the held-back actions an approved apply wrote to source.
func renderHeldBackSummary(w io.Writer, preview storage.PerformerIdentityRepairPreview, source, base string) error {
	return renderRepairReview(w, preview, source, base, true)
}

func renderRepairReview(w io.Writer, preview storage.PerformerIdentityRepairPreview, source, base string, heldBack bool) error {
	summary := &repairSummary{preview: preview, source: source, base: base, created: map[string]bool{}, names: map[string]string{},
		origin: map[string]string{}, heldBack: heldBack}
	summary.index()
	summary.header()
	summary.totals()
	summary.nameOnlyRecords()
	summary.reviews()
	summary.otherActions()
	summary.top()
	summary.approval()
	_, err := io.WriteString(w, summary.out.String())
	return err
}

// index learns every name the preview gives an entity, and which entities it creates.
func (summary *repairSummary) index() {
	learn := func(id, name string) {
		if id != "" && strings.TrimSpace(name) != "" && summary.names[id] == "" {
			summary.names[id] = name
		}
	}
	for _, action := range summary.preview.Actions {
		if split := action.Split; split != nil {
			if len(split.Plan.Groups) > 0 {
				learn(split.Plan.EntityID, split.Plan.Groups[0].Name)
			}
			for i, id := range split.NewEntities {
				summary.created[id] = true
				summary.origin[id] = split.Plan.EntityID
				if i+1 < len(split.Plan.Groups) {
					learn(id, split.Plan.Groups[i+1].Name)
				}
			}
			for _, record := range split.NameOnlyRecords {
				learn(record.EntityID, record.Name)
			}
		}
		corrections := slices.Clone(action.Proposals)
		if action.Correction != nil {
			corrections = append(corrections, *action.Correction)
		}
		for _, correction := range corrections {
			learn(correction.SourceID, correction.SourceName)
			learn(correction.DestinationID, correction.DestinationName)
		}
	}
	for _, item := range summary.preview.Top {
		learn(item.EntityID, item.Name)
	}
}

func (summary *repairSummary) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(&summary.out, format, args...)
}

func (summary *repairSummary) header() {
	preview := summary.preview
	inputs := sha256.Sum256([]byte(preview.Inputs))
	summary.printf("# Performer identity repair review\n\n")
	summary.printf("- Library: %s\n", code(preview.LibraryID))
	summary.printf("- Preview version: %d\n", preview.Version)
	summary.printf("- Digest: %s\n", code(preview.Digest))
	summary.printf("- Inputs fingerprint: %s (SHA-256 of the preview's `inputs`)\n", code(hex.EncodeToString(inputs[:])))
	summary.printf("- Actions: %s\n\n", number(len(preview.Actions)))
	summary.printf("Applying this preview changes this library's performers exactly as this document lists, " +
		"action by action, and nothing else. Before changing anything, the apply checks that the file still " +
		"matches its digest and that the library still matches the fingerprint above; if anything changed " +
		"since the preview, it stops without changing anything. Every split and correction it makes is " +
		"recorded with an event ID and can be undone on its own. Review suggestions are never merged " +
		"automatically: an administrator decides each one later.\n\n")
	if len(summary.created) == 0 {
		return
	}
	if summary.base != "" {
		summary.printf("Names of existing performers link to their pages. Performers this preview creates are " +
			"not linked: they do not exist until it is applied.\n\n")
	} else {
		summary.printf("Performers this preview creates are named, marked *new*, and have no ID here: they do " +
			"not exist until it is applied.\n\n")
	}
}

func (summary *repairSummary) totals() {
	totals := summary.preview.Totals
	newFromSplits := 0
	for _, action := range summary.preview.Actions {
		if action.Kind == "split" && action.Split != nil {
			newFromSplits += len(action.Split.NewEntities)
		}
	}
	var lines []string
	add := func(condition bool, format string, args ...any) {
		if condition {
			lines = append(lines, fmt.Sprintf(format, args...))
		}
	}
	add(totals.Examined > 0, "%s examined.", plural(totals.Examined, "performer", "performers"))
	add(totals.NameOnlyExamined > 0, "%s checked by the one-word-name rule.",
		plural(totals.NameOnlyExamined, "performer", "performers"))
	add(totals.NameOnlyIDsDetached > 0, "%s attached by name only %s moved to %s across %s.",
		plural(totals.NameOnlyIDsDetached, "provider ID", "provider IDs"), verb(totals.NameOnlyIDsDetached, "is", "are"),
		plural(totals.NameOnlyRecordsCreated, "new performer", "new performers"),
		plural(totals.NameOnlyScenesMoved, "scene", "scenes"))
	add(totals.NameOnlyStudioMergesAvoided > 0, "%s with the same name at the same studio network %s the new "+
		"performer of another group instead of making %s, so no merge is needed later.",
		plural(totals.NameOnlyStudioMergesAvoided, "group of provider IDs", "groups of provider IDs"),
		verb(totals.NameOnlyStudioMergesAvoided, "joins", "join"), verb(totals.NameOnlyStudioMergesAvoided, "its own", "their own"))
	add(totals.NameOnlyReviewSuggestions > 0, "%s %s a new performer with an existing performer of the same name at "+
		"a shared studio network; none is merged.",
		plural(totals.NameOnlyReviewSuggestions, "review suggestion", "review suggestions"),
		verb(totals.NameOnlyReviewSuggestions, "pairs", "pair"))
	add(totals.NameOnlyFullNameIDsSkipped > 0, "%s with a full name %s where %s: the rule only moves one-word names.",
		plural(totals.NameOnlyFullNameIDsSkipped, "provider ID", "provider IDs"),
		verb(totals.NameOnlyFullNameIDsSkipped, "stays", "stay"), verb(totals.NameOnlyFullNameIDsSkipped, "it is", "they are"))
	add(totals.PastSplits > 0, "%s rechecked.", plural(totals.PastSplits, "earlier split", "earlier splits"))
	add(totals.Splits > 0, "%s holding several StashDB people %s split into %s.",
		plural(totals.Splits, "performer", "performers"), verb(totals.Splits, "is", "are"),
		plural(newFromSplits, "new performer", "new performers"))
	add(totals.StaleIDsDetached > 0, "%s detached.", plural(totals.StaleIDsDetached, "stale StashDB ID", "stale StashDB IDs"))
	add(totals.IDsRehomed > 0, "%s moved to the performer their scenes name.",
		plural(totals.IDsRehomed, "provider ID", "provider IDs"))
	add(totals.MajorityRehomes > 0, "%s by majority: %s agreeing, %s contradicting, %s unconfirmed.",
		plural(totals.MajorityRehomes, "move is decided", "moves are decided"),
		plural(totals.MajorityAgreeingScenes, "scene", "scenes"), plural(totals.MajorityContradictingScenes, "scene", "scenes"),
		plural(totals.MajorityUnconfirmedScenes, "scene", "scenes"))
	add(totals.RecordsRetired > 0, "%s left empty by a move %s retired.",
		plural(totals.RecordsRetired, "performer", "performers"), verb(totals.RecordsRetired, "is", "are"))
	add(totals.CreditsAdded > 0, "%s added.", plural(totals.CreditsAdded, "scene credit", "scene credits"))
	add(totals.CreditsRemoved > 0, "%s removed.", plural(totals.CreditsRemoved, "scene credit", "scene credits"))
	add(totals.OwnershipChanges > 0, "%s.", plural(totals.OwnershipChanges, "credit ownership change", "credit ownership changes"))
	add(totals.SceneRuleFolds > 0, "%s folded by the scene rule on %s, touching %s.",
		plural(totals.SceneRuleFolds, "duplicate credit", "duplicate credits"),
		plural(totals.SceneRuleScenes, "scene", "scenes"), plural(totals.SceneRuleRecords, "performer", "performers"))
	add(totals.SceneRuleProposalsClosed > 0, "%s closed by the scene rule.",
		plural(totals.SceneRuleProposalsClosed, "proposal", "proposals"))
	add(totals.DoubleCreditScenes > 0 || totals.DoubleCreditScenesRemaining > 0,
		"%s credited the same person twice before this plan; %s after it.",
		plural(totals.DoubleCreditScenes, "scene", "scenes"), number(totals.DoubleCreditScenesRemaining))
	add(totals.Proposals > 0, "%s left for an administrator to decide; this preview does not apply %s.",
		plural(totals.Proposals, "item is", "items are"), verb(totals.Proposals, "it", "them"))
	summary.printf("## What it changes\n\n")
	if len(lines) == 0 {
		summary.printf("Nothing: the preview has no changes.\n\n")
		return
	}
	for _, line := range lines {
		summary.printf("- %s\n", line)
	}
	summary.printf("\n")
}

type nameOnlySource struct {
	split   *storage.PerformerRepairSplit
	records []storage.PerformerNameOnlyRecord
}

func (summary *repairSummary) nameOnlyRecords() {
	var sources []nameOnlySource
	for _, action := range summary.preview.Actions {
		if action.Kind == "name_only_detach" && action.Split != nil && len(action.Split.NameOnlyRecords) > 0 {
			records := slices.Clone(action.Split.NameOnlyRecords)
			slices.SortStableFunc(records, func(a, b storage.PerformerNameOnlyRecord) int {
				return cmp.Or(compareNames(a.Name, b.Name), strings.Compare(strings.Join(a.ProviderIDs, "\n"),
					strings.Join(b.ProviderIDs, "\n")))
			})
			sources = append(sources, nameOnlySource{action.Split, records})
		}
	}
	if len(sources) == 0 {
		return
	}
	slices.SortStableFunc(sources, func(a, b nameOnlySource) int {
		return cmp.Or(compareNames(summary.names[a.split.Plan.EntityID], summary.names[b.split.Plan.EntityID]),
			strings.Compare(a.split.Plan.EntityID, b.split.Plan.EntityID))
	})
	summary.printf("## New performers from one-word names\n\n")
	summary.printf("Each provider ID below is attached to its performer only by a one-word name, and shares no " +
		"scene with the IDs the performer keeps. It moves to a new performer with its scenes. IDs from one " +
		"performer with the same name whose scenes are all at one studio network share one new performer.\n\n")
	for _, source := range sources {
		plan := source.split.Plan
		summary.printf("### Split from %s\n\n", summary.existing(plan.EntityID))
		if len(plan.Groups) > 0 {
			summary.printf("It keeps %s and %s.\n\n", plural(len(plan.Groups[0].IDs), "provider ID", "provider IDs"),
				plural(len(plan.Groups[0].Scenes), "scene", "scenes"))
		}
		for _, record := range source.records {
			summary.printf("- %s: %s, %s\n", summary.newPerformer(record.Name),
				plural(len(record.ProviderIDs), "provider ID", "provider IDs"), plural(record.SceneCount, "scene", "scenes"))
			summary.printf("  - Provider IDs: %s\n", providerIDs(record.ProviderIDs))
			summary.printf("  - Studios: %s\n", studios(record.Studios))
		}
		summary.printf("\n")
	}
}

func (summary *repairSummary) reviews() {
	var reviews []storage.PerformerNameOnlyReview
	for _, action := range summary.preview.Actions {
		if action.Split != nil {
			reviews = append(reviews, action.Split.NameOnlyReviews...)
		}
	}
	if len(reviews) == 0 {
		return
	}
	slices.SortStableFunc(reviews, func(a, b storage.PerformerNameOnlyReview) int {
		return cmp.Or(compareNames(summary.names[a.NewEntityID], summary.names[b.NewEntityID]),
			strings.Compare(summary.origin[a.NewEntityID], summary.origin[b.NewEntityID]),
			strings.Compare(a.ExistingEntityID, b.ExistingEntityID), strings.Compare(a.NewEntityID, b.NewEntityID))
	})
	summary.printf("## Review suggestions\n\n")
	summary.printf("Each new performer below has the same name as an existing performer, and both are credited " +
		"at the networks named. Nothing is merged. Each pair is listed in Administration, **Possible same " +
		"performers** (Match Review), where an administrator decides later whether they are one person.\n\n")
	for _, review := range reviews {
		networks := make([]string, 0, len(review.SharedNetworks))
		for _, network := range review.SharedNetworks {
			networks = append(networks, text(network.Name))
		}
		summary.printf("- %s, split from %s, and %s: shared %s %s\n",
			summary.newPerformer(summary.names[review.NewEntityID]),
			summary.existing(summary.origin[review.NewEntityID]), summary.existingAs(review.ExistingEntityID, "existing performer"),
			verb(len(networks), "network", "networks"), joinOr(networks, "none"))
	}
	summary.printf("\n")
}

// otherKinds are the action kinds besides the one-word-name rule, in the order they are listed.
var otherKinds = []struct{ kind, title, intro string }{
	{"split", "Splits", "Each performer below holds the IDs of several StashDB people. The person with the " +
		"oldest StashDB ID keeps the performer; each other person becomes a new performer."},
	{"detach_stale_ids", "Stale StashDB IDs detached", "A later cast replaced each ID below with another ID " +
		"the performer holds, and no current StashDB cast credits it."},
	{"rehome", "Provider IDs moved", "The scenes of each ID below name the destination performer."},
	{"stale_credit", "Duplicate credits corrected", "Each scene below credited one person twice; the " +
		"duplicate credit is removed."},
	{"scene_credit_fold", "Scene-rule credit folds", "On each scene below, a matching StashDB credit takes " +
		"the place of a provider-only duplicate. Both performers keep their provider IDs."},
	{"split_proposal", "Performers left whole for review", "The IDs of each performer below could not be " +
		"told apart. It is not split; it is listed for an administrator."},
	{"rehome_proposal", "Provider ID moves left for review", "The evidence for each move below is not strong " +
		"enough to apply. Nothing moves; each pair is listed for an administrator."},
}

func (summary *repairSummary) otherActions() {
	byKind := map[string][]storage.PerformerRepairAction{}
	var unknown []string
	for _, action := range summary.preview.Actions {
		if action.Kind == "name_only_detach" {
			continue
		}
		if !slices.ContainsFunc(otherKinds, func(kind struct{ kind, title, intro string }) bool { return kind.kind == action.Kind }) &&
			!slices.Contains(unknown, action.Kind) {
			unknown = append(unknown, action.Kind)
		}
		byKind[action.Kind] = append(byKind[action.Kind], action)
	}
	credits, closed := summary.creditChanges(), summary.closedProposals()
	if len(byKind) == 0 && credits == "" && closed == "" {
		return
	}
	summary.printf("## Other actions\n\n")
	for _, kind := range otherKinds {
		actions := byKind[kind.kind]
		if len(actions) == 0 {
			continue
		}
		summary.printf("### %s (%s)\n\n%s\n\n", kind.title, plural(len(actions), "action", "actions"), kind.intro)
		for _, action := range actions {
			summary.action(action)
		}
		summary.printf("\n")
	}
	slices.Sort(unknown)
	for _, kind := range unknown {
		summary.printf("### Other: %s (%s)\n\nThis tool does not describe these actions; read them in the JSON.\n\n",
			code(kind), plural(len(byKind[kind]), "action", "actions"))
	}
	summary.printf("%s%s", credits, closed)
}

func (summary *repairSummary) action(action storage.PerformerRepairAction) {
	switch {
	case action.Kind == "rehome_proposal":
		for _, proposal := range action.Proposals {
			summary.printf("- %s to %s: %s\n", summary.performer(proposal.SourceID), summary.performer(proposal.DestinationID),
				movedIDs(proposal))
		}
	case action.Correction != nil:
		correction := action.Correction
		summary.printf("- %s to %s", summary.performer(correction.SourceID), summary.performer(correction.DestinationID))
		var details []string
		if len(correction.Aliases) > 0 {
			details = append(details, movedIDs(*correction))
		}
		if len(correction.Agreeing) > 0 {
			details = append(details, plural(len(correction.Agreeing), "agreeing scene", "agreeing scenes"))
		}
		if correction.Majority {
			details = append(details, "by majority")
		}
		if len(correction.SceneSuppressions) > 0 {
			details = append(details, "on "+plural(len(correction.SceneSuppressions), "scene", "scenes"))
		}
		if len(correction.Credits) > 0 {
			details = append(details, plural(len(correction.Credits), "credit change", "credit changes"))
		}
		if correction.RetireSource {
			details = append(details, "the emptied source is retired")
		}
		if len(details) > 0 {
			summary.printf(": %s", strings.Join(details, "; "))
		}
		summary.printf("\n")
	case action.Split != nil:
		plan := action.Split.Plan
		summary.printf("- %s", summary.existing(plan.EntityID))
		if len(plan.StaleIDs) > 0 {
			ids := make([]string, 0, len(plan.StaleIDs))
			for _, stale := range plan.StaleIDs {
				ids = append(ids, providerID(stale.Namespace, stale.ExternalID))
			}
			summary.printf(": detaches %s", strings.Join(ids, ", "))
		}
		summary.printf("\n")
		if action.Kind != "split" {
			return
		}
		for i, group := range plan.Groups {
			if i == 0 {
				summary.printf("  - keeps %s and %s\n", plural(len(group.IDs), "provider ID", "provider IDs"),
					plural(len(group.Scenes), "scene", "scenes"))
				continue
			}
			summary.printf("  - %s: %s, %s\n", summary.newPerformer(group.Name), providerIDs(group.IDs),
				plural(len(group.Scenes), "scene", "scenes"))
		}
	default:
		summary.printf("- %s\n", code(action.Kind))
	}
}

// creditChanges counts the scene credits every action of the preview changes, the new
// performers' included, as the preview's totals count them.
func (summary *repairSummary) creditChanges() string {
	scenes, performers := map[string]bool{}, map[string]bool{}
	moved := 0
	for _, action := range summary.preview.Actions {
		var credits []string
		switch {
		case action.Correction != nil:
			for _, change := range action.Correction.Credits {
				credits = append(credits, change.SceneID+"\x00"+change.EntityID)
			}
		case action.Split != nil:
			for _, change := range action.Split.Credits {
				credits = append(credits, change.SceneID+"\x00"+change.EntityID)
			}
		}
		for _, credit := range credits {
			scene, performer, _ := strings.Cut(credit, "\x00")
			scenes[scene], performers[performer] = true, true
			moved++
		}
	}
	if moved == 0 {
		return ""
	}
	return fmt.Sprintf("### Credit changes\n\nThe actions change %s of %s on %s, the new performers' credits "+
		"included. The totals above count them by kind.\n\n", plural(moved, "credit", "credits"),
		plural(len(performers), "performer", "performers"), plural(len(scenes), "scene", "scenes"))
}

func (summary *repairSummary) closedProposals() string {
	var lines []string
	for _, action := range summary.preview.Actions {
		if action.Correction != nil && len(action.Correction.ClosedProposals) > 0 {
			lines = append(lines, fmt.Sprintf("- %s for %s and %s", plural(len(action.Correction.ClosedProposals), "proposal",
				"proposals"), summary.performer(action.Correction.SourceID), summary.performer(action.Correction.DestinationID)))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return fmt.Sprintf("### Proposals closed\n\nThese corrections settle open proposals, which close when they apply.\n\n%s\n\n",
		strings.Join(lines, "\n"))
}

func (summary *repairSummary) top() {
	if len(summary.preview.Top) == 0 {
		return
	}
	summary.printf("## Most affected performers\n\n")
	for i, item := range summary.preview.Top {
		summary.printf("%d. %s: %s\n", i+1, summary.performer(item.EntityID), plural(item.Scenes, "scene", "scenes"))
	}
	summary.printf("\n")
}

func (summary *repairSummary) approval() {
	library := shellQuote(summary.preview.LibraryID)
	summary.printf("## How to approve and apply\n\n")
	if summary.heldBack {
		summary.printf("1. Read every section above. Approve this file only if every action in it is right.\n")
		summary.printf("2. Keep Core stopped, and apply it with the previews approved before (digest %s):\n\n",
			code(summary.preview.Digest))
		summary.printf("   ```sh\n   velvet-performer-identity --library %s \\\n     --apply-approved \"$APPROVED_PREVIEW\" "+
			"--apply-approved %s \\\n     --report-dir \"$REPORT_DIR\"\n   ```\n\n", library, shellQuote(summary.source))
		summary.printf("3. The tool plans again and applies only the approved actions; any new or changed action is " +
			"held back again for the next review. `--apply-repair-preview` refuses this file once anything was applied.\n\n")
		summary.printf("The runbook is %s.\n", code(runbookPath))
		return
	}
	summary.printf("1. Read every section above. If anything is wrong, do not apply: fix the library and run " +
		"`--repair-preview` again.\n")
	summary.printf("2. Keep Core stopped, and apply the exact JSON file this document was made from (digest %s):\n\n",
		code(summary.preview.Digest))
	summary.printf("   ```sh\n   velvet-performer-identity --library %s \\\n     --apply-repair-preview "+
		"%s > performer-identity-repair-applied.json\n   ```\n\n", library, shellQuote(summary.source))
	summary.printf("3. If the apply stops because the library changed, nothing was changed: run the preview " +
		"and this summary again, and review the new document.\n\n")
	summary.printf("## How to undo\n\n")
	summary.printf("- The apply report lists an event ID for every split and correction. Undo one, with Core " +
		"stopped:\n\n")
	summary.printf("  ```sh\n  velvet-performer-identity --library %s --undo-repair-event \"$EVENT_ID\"\n  ```\n\n", library)
	summary.printf("- A split can also be undone from the performer's page with **Join again**. A detachment that " +
		"created several performers is undone one split event at a time.\n")
	summary.printf("- To undo everything, restore the backup taken before the apply.\n\n")
	summary.printf("The runbook is %s.\n", code(runbookPath))
}

// existing names a performer that exists now, linked when a base URL was given.
func (summary *repairSummary) existing(id string) string {
	return summary.existingAs(id, "performer")
}

// existingAs is existing, with the words used when the preview does not name the performer.
func (summary *repairSummary) existingAs(id, unnamed string) string {
	if summary.created[id] {
		return summary.newPerformer(summary.names[id])
	}
	name := summary.names[id]
	label := unnamed
	if strings.TrimSpace(name) != "" {
		label = "**" + text(name) + "**"
	}
	if summary.base != "" && id != "" {
		label = "[" + label + "](<" + summary.base + "/performer/" + url.PathEscape(id) + ">)"
	}
	return label + " (" + code(id) + ")"
}

// newPerformer names a performer the preview creates: never linked, and without its preview ID.
func (summary *repairSummary) newPerformer(name string) string {
	if strings.TrimSpace(name) == "" {
		return "an unnamed performer (*new*)"
	}
	return "**" + text(name) + "** (*new*)"
}

// performer names any performer; a new one with the performer it is split from.
func (summary *repairSummary) performer(id string) string {
	if summary.created[id] {
		return summary.newPerformer(summary.names[id]) + ", split from " + summary.existing(summary.origin[id])
	}
	return summary.existing(id)
}

func providerIDs(keys []string) string {
	ids := make([]string, 0, len(keys))
	for _, key := range keys {
		// Keys are "namespace:externalId"; a namespace can hold colons itself, an external ID not.
		cut := strings.LastIndex(key, ":")
		if cut < 0 {
			ids = append(ids, code(key))
			continue
		}
		ids = append(ids, providerID(key[:cut], key[cut+1:]))
	}
	return joinOr(ids, "none")
}

// movedIDs lists the provider IDs a correction moves.
func movedIDs(correction storage.PerformerIdentityCorrection) string {
	ids := make([]string, 0, len(correction.Aliases))
	for _, alias := range correction.Aliases {
		ids = append(ids, providerID(alias.Namespace, alias.ExternalID))
	}
	return joinOr(ids, "no provider IDs")
}

func providerID(namespace, id string) string {
	return providerLabel(storage.PerformerIDProvider(namespace)) + " " + code(id)
}

// providerLabel writes a provider's name as it is when it is a plain key ("theporndb",
// "stash-box:example.org"), which nothing in Markdown reads, and escaped otherwise.
func providerLabel(provider string) string {
	plainKey := provider != "" && !strings.Contains(provider, "www.") && !strings.Contains(provider, "//") &&
		!strings.ContainsFunc(provider, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".:-", r))
		})
	if plainKey {
		return provider
	}
	return text(provider)
}

func studios(credited []storage.PerformerNameOnlyStudio) string {
	names := make([]string, 0, len(credited))
	for _, studio := range credited {
		name := text(studio.Name)
		if studio.Network != nil && studio.Network.ID != studio.ID {
			name += " (network " + text(studio.Network.Name) + ")"
		}
		names = append(names, name)
	}
	return joinOr(names, "none credited")
}

func joinOr(items []string, empty string) string {
	if len(items) == 0 {
		return empty
	}
	return strings.Join(items, ", ")
}

func compareNames(a, b string) int {
	return cmp.Or(strings.Compare(strings.ToLower(a), strings.ToLower(b)), strings.Compare(a, b))
}

func plural(n int, one, many string) string {
	return number(n) + " " + verb(n, one, many)
}

func verb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// number writes n with thousands separators.
func number(n int) string {
	digits := strconv.Itoa(n)
	sign := ""
	if strings.HasPrefix(digits, "-") {
		sign, digits = "-", digits[1:]
	}
	var grouped strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}
	return sign + grouped.String()
}

// plain flattens a value onto one line: control characters become spaces and bidirectional
// controls are dropped, so a value can neither end its line nor reorder the text around it.
func plain(value string) string {
	value = strings.Map(func(r rune) rune {
		switch {
		// Invisible characters with no role in writing a name: the Arabic letter mark, zero-width
		// space, word joiner and byte-order mark. Zero-width (non-)joiners stay: scripts use them.
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f,
			r == 0x061c, r == 0x200b, r == 0x2060, r == 0xfeff:
			return -1
		case unicode.IsControl(r), r == 0x2028, r == 0x2029:
			return ' '
		}
		return r
	}, value)
	return strings.Join(strings.Fields(value), " ")
}

// text escapes a value for Markdown inline text. HTML's characters become entities; every other
// ASCII punctuation character that Markdown, GitHub's extensions or autolinking read is
// backslash-escaped. Letters, digits, spaces and the punctuation names usually hold stay as
// they are.
func text(value string) string {
	value = plain(value)
	if value == "" {
		return "(no name)"
	}
	var escaped strings.Builder
	for _, r := range value {
		switch {
		case r == '&':
			escaped.WriteString("&amp;")
		case r == '<':
			escaped.WriteString("&lt;")
		case r == '>':
			escaped.WriteString("&gt;")
		case r < 0x80 && unicode.IsPunct(r) || r < 0x80 && unicode.IsSymbol(r):
			if !strings.ContainsRune(`',-/"`, r) {
				escaped.WriteByte('\\')
			}
			escaped.WriteRune(r)
		default:
			escaped.WriteRune(r)
		}
	}
	return escaped.String()
}

// code writes a value as an inline code span, with a fence longer than any run of backticks in it.
func code(value string) string {
	value = plain(value)
	if value == "" {
		return "(none)"
	}
	longest, run := 0, 0
	for _, r := range value {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(value, "`") || strings.HasSuffix(value, "`") {
		value = " " + value + " "
	}
	return fence + value + fence
}

// shellQuote quotes a value for the shell command lines of the document.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(plain(value), "'", `'\''`) + "'"
}

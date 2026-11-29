package featured

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

const (
	// DefaultOverlapThreshold skips a family when this share of the smaller of
	// its scene set and an already picked family's is shared.
	DefaultOverlapThreshold = 0.7
	MinOverlapThreshold     = 0.3
	MaxOverlapThreshold     = 1.0
	// MaxPicks is how many families a calculation keeps: the largest tile cap,
	// so hiding tiles or lowering the cap never needs a recalculation.
	MaxPicks = 200
	// MaxPublishedFamilyTags bounds the tag IDs a tile lists; a larger family
	// opens Scenes through the featuredCategory filter, which reads them all.
	MaxPublishedFamilyTags = 50
	// SceneCoverTagLimit is the number of a scene's least-used tags eligible
	// to represent their families with that scene's cover.
	SceneCoverTagLimit = 2
)

// Scene is one counted scene: not merged away and not hidden by the content
// type the calculation runs under.
type Scene struct {
	ID string
	// AddedUnixNano breaks ties between otherwise comparable artwork.
	AddedUnixNano int64
	// CoverAssetID is the scene's ready cover, or empty.
	CoverAssetID  string
	CoverIdentity string
	CoverIsFrame  bool
	// TagCount measures specificity using all of the scene's tag links.
	TagCount int
	// Studios are the scene's studio IDs.
	Studios []string
}

// Cover is a ready image from a scene or one of its tagged markers.
type Cover struct {
	SceneID  string `json:"sceneId"`
	AssetID  string `json:"assetId"`
	Identity string `json:"identity,omitempty"`
	Marker   bool   `json:"marker,omitempty"`
	Frame    bool   `json:"frame,omitempty"`
}

type MarkerCover struct {
	SceneIndex int32
	AssetID    string
	Identity   string
}

// Input is one library under one content type.
type Input struct {
	Tags []Tag
	// Groups are Groups(Tags); computed once per library.
	Groups [][]string
	// Scenes are the counted scenes; TagScenes indexes them by tag ID.
	Scenes       []Scene
	TagScenes    map[string][]int32
	MarkerCovers map[string][]MarkerCover
	// VisibleScenes filters marker artwork to the same scene visibility as TagScenes.
	VisibleScenes []bool
	// OverlapThreshold is the diversity rule's share, MinOverlapThreshold to
	// MaxOverlapThreshold.
	OverlapThreshold float64
	coverTags        [][SceneCoverTagLimit]string
}

// Pick is one family.
type Pick struct {
	// TagID and Name are the family's most-used member, which names the tile
	// and identifies the family.
	TagID string `json:"tagId"`
	Name  string `json:"name"`
	// TagIDs are the members with counted scenes, most-used first; the family's
	// scenes are the scenes with any of them.
	TagIDs []string `json:"tagIds"`
	// Members are every member, scenes or not; pins and hides match any of them.
	Members     []string `json:"members"`
	SceneCount  int      `json:"sceneCount"`
	StudioCount int      `json:"studioCount"`
	Score       float64  `json:"score"`
	CoverScene  string   `json:"coverSceneId,omitempty"`
	CoverAsset  string   `json:"coverAssetId,omitempty"`
	Covers      []Cover  `json:"covers,omitempty"`
}

type family struct {
	pick   Pick
	scenes []int32
	key    string
}

// Score is ln(1 + scenes) × ln(2 + distinct studios): scenes and studios both
// count, so one studio's tagging habits cannot carry a tag, and a library
// without studios still ranks by scenes.
func Score(scenes, studios int) float64 {
	if scenes < 1 {
		return 0
	}
	return math.Log(1+float64(scenes)) * math.Log(2+float64(max(studios, 0)))
}

// Overlap is shared ÷ the smaller set, for sorted scene sets.
func Overlap(a, b []int32) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared, i, j := 0, 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			shared++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return float64(shared) / float64(min(len(a), len(b)))
}

func compareFamilies(a, b family) int {
	// One-scene families always rank after the rest.
	if (a.pick.SceneCount > 1) != (b.pick.SceneCount > 1) {
		if a.pick.SceneCount > 1 {
			return -1
		}
		return 1
	}
	if a.pick.Score != b.pick.Score {
		if a.pick.Score > b.pick.Score {
			return -1
		}
		return 1
	}
	if c := strings.Compare(a.key, b.key); c != 0 {
		return c
	}
	return strings.Compare(a.pick.TagID, b.pick.TagID)
}

// Select scores every eligible family and picks greedily (families with more
// than one scene first, then by score, then folded name, then ID), skipping a
// family whose scenes overlap an earlier pick's by at least the threshold,
// until MaxPicks.
func Select(input Input) []Pick {
	byID := tagsByID(input.Tags)
	threshold := input.OverlapThreshold
	if threshold < MinOverlapThreshold || threshold > MaxOverlapThreshold {
		threshold = DefaultOverlapThreshold
	}
	candidates := []family{}
	for _, group := range input.Groups {
		if candidate, ok := buildFamily(group, byID, input, true); ok {
			candidates = append(candidates, candidate)
		}
	}
	slices.SortFunc(candidates, compareFamilies)
	picked := []family{}
	for _, candidate := range candidates {
		if len(picked) == MaxPicks {
			break
		}
		overlapping := false
		for _, earlier := range picked {
			if Overlap(candidate.scenes, earlier.scenes) >= threshold {
				overlapping = true
				break
			}
		}
		if !overlapping {
			picked = append(picked, candidate)
		}
	}
	input = input.WithCoverTagRanks()
	result := make([]Pick, len(picked))
	for index, value := range picked {
		result[index] = value.withCovers(input)
	}
	return result
}

// FamilyOf counts the family holding tagID under the input's content type,
// whether or not it is eligible: an administrator's pin shows it anyway. It
// reports false when the family has no counted scene.
func FamilyOf(input Input, tagID string) (Pick, bool) {
	byID := tagsByID(input.Tags)
	for _, group := range input.Groups {
		if slices.Contains(group, tagID) {
			value, ok := buildFamily(group, byID, input, false)
			if !ok {
				return Pick{}, false
			}
			return value.withCovers(input.WithCoverTagRanks()), true
		}
	}
	return Pick{}, false
}

func tagsByID(tags []Tag) map[string]Tag {
	byID := make(map[string]Tag, len(tags))
	for _, tag := range tags {
		byID[tag.ID] = tag
	}
	return byID
}

// buildFamily counts one group under the input's content type. With
// requireEligible, the family is a candidate only when its deciding member is
// eligible.
func buildFamily(group []string, byID map[string]Tag, input Input, requireEligible bool) (family, bool) {
	type member struct {
		tag   Tag
		count int
	}
	members := make([]member, 0, len(group))
	for _, id := range group {
		members = append(members, member{tag: byID[id], count: len(input.TagScenes[id])})
	}
	slices.SortStableFunc(members, func(a, b member) int {
		if a.count != b.count {
			return b.count - a.count
		}
		return strings.Compare(strings.ToLower(a.tag.Name), strings.ToLower(b.tag.Name))
	})
	if members[0].count == 0 {
		return family{}, false
	}
	if requireEligible {
		// Eligibility follows the most-used member with a StashDB category,
		// else the most-used member.
		decider := members[0].tag
		for _, item := range members {
			if item.count > 0 && (item.tag.Category != "" || item.tag.CategoryGroup != "") {
				decider = item.tag
				break
			}
		}
		if eligible, _ := TagEligible(decider); !eligible {
			return family{}, false
		}
	}
	scenes := []int32{}
	withScenes, all := []string{}, make([]string, 0, len(members))
	for _, item := range members {
		scenes = append(scenes, input.TagScenes[item.tag.ID]...)
		all = append(all, item.tag.ID)
		if item.count > 0 {
			withScenes = append(withScenes, item.tag.ID)
		}
	}
	slices.Sort(scenes)
	scenes = slices.Compact(scenes)
	studios := map[string]bool{}
	for _, index := range scenes {
		scene := input.Scenes[index]
		for _, studio := range scene.Studios {
			studios[studio] = true
		}
	}
	return family{scenes: scenes, key: FamilyKey(members[0].tag.Name) + "\x00" + strings.ToLower(members[0].tag.Name),
		pick: Pick{TagID: members[0].tag.ID, Name: members[0].tag.Name, TagIDs: withScenes, Members: all,
			SceneCount: len(scenes), StudioCount: len(studios), Score: Score(len(scenes), len(studios))}}, true
}

// WithCoverTagRanks indexes the rarest tags for every scene in this content
// type. Tag ID breaks usage ties deterministically. Select and pinned families
// can share the index when they are calculated together.
func (input Input) WithCoverTagRanks() Input {
	if input.coverTags != nil {
		return input
	}
	input.coverTags = make([][SceneCoverTagLimit]string, len(input.Scenes))
	for tagID, indexes := range input.TagScenes {
		for _, index := range indexes {
			ranked := &input.coverTags[index]
			for rank, earlier := range ranked {
				earlierCount := len(input.TagScenes[earlier])
				if earlier == "" || len(indexes) < earlierCount || (len(indexes) == earlierCount && tagID < earlier) {
					copy(ranked[rank+1:], ranked[rank:])
					ranked[rank] = tagID
					break
				}
			}
		}
	}
	return input
}

func (value family) withCovers(input Input) Pick {
	type ranked struct {
		cover Cover
		scene Scene
		rank  int
	}
	var markers, covers []ranked
	for _, tag := range value.pick.Members {
		rank := 1
		if tag == value.pick.TagID {
			rank = 0
		}
		for _, image := range input.MarkerCovers[tag] {
			if input.VisibleScenes != nil && !input.VisibleScenes[image.SceneIndex] {
				continue
			}
			scene := input.Scenes[image.SceneIndex]
			markers = append(markers, ranked{scene: scene, rank: rank, cover: Cover{
				SceneID: scene.ID, AssetID: image.AssetID, Identity: image.Identity, Marker: true}})
		}
	}
	for _, index := range value.scenes {
		scene := input.Scenes[index]
		if scene.CoverAssetID == "" || !slices.ContainsFunc(input.coverTags[index][:], func(tagID string) bool {
			return slices.Contains(value.pick.TagIDs, tagID)
		}) {
			continue
		}
		rank := 0
		if scene.CoverIsFrame {
			rank = 1
		}
		covers = append(covers, ranked{scene: scene, rank: rank, cover: Cover{
			SceneID: scene.ID, AssetID: scene.CoverAssetID, Identity: scene.CoverIdentity, Frame: scene.CoverIsFrame}})
	}
	pick := value.pick
	seen := map[string]bool{}
	// A response has at most MaxPicks-1 other tiles that can reserve an
	// image. Retain a full page of distinct choices across all priorities.
choicesByPriority:
	for _, choices := range [][]ranked{markers, covers} {
		slices.SortFunc(choices, func(a, b ranked) int {
			if a.rank != b.rank {
				return a.rank - b.rank
			}
			if a.scene.TagCount != b.scene.TagCount {
				return a.scene.TagCount - b.scene.TagCount
			}
			if a.scene.AddedUnixNano != b.scene.AddedUnixNano {
				return cmp.Compare(b.scene.AddedUnixNano, a.scene.AddedUnixNano)
			}
			if order := strings.Compare(b.scene.ID, a.scene.ID); order != 0 {
				return order
			}
			return strings.Compare(a.cover.AssetID, b.cover.AssetID)
		})
		for _, choice := range choices {
			if seen[choice.cover.Key()] {
				continue
			}
			seen[choice.cover.Key()] = true
			pick.Covers = append(pick.Covers, choice.cover)
			if len(pick.Covers) == MaxPicks {
				break choicesByPriority
			}
		}
	}
	// Keep the first choice readable by servers using the earlier snapshot shape.
	if len(pick.Covers) > 0 {
		pick.CoverScene, pick.CoverAsset = pick.Covers[0].SceneID, pick.Covers[0].AssetID
	}
	return pick
}

func (cover Cover) Key() string {
	if cover.Identity != "" {
		return "checksum:" + cover.Identity
	}
	return "asset:" + cover.AssetID
}

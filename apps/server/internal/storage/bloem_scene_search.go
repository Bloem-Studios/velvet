package storage

import (
	"strings"
	"unicode"
)

// Bloem: scene search. Upstream's discovery search matches a scene by its title
// only, as one substring, and lists every kind A to Z: "riley reid" found the 6
// of her 21 scenes with her name in the title, "angela white anal" found none,
// and "brazzers" found 10 scenes, not the studio's 876. A scene list's Search
// splits the query into words; a scene matches when every word is in its title
// or in the name of one of its performers, studios or tags. The relevance sort
// ranks the whole query in the title, or a performer or studio of exactly that
// name, first; then every word in the title; then the rest; newest first within
// a rank. Each word reads the matching names once (an uncorrelated IN), about
// 30-100 ms on 21,900 scenes and 483k links.

// SceneSortRelevance orders a searched scene list by how well it matches; it
// needs a Search and takes no cursor (windowed pages read it by offset).
const SceneSortRelevance = "relevance"

const (
	bloemSearchMaxWords   = 8
	bloemSearchMinWordLen = 2
)

// bloemSearchWords splits a search into lower-case words of at least two
// characters (letters and digits; other characters separate words), at most
// eight, without repeats.
func bloemSearchWords(search string) []string {
	fields := strings.FieldsFunc(strings.ToLower(search), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' && r != '’'
	})
	words := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, field := range fields {
		field = strings.Trim(field, "'’")
		if len([]rune(field)) < bloemSearchMinWordLen || seen[field] {
			continue
		}
		seen[field] = true
		words = append(words, field)
		if len(words) == bloemSearchMaxWords {
			break
		}
	}
	return words
}

// bloemLikeContains is a LIKE pattern (escape '!') matching value anywhere.
func bloemLikeContains(value string) string {
	return "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(value) + "%"
}

// bloemSearchEntityScenes selects the scenes linked to a performer, studio or
// tag of the library whose name matches a LIKE pattern (arguments: library, pattern).
const bloemSearchEntityScenes = `SELECT search_rel.scene_id FROM scene_entity_relationships search_rel
	JOIN catalog_entities search_entity ON search_entity.id=search_rel.entity_id
	WHERE search_entity.library_id=? AND search_entity.kind IN ('performer','studio','tag')
	AND LOWER(search_entity.name) LIKE ? ESCAPE '!'`

// bloemSearchWordCondition is one word's condition on `scene` and its arguments.
func bloemSearchWordCondition(libraryID, word string) (string, []any) {
	pattern := bloemLikeContains(word)
	return ` AND (LOWER(scene.title) LIKE ? ESCAPE '!' OR scene.id IN (` + bloemSearchEntityScenes + `))`,
		[]any{pattern, libraryID, pattern}
}

// bloemRelevanceKeySource is the relevance sort's key source (as the release
// date's: the scenes columns the filters read, plus `relevance`) and its
// arguments, which come before the filters' in the key query.
func bloemRelevanceKeySource(libraryID, search string, words []string) (string, []any) {
	phrase := strings.Join(strings.Fields(strings.ToLower(search)), " ")
	titleWords := make([]string, len(words))
	arguments := []any{bloemLikeContains(phrase), libraryID, phrase}
	for index, word := range words {
		titleWords[index] = `LOWER(s.title) LIKE ? ESCAPE '!'`
		arguments = append(arguments, bloemLikeContains(word))
	}
	rank := `CASE WHEN LOWER(s.title) LIKE ? ESCAPE '!' THEN 0
		WHEN s.id IN (SELECT exact_rel.scene_id FROM scene_entity_relationships exact_rel
			JOIN catalog_entities exact_entity ON exact_entity.id=exact_rel.entity_id
			WHERE exact_entity.library_id=? AND exact_entity.kind IN ('performer','studio') AND LOWER(exact_entity.name)=?) THEN 0
		WHEN ` + strings.Join(titleWords, " AND ") + ` THEN 1 ELSE 2 END`
	// The trailing library placeholder takes the filters' first argument (the library), as the
	// release-date key source's does.
	return `(SELECT s.id,s.library_id,s.title,s.created_at,s.updated_at,s.content_categories,s.video_formats,` +
		rank + ` AS relevance FROM scenes s WHERE s.library_id=?) scene WHERE 1=1`, arguments
}

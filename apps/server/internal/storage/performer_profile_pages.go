package storage

import (
	"net/url"
	"slices"
	"strings"
)

// A link two records share corroborates only when it is one performer's page: a shape, per site,
// that names the performer, such as IAFD's person.rme/id=… or Babepedia's /babe/<name> (review
// finding: two "Corinne" records merged because both listed IAFD's homepage). A homepage, a
// search, a listing or any other page of the site counts for nothing, and so does a site Core
// has no shape for.

// performerPageShape reports whether a page's path segments (unescaped, without empty ones) and
// query are one performer's page on its site.
type performerPageShape func(segments []string, query url.Values) bool

// performerPageSite is a site whose performer pages corroborate: shared is true for a third-party
// profile site (both records linking one of its pages is a shared profile), false for a provider's
// own site, whose shared page is a link to the other's provider record.
type performerPageSite struct {
	shape  performerPageShape
	shared bool
}

// performerPageSites are the sites Core recognizes a performer page on, by host (a subdomain
// counts as its site: api.theporndb.net is theporndb.net).
var performerPageSites = map[string]performerPageSite{
	// Providers' own sites.
	"stashdb.org":   {shape: stashBoxPerformerPage},
	"fansdb.cc":     {shape: stashBoxPerformerPage},
	"theporndb.net": {shape: thePornDBPerformerPage},
	"javdb.com":     {shape: namedPage("actors")},
	// Third-party profile sites; IAFD, Babepedia and Boobpedia are providers too, and a page of
	// theirs both records link is a shared profile either way.
	"iafd.com":              {shape: iafdPerformerPage, shared: true},
	"babepedia.com":         {shape: namedPage("babe"), shared: true},
	"boobpedia.com":         {shape: namedPage("boobs"), shared: true},
	"indexxx.com":           {shape: namedPage("m"), shared: true},
	"data18.com":            {shape: namedPage("name"), shared: true},
	"adultfilmdatabase.com": {shape: namedPage("actor"), shared: true},
	"egafd.com":             {shape: egafdPerformerPage, shared: true},
	"thenude.com":           {shape: theNudePerformerPage, shared: true},
	"eurobabeindex.com":     {shape: eurobabeIndexPerformerPage, shared: true},
	"freeones.com":          {shape: freeOnesPerformerPage, shared: true},
	// Social profiles: a handle's own page.
	"twitter.com":   {shape: handlePage("home", "search", "explore", "hashtag", "i", "intent", "share", "login", "signup", "settings", "messages", "notifications", "tos", "privacy"), shared: true},
	"x.com":         {shape: handlePage("home", "search", "explore", "hashtag", "i", "intent", "share", "login", "signup", "settings", "messages", "notifications", "tos", "privacy"), shared: true},
	"instagram.com": {shape: handlePage("p", "reel", "reels", "explore", "stories", "accounts", "direct", "tv", "about", "legal"), shared: true},
	"onlyfans.com":  {shape: handlePage("my", "search", "help", "terms", "privacy", "about", "faq", "login", "signup", "home"), shared: true},
	"fansly.com":    {shape: handlePage("explore", "search", "home", "settings", "messages", "notifications", "tos", "privacy", "login", "signup"), shared: true},
	"tiktok.com":    {shape: tikTokPerformerPage, shared: true},
	"reddit.com":    {shape: redditPerformerPage, shared: true},
}

// performerPageOf finds the site of a normalized link (host, path, query; see
// normalizeProfileURL) and reports whether the link is one performer's page on it. stashBox is a
// stash-box endpoint's host Core knows from a provider namespace: its performer pages have
// stash-box's shape.
func performerPageOf(link string, stashBox func(host string) bool) (page, shared bool) {
	host, segments, query, ok := performerPageParts(link)
	if !ok {
		return false, false
	}
	for site, known := range performerPageSites {
		if host == site || strings.HasSuffix(host, "."+site) {
			return known.shape(segments, query), known.shared
		}
	}
	if stashBox != nil && stashBox(host) {
		return stashBoxPerformerPage(segments, query), false
	}
	return false, false
}

// performerPageParts splits a normalized link into its lower-case host, its path segments
// (unescaped, without empty ones) and its query; ok is false when either does not decode.
func performerPageParts(link string) (host string, segments []string, query url.Values, ok bool) {
	host, rest, _ := strings.Cut(link, "/")
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	path, rawQuery, _ := strings.Cut(rest, "?")
	segments = []string{}
	for _, segment := range strings.Split(path, "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return "", nil, nil, false
		}
		if decoded = strings.TrimSpace(decoded); decoded != "" {
			segments = append(segments, decoded)
		}
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", nil, nil, false
	}
	return host, segments, query, true
}

// stashBoxPerformerPage is a stash-box performer page: /performers/<id>, optionally followed by a
// tab of it (/performers/<id>/scenes), or /performer?id=<id>, where <id> is a stash-box ID (a
// UUID). Any other second segment is a page of the site, not of one performer: /performers/search,
// /performers/add and the like count for nothing.
func stashBoxPerformerPage(segments []string, query url.Values) bool {
	switch {
	case len(segments) == 0:
		return false
	case strings.EqualFold(segments[0], "performers"):
		return (len(segments) == 2 || len(segments) == 3 && slices.Contains(stashBoxPerformerTabs, strings.ToLower(segments[2]))) &&
			stashBoxID(segments[1])
	case strings.EqualFold(segments[0], "performer"):
		return len(segments) == 1 && stashBoxID(strings.TrimSpace(query.Get("id")))
	}
	return false
}

// thePornDBPerformerPage is ThePornDB's performer page: stash-box's shape with its ID (a UUID), or
// /performers/<slug>, the form ThePornDB's own site links, optionally followed by a tab. A slug
// is lower-case letters, digits and hyphens, and not one of the site's own pages under
// /performers (thePornDBReservedPages); /performer?id=<slug> is read the same way.
func thePornDBPerformerPage(segments []string, query url.Values) bool {
	if stashBoxPerformerPage(segments, query) {
		return true
	}
	if len(segments) == 1 && strings.EqualFold(segments[0], "performer") {
		return thePornDBSlug(strings.TrimSpace(query.Get("id")))
	}
	return len(segments) >= 2 && len(segments) <= 3 && strings.EqualFold(segments[0], "performers") &&
		(len(segments) == 2 || slices.Contains(stashBoxPerformerTabs, strings.ToLower(segments[2]))) &&
		thePornDBSlug(segments[1])
}

// thePornDBReservedPages are ThePornDB's own pages under /performers, which name no performer.
var thePornDBReservedPages = []string{"search", "add", "create", "new", "edit", "random", "popular", "trending",
	"top", "latest", "recent", "index", "list", "all", "filter", "favourites", "favorites", "requests", "duplicates"}

// thePornDBSlug reports whether value is a ThePornDB performer slug: letters, digits and inner
// hyphens, and not a reserved page. Case is ignored, as ThePornDB's own links ignore it: a stored
// link may keep a slug's capitals (Hollis-Halden-TS).
func thePornDBSlug(value string) bool {
	value = strings.ToLower(value)
	if value == "" || value[0] == '-' || value[len(value)-1] == '-' || slices.Contains(thePornDBReservedPages, value) {
		return false
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '-' {
			return false
		}
	}
	return true
}

// stashBoxIDPage reports whether a normalized link is a stash-box performer page naming its
// performer by stash-box ID (a UUID), on any host: not a ThePornDB slug page.
func stashBoxIDPage(link string) bool {
	_, segments, query, ok := performerPageParts(link)
	return ok && stashBoxPerformerPage(segments, query)
}

// stashBoxPerformerTabs are the pages of one performer after its ID.
var stashBoxPerformerTabs = []string{"scenes", "movies", "images", "photos", "galleries", "edits", "edit", "merge"}

// stashBoxID reports whether value is a stash-box ID: a UUID, 8-4-4-4-12 hexadecimal digits.
func stashBoxID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, character := range value {
		switch {
		case index == 8 || index == 13 || index == 18 || index == 23:
			if character != '-' {
				return false
			}
		case !strings.ContainsRune("0123456789abcdefABCDEF", character):
			return false
		}
	}
	return true
}

// namedPage is a page under one directory naming its performer: /<directory>/<name>, with nothing
// after the name but an optional tab.
func namedPage(directory string) performerPageShape {
	return func(segments []string, _ url.Values) bool {
		return len(segments) >= 2 && len(segments) <= 3 && strings.EqualFold(segments[0], directory)
	}
}

// iafdPerformerPage is IAFD's person page: /person.rme/id=<id>, the older
// /person.rme/perfid=<id>/gender=<g>/<name>.htm, or the oldest /person.asp?perfid=<id>&gender=<g>
// (all three are what performers' records link; a title page, a search or the homepage is none).
func iafdPerformerPage(segments []string, query url.Values) bool {
	if len(segments) == 1 && strings.EqualFold(segments[0], "person.asp") {
		return strings.TrimSpace(query.Get("perfid")) != "" || strings.TrimSpace(query.Get("id")) != ""
	}
	if len(segments) < 2 || !strings.EqualFold(segments[0], "person.rme") {
		return false
	}
	for _, prefix := range []string{"id=", "perfid="} {
		if value, found := strings.CutPrefix(strings.ToLower(segments[1]), prefix); found && value != "" {
			return true
		}
	}
	return false
}

// egafdPerformerPage is EGAFD's details page: /actresses/details.php/id/<id> (or /actors/…).
func egafdPerformerPage(segments []string, _ url.Values) bool {
	return len(segments) == 4 && (strings.EqualFold(segments[0], "actresses") || strings.EqualFold(segments[0], "actors")) &&
		strings.EqualFold(segments[1], "details.php") && strings.EqualFold(segments[2], "id")
}

// theNudePerformerPage is The Nude's model page: /<Name>_<number>.htm.
func theNudePerformerPage(segments []string, _ url.Values) bool {
	if len(segments) != 1 {
		return false
	}
	stem, found := strings.CutSuffix(strings.ToLower(segments[0]), ".htm")
	if !found {
		return false
	}
	name, number, found := strings.Cut(stem, "_")
	return found && name != "" && digitsOnly(number)
}

// eurobabeIndexPerformerPage is Eurobabeindex's model page: /sbandoindex/<name>.html.
func eurobabeIndexPerformerPage(segments []string, _ url.Values) bool {
	if len(segments) != 2 || !strings.EqualFold(segments[0], "sbandoindex") {
		return false
	}
	stem, found := strings.CutSuffix(strings.ToLower(segments[1]), ".html")
	return found && stem != "" && stem != "index"
}

// freeOnesPerformerPage is a FreeOnes page that can only be a performer's: one of a performer's
// tabs, /<name>/bio (or /profile, /links, /feed, /photos, /videos), or the old
// /html/<letter>_links/<Name>/. A bare /<name> counts for nothing: it has the shape of the site's
// own pages (/about, /forums, /de), which no list of them tells apart reliably (
// two records sharing freeones.com/about merged).
func freeOnesPerformerPage(segments []string, _ url.Values) bool {
	switch {
	case len(segments) == 2:
		switch strings.ToLower(segments[1]) {
		case "bio", "profile", "links", "feed", "photos", "videos":
			return !strings.EqualFold(segments[0], "html") && !strings.EqualFold(segments[0], "forums")
		}
	case len(segments) == 3 && strings.EqualFold(segments[0], "html"):
		letter, found := strings.CutSuffix(strings.ToLower(segments[1]), "_links")
		return found && len(letter) == 1 && letter[0] >= 'a' && letter[0] <= 'z'
	}
	return false
}

// handlePage is a social site's profile page: /<handle>, optionally followed by a tab of it; the
// site's own pages, named in reserved, are not handles.
func handlePage(reserved ...string) performerPageShape {
	return func(segments []string, _ url.Values) bool {
		if len(segments) == 0 || len(segments) > 2 {
			return false
		}
		handle := strings.ToLower(strings.TrimPrefix(segments[0], "@"))
		if handle == "" {
			return false
		}
		for _, word := range reserved {
			if handle == word {
				return false
			}
		}
		return true
	}
}

// tikTokPerformerPage is a TikTok profile: /@<handle>.
func tikTokPerformerPage(segments []string, _ url.Values) bool {
	return len(segments) >= 1 && len(segments) <= 2 && len(segments[0]) > 1 && strings.HasPrefix(segments[0], "@")
}

// redditPerformerPage is a Reddit user's page: /user/<name> or /u/<name>.
func redditPerformerPage(segments []string, _ url.Values) bool {
	return len(segments) >= 2 && len(segments) <= 3 && (strings.EqualFold(segments[0], "user") || strings.EqualFold(segments[0], "u"))
}

// digitsOnly reports whether value is one or more ASCII digits.
func digitsOnly(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

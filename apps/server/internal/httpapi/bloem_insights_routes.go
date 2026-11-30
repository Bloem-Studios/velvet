package httpapi

// Bloem: the play log's Insights (aggregates over a date range) for the
// admin Insights page. The route is in bloemRoutes(); like the other admin
// reads it uses readCatalog plus the administrator check in
// bloemActivityAdmin, so it is not audited.

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
)

// bloemInsightsMaxDays bounds an Insights range, in calendar days of the
// requested time zone.
const bloemInsightsMaxDays = 400

const bloemInsightsTZMessage = "tz must be an IANA time zone such as Europe/Amsterdam."

type bloemInsightsJSON struct {
	Plays          int                        `json:"plays"`
	Viewers        int                        `json:"viewers"`
	WatchedMS      int64                      `json:"watchedMs"`
	CompletionRate float64                    `json:"completionRate"`
	PeakConcurrent int                        `json:"peakConcurrent"`
	PeakAt         *time.Time                 `json:"peakAt"`
	Days           []bloemInsightsDayJSON     `json:"days"`
	Hours          []bloemInsightsHourJSON    `json:"hours"`
	TopTitles      []bloemInsightsTitleJSON   `json:"topTitles"`
	TopPeople      []bloemInsightsPersonJSON  `json:"topPeople"`
	Delivery       bloemInsightsDeliveryJSON  `json:"delivery"`
	Libraries      []bloemInsightsLibraryJSON `json:"libraries"`
}

type bloemInsightsDayJSON struct {
	Date      string `json:"date"`
	Plays     int    `json:"plays"`
	WatchedMS int64  `json:"watchedMs"`
}

type bloemInsightsHourJSON struct {
	Hour  int `json:"hour"`
	Plays int `json:"plays"`
}

type bloemInsightsTitleJSON struct {
	SceneID     string `json:"sceneId"`
	SceneTitle  string `json:"sceneTitle"`
	LibraryID   string `json:"libraryId"`
	LibraryName string `json:"libraryName"`
	Plays       int    `json:"plays"`
	WatchedMS   int64  `json:"watchedMs"`
}

type bloemInsightsPersonJSON struct {
	AccountDigest string `json:"accountDigest"`
	DisplayName   string `json:"displayName"`
	Email         string `json:"email"`
	Plays         int    `json:"plays"`
	WatchedMS     int64  `json:"watchedMs"`
}

type bloemInsightsDeliveryJSON struct {
	Direct            int `json:"direct"`
	Remux             int `json:"remux"`
	Transcode         int `json:"transcode"`
	TranscodeGPU      int `json:"transcodeGpu"`
	TranscodeSoftware int `json:"transcodeSoftware"`
}

type bloemInsightsLibraryJSON struct {
	LibraryID   string `json:"libraryId"`
	LibraryName string `json:"libraryName"`
	Plays       int    `json:"plays"`
	WatchedMS   int64  `json:"watchedMs"`
}

func (handler *Handler) bloemActivityInsights(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.bloemActivityAdmin(response, request)
	if !ok {
		return
	}
	query, message := bloemInsightsQuery(request.URL.Query())
	if message != "" {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", message)
		return
	}
	insights, err := store.Insights(request.Context(), query)
	if errors.Is(err, activity.ErrUnknownInsightsTimeZone) {
		// Go knew the zone, the database does not (its zone data differs).
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", bloemInsightsTZMessage)
		return
	}
	if err != nil {
		bloemInternalError(response, request, "insights", err)
		return
	}
	writeJSON(response, http.StatusOK, bloemInsightsBody(insights))
}

// bloemInsightsQuery reads Insights' query parameters: from and to are
// required (as History's: RFC 3339 or YYYY-MM-DD), to after from and at most
// 400 calendar days later in tz; tz is an IANA zone (default UTC). An empty
// parameter is no parameter; one given twice is refused. It returns a message
// for the first invalid parameter.
func bloemInsightsQuery(values url.Values) (activity.InsightsQuery, string) {
	var query activity.InsightsQuery
	for name, given := range values {
		if len(given) > 1 {
			return query, "The parameter " + name + " is given more than once."
		}
	}
	for _, bound := range []struct {
		name   string
		target *time.Time
	}{{"from", &query.From}, {"to", &query.To}} {
		raw := values.Get(bound.name)
		if raw == "" {
			return query, bound.name + " is required."
		}
		at, ok := bloemParseInstant(raw)
		if !ok {
			return query, bound.name + " must be an RFC 3339 timestamp or a YYYY-MM-DD date."
		}
		*bound.target = at
	}
	query.Location = time.UTC
	if name := values.Get("tz"); name != "" {
		// "Local" is the server's own zone, which PostgreSQL does not know by
		// that name.
		location, err := time.LoadLocation(name)
		if err != nil || name == "Local" {
			return query, bloemInsightsTZMessage
		}
		query.Location = location
	}
	if !query.To.After(query.From) {
		return query, "to must be after from."
	}
	// Calendar days in tz, so a range of local midnights across a daylight
	// saving change is not an hour too long.
	if query.To.After(query.From.In(query.Location).AddDate(0, 0, bloemInsightsMaxDays)) {
		return query, "The range from from to to must be at most 400 days."
	}
	query.LibraryID = values.Get("libraryId")
	return query, ""
}

func bloemInsightsBody(insights activity.Insights) bloemInsightsJSON {
	body := bloemInsightsJSON{Plays: insights.Plays, Viewers: insights.Viewers, WatchedMS: insights.WatchedMS,
		CompletionRate: insights.CompletionRate, PeakConcurrent: insights.PeakConcurrent,
		Days:      make([]bloemInsightsDayJSON, 0, len(insights.Days)),
		Hours:     make([]bloemInsightsHourJSON, 0, len(insights.Hours)),
		TopTitles: make([]bloemInsightsTitleJSON, 0, len(insights.TopTitles)),
		TopPeople: make([]bloemInsightsPersonJSON, 0, len(insights.TopPeople)),
		Delivery: bloemInsightsDeliveryJSON{Direct: insights.Delivery.Direct, Remux: insights.Delivery.Remux,
			Transcode: insights.Delivery.Transcode, TranscodeGPU: insights.Delivery.TranscodeGPU,
			TranscodeSoftware: insights.Delivery.TranscodeSoftware},
		Libraries: make([]bloemInsightsLibraryJSON, 0, len(insights.Libraries))}
	if insights.PeakAt != nil {
		peak := insights.PeakAt.UTC()
		body.PeakAt = &peak
	}
	for _, day := range insights.Days {
		body.Days = append(body.Days, bloemInsightsDayJSON{Date: day.Date, Plays: day.Plays,
			WatchedMS: day.WatchedMS})
	}
	for _, hour := range insights.Hours {
		body.Hours = append(body.Hours, bloemInsightsHourJSON{Hour: hour.Hour, Plays: hour.Plays})
	}
	for _, title := range insights.TopTitles {
		body.TopTitles = append(body.TopTitles, bloemInsightsTitleJSON{SceneID: title.SceneID,
			SceneTitle: title.SceneTitle, LibraryID: title.LibraryID, LibraryName: title.LibraryName,
			Plays: title.Plays, WatchedMS: title.WatchedMS})
	}
	for _, person := range insights.TopPeople {
		body.TopPeople = append(body.TopPeople, bloemInsightsPersonJSON{AccountDigest: person.AccountDigest,
			DisplayName: person.DisplayName, Email: person.Email, Plays: person.Plays,
			WatchedMS: person.WatchedMS})
	}
	for _, library := range insights.Libraries {
		body.Libraries = append(body.Libraries, bloemInsightsLibraryJSON{LibraryID: library.LibraryID,
			LibraryName: library.LibraryName, Plays: library.Plays, WatchedMS: library.WatchedMS})
	}
	return body
}

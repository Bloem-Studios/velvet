package httpapi

// Bloem: one person's activity (totals, live sessions, recent viewings,
// devices and addresses) for the admin person panel. The route is in
// bloemRoutes(); like the other admin reads it uses readCatalog plus the
// administrator check in bloemActivityAdmin, so it is not audited.

import (
	"errors"
	"net/http"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
)

type bloemPersonJSON struct {
	AccountDigest  string                   `json:"accountDigest"`
	DisplayName    string                   `json:"displayName"`
	Email          string                   `json:"email"`
	Plays          int                      `json:"plays"`
	WatchedMS      int64                    `json:"watchedMs"`
	CompletionRate float64                  `json:"completionRate"`
	FirstPlayedAt  *time.Time               `json:"firstPlayedAt"`
	LastPlayedAt   *time.Time               `json:"lastPlayedAt"`
	Live           []bloemLiveSessionJSON   `json:"live"`
	Recent         []bloemHistoryEntryJSON  `json:"recent"`
	Devices        []bloemPersonDeviceJSON  `json:"devices"`
	Addresses      []bloemPersonAddressJSON `json:"addresses"`
}

type bloemPersonDeviceJSON struct {
	Label     string    `json:"label"`
	Plays     int       `json:"plays"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
}

type bloemPersonAddressJSON struct {
	IP        string    `json:"ip"`
	Plays     int       `json:"plays"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
}

func (handler *Handler) bloemActivityPerson(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.bloemActivityAdmin(response, request)
	if !ok {
		return
	}
	accountDigest := request.PathValue("accountDigest")
	if !bloemIsAccountDigest(accountDigest) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"accountDigest must be 64 lowercase hexadecimal characters.")
		return
	}
	person, err := store.PersonDetail(request.Context(), accountDigest)
	if errors.Is(err, activity.ErrPersonNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "person_not_found",
			"No profile or viewing has this account digest.")
		return
	}
	if err != nil {
		bloemInternalError(response, request, "person", err)
		return
	}
	writeJSON(response, http.StatusOK, bloemPersonBody(person))
}

// bloemIsAccountDigest reports whether value is an account digest: a
// SHA-256 in lowercase hexadecimal, as PrincipalIdentityDigest makes them.
func bloemIsAccountDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range []byte(value) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func bloemPersonBody(person activity.PersonDetail) bloemPersonJSON {
	body := bloemPersonJSON{AccountDigest: person.AccountDigest, DisplayName: person.DisplayName,
		Email: person.Email, Plays: person.Plays, WatchedMS: person.WatchedMS,
		CompletionRate: person.CompletionRate, Live: bloemLiveSessionsBody(person.Live),
		Recent:    bloemHistoryEntriesBody(person.Recent),
		Devices:   make([]bloemPersonDeviceJSON, 0, len(person.Devices)),
		Addresses: make([]bloemPersonAddressJSON, 0, len(person.Addresses))}
	if person.FirstPlayedAt != nil {
		first := person.FirstPlayedAt.UTC()
		body.FirstPlayedAt = &first
	}
	if person.LastPlayedAt != nil {
		last := person.LastPlayedAt.UTC()
		body.LastPlayedAt = &last
	}
	for _, device := range person.Devices {
		body.Devices = append(body.Devices, bloemPersonDeviceJSON{Label: device.Label, Plays: device.Plays,
			FirstSeen: device.FirstSeen.UTC(), LastSeen: device.LastSeen.UTC()})
	}
	for _, address := range person.Addresses {
		body.Addresses = append(body.Addresses, bloemPersonAddressJSON{IP: address.IP, Plays: address.Plays,
			FirstSeen: address.FirstSeen.UTC(), LastSeen: address.LastSeen.UTC()})
	}
	return body
}

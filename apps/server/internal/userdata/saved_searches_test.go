package userdata

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// home-rails.v7 adds saved searches and their clear-generation category,
// saved_searches. These tests pin what Core sends and accepts.

func savedSearchPut(id string, input *SavedSearchInput) Request {
	generation := int64(0)
	return Request{Operation: OpPutSavedSearch, At: time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC),
		SavedSearchID: id, SavedSearch: input, ClearGeneration: &generation}
}

func validSavedSearchInput() *SavedSearchInput {
	return &SavedSearchInput{Name: "Girls VR, newest", Page: "scenes", Query: "beach",
		Filters: json.RawMessage(`{"tags":"t1,t2","sort":"date","dir":"DESC","vrFilter":"vr-only","contentCategory":"gay","list":["a","b"]}`)}
}

// v7Answer answers a call with its contract and the generations of that
// contract, plus extra fields.
func v7Answer(call Call, extra map[string]any) Reply {
	var sent struct {
		Contract string `json:"contract"`
	}
	_ = json.Unmarshal(call.Payload, &sent)
	answer := map[string]any{"contract": sent.Contract, "clearGenerations": zeroGenerationsFor(sent.Contract)}
	for key, value := range extra {
		answer[key] = value
	}
	encoded, _ := json.Marshal(answer)
	return Reply{OK: true, Payload: encoded}
}

func sentContract(t *testing.T, call Call) map[string]any {
	t.Helper()
	var sent map[string]any
	if err := json.Unmarshal(call.Payload, &sent); err != nil {
		t.Fatal(err)
	}
	return sent
}

func TestSavedSearchOperationsNeedHomeRailsV7(t *testing.T) {
	requests := []Request{
		{Operation: OpListSavedSearches},
		savedSearchPut("search-1", validSavedSearchInput()),
		{Operation: OpDeleteSavedSearch, SavedSearchID: "search-1", ClearGeneration: new(int64)},
		{Operation: OpClearCategories, Categories: []string{CategorySavedSearches}},
	}
	for _, request := range requests {
		catalog, host, _ := newMemoryCatalog(declarations["v1-v6"])
		if _, err := catalog.Invoke(context.Background(), subject, "user", request); !errors.Is(err, ErrUpgradeRequired) {
			t.Fatalf("%s to a v6 provider: %v, want upgrade required", request.Operation, err)
		}
		if len(host.sent()) != 0 {
			t.Fatalf("%s reached a provider that cannot serve it", request.Operation)
		}
	}
}

func TestEveryUserOperationTravelsUnderTheNewestDeclaredContract(t *testing.T) {
	for declaration, want := range map[string]string{"v6": ContractV6, "v1-v6": ContractV6, "v7": ContractV7, "v1-v7": ContractV7} {
		catalog, host, _ := newMemoryCatalog(declarations[declaration])
		host.reply = func(_ context.Context, call Call) (Reply, error) {
			return v7Answer(call, map[string]any{"items": []any{}}), nil
		}
		if _, err := catalog.Invoke(context.Background(), subject, "user", Request{Operation: OpListPlaylists}); err != nil {
			t.Fatalf("%s: %v", declaration, err)
		}
		if got := sentContract(t, host.sent()[0])["contract"]; got != want {
			t.Fatalf("%s: list_playlists went out under %v, want %s", declaration, got, want)
		}
	}
	// Core's handoff import keeps the oldest contract that carries it.
	catalog, host, _ := newMemoryCatalog(declarations["v1-v7"])
	request := fixtureRequests(t)["import"]
	_, _ = catalog.Invoke(context.Background(), subject, "user", request)
	if calls := host.sent(); len(calls) != 1 || sentContract(t, calls[0])["contract"] != ContractV1 {
		t.Fatalf("import contract: %v", calls)
	}
}

func TestSavedSearchWritesCarryTheirFieldsAndGeneration(t *testing.T) {
	catalog, host, _ := newMemoryCatalog(declarations["v1-v7"])
	stored := map[string]any{"id": "search-1", "name": "Girls VR, newest", "page": "scenes", "query": "beach",
		"filters": json.RawMessage(validSavedSearchInput().Filters), "createdAt": "2026-11-18T12:00:00Z",
		"updatedAt": "2026-11-18T12:00:00Z"}
	host.reply = func(_ context.Context, call Call) (Reply, error) {
		return v7Answer(call, map[string]any{"item": stored}), nil
	}
	result, err := catalog.Invoke(context.Background(), subject, "user", savedSearchPut("search-1", validSavedSearchInput()))
	if err != nil {
		t.Fatal(err)
	}
	if result.SavedSearch == nil || result.SavedSearch.ID != "search-1" || result.SavedSearch.Page != "scenes" ||
		len(result.ClearGenerations) != len(CategoriesFor(ContractV7)) {
		t.Fatalf("put result: %#v", result)
	}
	sent := sentContract(t, host.sent()[0])
	search, _ := sent["savedSearch"].(map[string]any)
	if sent["operation"] != OpPutSavedSearch || sent["savedSearchId"] != "search-1" || sent["clearGeneration"] != 0.0 ||
		search["name"] != "Girls VR, newest" || search["page"] != "scenes" || search["query"] != "beach" {
		t.Fatalf("put payload: %#v", sent)
	}
	if CheckedCategory(savedSearchPut("x", validSavedSearchInput())) != CategorySavedSearches ||
		CheckedCategory(Request{Operation: OpDeleteSavedSearch}) != CategorySavedSearches ||
		CheckedCategory(Request{Operation: OpListSavedSearches}) != "" {
		t.Fatal("saved-search writes check the saved_searches generation; the list does not")
	}
	write := savedSearchPut("search-1", validSavedSearchInput())
	write.ClearGeneration = nil
	if Valid(write) {
		t.Fatal("a saved-search write without its generation is invalid")
	}
}

func TestSavedSearchInputIsBounded(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	cases := map[string]func(*SavedSearchInput){
		"blank name":         func(input *SavedSearchInput) { input.Name = "  " },
		"long name":          func(input *SavedSearchInput) { input.Name = long(MaximumNameLength + 1) },
		"unknown page":       func(input *SavedSearchInput) { input.Page = "studios" },
		"long query":         func(input *SavedSearchInput) { input.Query = long(MaximumSavedSearchQuery + 1) },
		"filters not object": func(input *SavedSearchInput) { input.Filters = json.RawMessage(`["a"]`) },
		"filters null":       func(input *SavedSearchInput) { input.Filters = json.RawMessage(`null`) },
		"bad key":            func(input *SavedSearchInput) { input.Filters = json.RawMessage(`{"1tags":"a"}`) },
		"number value":       func(input *SavedSearchInput) { input.Filters = json.RawMessage(`{"page":2}`) },
		"object value":       func(input *SavedSearchInput) { input.Filters = json.RawMessage(`{"a":{"b":"c"}}`) },
		"empty list item":    func(input *SavedSearchInput) { input.Filters = json.RawMessage(`{"a":[""]}`) },
		"long string value":  func(input *SavedSearchInput) { input.Filters = json.RawMessage(`{"a":"` + long(501) + `"}`) },
		"too many list items": func(input *SavedSearchInput) {
			input.Filters = json.RawMessage(`{"a":["` + strings.Repeat(`x","`, 200) + `x"]}`)
		},
		"too many keys": func(input *SavedSearchInput) {
			keys := []string{}
			for index := 0; index <= MaximumSavedSearchFilterKeys; index++ {
				keys = append(keys, `"k`+strings.Repeat("a", index)+`":"v"`)
			}
			input.Filters = json.RawMessage(`{` + strings.Join(keys, ",") + `}`)
		},
		"too large": func(input *SavedSearchInput) {
			values := []string{}
			for index := 0; index < 20; index++ {
				values = append(values, `"k`+strings.Repeat("a", index)+`":"`+long(450)+`"`)
			}
			input.Filters = json.RawMessage(`{` + strings.Join(values, ",") + `}`)
		},
	}
	if !Valid(savedSearchPut("search-1", validSavedSearchInput())) {
		t.Fatal("the valid input is valid")
	}
	empty := &SavedSearchInput{Name: "All performers", Page: "performers"}
	if !Valid(savedSearchPut("search-1", empty)) {
		t.Fatal("no query and no filters are valid")
	}
	for name, mutate := range cases {
		input := validSavedSearchInput()
		mutate(input)
		if Valid(savedSearchPut("search-1", input)) {
			t.Errorf("%s: accepted", name)
		}
	}
	if Valid(savedSearchPut("bad id!", validSavedSearchInput())) || Valid(savedSearchPut("search-1", nil)) ||
		Valid(Request{Operation: OpDeleteSavedSearch, SavedSearchID: "", ClearGeneration: new(int64)}) {
		t.Fatal("ids and a missing body are checked")
	}
}

func TestSavedSearchAnswersAreChecked(t *testing.T) {
	item := func(id string) map[string]any {
		return map[string]any{"id": id, "name": "n", "page": "performers", "query": "", "filters": map[string]any{},
			"createdAt": "2026-11-18T12:00:00Z", "updatedAt": "2026-11-18T12:00:00Z"}
	}
	cases := map[string]struct {
		items any
		ok    bool
	}{
		"valid":        {[]any{item("a"), item("b")}, true},
		"empty":        {[]any{}, true},
		"missing":      {nil, false},
		"bad page":     {[]any{map[string]any{"id": "a", "name": "n", "page": "x", "query": "", "filters": map[string]any{}, "createdAt": "2026-11-18T12:00:00Z", "updatedAt": "2026-11-18T12:00:00Z"}}, false},
		"no createdAt": {[]any{map[string]any{"id": "a", "name": "n", "page": "scenes", "query": "", "filters": map[string]any{}, "updatedAt": "2026-11-18T12:00:00Z"}}, false},
	}
	for name, example := range cases {
		catalog, host, _ := newMemoryCatalog(declarations["v1-v7"])
		host.reply = func(_ context.Context, call Call) (Reply, error) {
			return v7Answer(call, map[string]any{"items": example.items}), nil
		}
		result, err := catalog.Invoke(context.Background(), subject, "user", Request{Operation: OpListSavedSearches})
		if (err == nil) != example.ok {
			t.Errorf("%s: %v", name, err)
		}
		if example.ok && len(result.SavedSearches) != len(example.items.([]any)) {
			t.Errorf("%s: %#v", name, result.SavedSearches)
		}
	}
	// A put answer must be the stored record of the id that was put.
	catalog, host, _ := newMemoryCatalog(declarations["v1-v7"])
	host.reply = func(_ context.Context, call Call) (Reply, error) {
		return v7Answer(call, map[string]any{"item": item("other")}), nil
	}
	if _, err := catalog.Invoke(context.Background(), subject, "user", savedSearchPut("search-1", validSavedSearchInput())); err == nil {
		t.Fatal("a put answering another record was accepted")
	}
}

// A v7 answer carries all 11 categories; a v6 answer exactly the 10 it
// always had. Anything else is outside the contract.
func TestClearGenerationsFollowTheAnswersContract(t *testing.T) {
	for _, example := range []struct {
		declaration string
		answer      ClearGenerations
		ok          bool
	}{
		{"v1-v6", zeroGenerationsFor(ContractV6), true},
		{"v1-v6", zeroGenerationsFor(ContractV7), false},
		{"v1-v7", zeroGenerationsFor(ContractV7), true},
		{"v1-v7", zeroGenerationsFor(ContractV6), false},
	} {
		catalog, host, _ := newMemoryCatalog(declarations[example.declaration])
		host.reply = func(_ context.Context, call Call) (Reply, error) {
			var sent struct {
				Contract string `json:"contract"`
			}
			_ = json.Unmarshal(call.Payload, &sent)
			encoded, _ := json.Marshal(map[string]any{"contract": sent.Contract, "clearGenerations": example.answer})
			return Reply{OK: true, Payload: encoded}, nil
		}
		result, err := catalog.Invoke(context.Background(), subject, "user", Request{Operation: OpGetClearGenerations})
		if (err == nil) != example.ok {
			t.Fatalf("%s with %d categories: %v", example.declaration, len(example.answer), err)
		}
		if example.ok && (!result.ClearGenerations.Valid() || len(result.ClearGenerations) != len(example.answer)) {
			t.Fatalf("%s: %#v", example.declaration, result.ClearGenerations)
		}
	}
}

func TestBothFullMapsAreValidAndTheHeaderNamesOnlyTheirCategories(t *testing.T) {
	v6 := zeroGenerationsFor(ContractV6)
	v7 := zeroGenerationsFor(ContractV7)
	v7[CategorySavedSearches] = 3
	if !v6.Valid() || !v7.Valid() {
		t.Fatal("both contracts' full maps are valid")
	}
	if strings.Contains(v6.Header(), CategorySavedSearches) || !strings.HasSuffix(v7.Header(), ", saved_searches=3") {
		t.Fatalf("headers:\n v6 %s\n v7 %s", v6.Header(), v7.Header())
	}
	partial := zeroGenerationsFor(ContractV7)
	delete(partial, CategoryHistory)
	if partial.Valid() {
		t.Fatal("a map missing a category is not valid")
	}
}

func TestSavedSearchesCapabilityNeedsHomeRailsV7(t *testing.T) {
	for declaration, want := range map[string]bool{"v1-v6": false, "v7": true, "v1-v7": true} {
		catalog, _, _ := newMemoryCatalog(declarations[declaration])
		if got := catalog.Capabilities(context.Background()).SavedSearches; got != want {
			t.Errorf("%s: saved searches %v, want %v", declaration, got, want)
		}
	}
}

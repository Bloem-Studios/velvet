import Foundation
import Testing

// The home feed is composed on the client. api/fixtures/home-feed-cases.json holds the
// cases Web checks its rules against; these models are the schema an app decodes it with before
// running its own implementation of the rules over each case's input.
private struct HomeFeedCases: Decodable {
    struct Constants: Decodable {
        struct BySize: Decodable { let small: Int; let medium: Int; let large: Int }
        struct Weights: Decodable { let tag: Double; let performer: Double; let studio: Double }
        let discoverySeed: String
        let feedPageSize: Int
        let feedHeadroom: Int
        let historyWindow: Int
        let continueWatchingHistoryWindow: Int
        let recommendationLimit: Int
        let performerLimit: Int
        let performerPicksPerPerformer: Int
        let performerPickPerformers: Int
        let sectionSize: BySize
        let performerRailSize: BySize
        let homepageWeights: Weights
        let exposureTtlMs: Int64
        let exposureMaxEntries: Int
        let playbackCompletedFraction: Double
    }
    struct Rule: Decodable { let id: String; let rule: String }
    struct SeededOrder: Decodable {
        struct Case: Decodable { let seed: String; let ids: [String]; let expected: [String] }
        let description: String
        let cases: [Case]
    }
    struct PlaybackCompleted: Decodable {
        struct Case: Decodable { let positionSeconds: Double; let durationSeconds: Double; let completed: Bool }
        let description: String
        let cases: [Case]
    }
    struct Entity: Decodable { let id: String; let name: String }
    struct Scene: Decodable {
        let id: String
        let title: String
        let libraryId: String
        let createdAt: String
        let studios: [Entity]
        let performers: [Entity]
        let tags: [Entity]
        let rating: Double?
        let sources: [String]?
    }
    struct History: Decodable {
        let id: String
        let title: String
        let viewedAt: Int64
        let studio: Entity?
        let performers: [Entity]
        let tags: [Entity]
        let activeWatchSeconds: Double?
        let totalDuration: Double?
        let rewatched: Bool
    }
    struct Settings: Decodable {
        struct Excluded: Decodable { let scenes: [Entity]; let studios: [Entity]; let performers: [Entity]; let tags: [Entity] }
        let recommendationMode: String
        let sessionMode: String
        let contentCategory: String
        let vrFilter: String
        let watchedSceneVisibility: String
        let thumbnailSize: String
        let excludedEntities: Excluded
    }
    struct DirectoryPerformer: Decodable { let id: String; let name: String; let sceneCount: Int }
    struct Favorites: Decodable { let performers: [Entity]; let scenes: [String]; let studios: [String]; let tags: [String] }
    struct Feedback: Decodable { let action: String; let kind: String; let id: String; let libraryId: String }
    struct Exposure: Decodable { let libraryId: String; let sceneId: String; let seenAt: Int64 }
    struct Progress: Decodable {
        let sceneId: String
        let positionSeconds: Double
        let durationSeconds: Double
        let completed: Bool
        /// Fractional epoch seconds.
        let updatedAt: Double
    }
    struct Input: Decodable {
        let now: Int64
        let libraryId: String
        let settings: Settings
        let catalog: [Scene]
        let candidates: [Scene]
        let extra: [Scene]
        let history: [History]
        let directory: [DirectoryPerformer]
        let favorites: Favorites
        let feedback: [Feedback]
        let exposure: [Exposure]
        let delivered: [String]
        let continueWatching: [Progress]
    }
    struct Reason: Decodable {
        let type: String
        let because: String?
        let studioName: String?
        let performerName: String?
    }
    struct FeedItem: Decodable { let id: String; let reason: Reason; let section: String? }
    struct Performer: Decodable { let id: String; let reason: String? }
    struct Featured: Decodable { let id: String; let name: String; let heading: String }
    struct Expected: Decodable {
        let pool: [String]
        let recentPool: [String]
        let personalHistory: [String]
        let recommendations: [String]
        let performers: [Performer]
        let featuredPerformer: Featured?
        let performerRail: [String]
        let feed: [FeedItem]
        let continueWatching: [String]
        let continueWatchingVisible: Bool
    }
    struct Case: Decodable { let name: String; let rules: [String]; let summary: String; let input: Input; let expected: Expected }
    let description: String
    let version: String
    let constants: Constants
    let rules: [Rule]
    let seededOrder: SeededOrder
    let playbackCompleted: PlaybackCompleted
    let cases: [Case]
}

/// The object keys each part of the fixture may have: decoding alone would ignore extra keys.
private func expectKeys(_ value: Any?, _ keys: Set<String>, _ path: String) throws {
    let object = try #require(value as? [String: Any], "\(path) is an object")
    #expect(Set(object.keys) == keys, "\(path) keys")
}

private func expectEach(_ value: Any?, _ keys: Set<String>, _ path: String) throws {
    let items = try #require(value as? [Any], "\(path) is an array")
    for item in items { try expectKeys(item, keys, path) }
}

private func fnv1a(_ value: String) -> UInt32 {
    var hash: UInt32 = 2_166_136_261
    for unit in value.utf16 { hash = (hash ^ UInt32(unit)) &* 16_777_619 }
    return hash
}

@Test func homeFeedCasesDecodeWithTheSharedSchema() throws {
    let url = try #require(Bundle.module.url(forResource: "home-feed-cases", withExtension: "json"))
    let data = try Data(contentsOf: url)
    let fixture = try JSONDecoder().decode(HomeFeedCases.self, from: data)
    #expect(fixture.version == "2")
    #expect(fixture.constants.discoverySeed == "home-v1")
    #expect(fixture.constants.sectionSize.medium == 12)

    // Exact keys everywhere: decoding alone would ignore keys an app does not know.
    let raw = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
    try expectKeys(raw, ["description", "version", "constants", "rules", "seededOrder", "playbackCompleted", "cases"], "fixture")
    let constants = try #require(raw["constants"] as? [String: Any])
    try expectKeys(constants, ["discoverySeed", "feedPageSize", "feedHeadroom", "historyWindow", "continueWatchingHistoryWindow", "recommendationLimit", "performerLimit", "performerPicksPerPerformer", "performerPickPerformers", "sectionSize", "performerRailSize", "homepageWeights", "exposureTtlMs", "exposureMaxEntries", "playbackCompletedFraction"], "constants")
    for size in ["sectionSize", "performerRailSize"] { try expectKeys(constants[size], ["small", "medium", "large"], "constants \(size)") }
    try expectKeys(constants["homepageWeights"], ["tag", "performer", "studio"], "constants homepageWeights")
    try expectEach(raw["rules"], ["id", "rule"], "rules")
    let seeded = try #require(raw["seededOrder"] as? [String: Any])
    try expectKeys(seeded, ["description", "cases"], "seededOrder")
    try expectEach(seeded["cases"], ["seed", "ids", "expected"], "seededOrder cases")
    let completedCases = try #require(raw["playbackCompleted"] as? [String: Any])
    try expectKeys(completedCases, ["description", "cases"], "playbackCompleted")
    try expectEach(completedCases["cases"], ["positionSeconds", "durationSeconds", "completed"], "playbackCompleted cases")
    let entityKeys: Set<String> = ["id", "name"]
    let sceneKeys: Set<String> = ["id", "title", "libraryId", "createdAt", "studios", "performers", "tags", "rating", "sources"]
    let historyKeys: Set<String> = ["id", "title", "viewedAt", "studio", "performers", "tags", "activeWatchSeconds", "totalDuration", "rewatched"]
    let reasonKeys: [String: Set<String>] = [
        "new_release": ["type"], "discovery": ["type"], "recommendation": ["type", "because"],
        "studio_new": ["type", "studioName"], "followed_studio": ["type", "studioName"], "performer_pick": ["type", "performerName"],
    ]
    for item in try #require(raw["cases"] as? [[String: Any]]) {
        let name = item["name"] as? String ?? "?"
        try expectKeys(item, ["name", "rules", "summary", "input", "expected"], name)
        let input = try #require(item["input"] as? [String: Any])
        try expectKeys(input, ["now", "libraryId", "settings", "catalog", "candidates", "extra", "history", "directory", "favorites", "feedback", "exposure", "delivered", "continueWatching"], "\(name) input")
        let settings = try #require(input["settings"] as? [String: Any])
        try expectKeys(settings, ["recommendationMode", "sessionMode", "contentCategory", "vrFilter", "watchedSceneVisibility", "thumbnailSize", "excludedEntities"], "\(name) settings")
        let excluded = try #require(settings["excludedEntities"] as? [String: Any])
        try expectKeys(excluded, ["scenes", "studios", "performers", "tags"], "\(name) excludedEntities")
        for kind in ["scenes", "studios", "performers", "tags"] { try expectEach(excluded[kind], entityKeys, "\(name) excluded \(kind)") }
        for source in ["catalog", "candidates", "extra"] {
            for scene in try #require(input[source] as? [[String: Any]]) {
                try expectKeys(scene, sceneKeys, "\(name) \(source)")
                for list in ["studios", "performers", "tags"] { try expectEach(scene[list], entityKeys, "\(name) \(source) \(list)") }
            }
        }
        for entry in try #require(input["history"] as? [[String: Any]]) {
            try expectKeys(entry, historyKeys, "\(name) history")
            if !(entry["studio"] is NSNull) { try expectKeys(entry["studio"], entityKeys, "\(name) history studio") }
            for list in ["performers", "tags"] { try expectEach(entry[list], entityKeys, "\(name) history \(list)") }
        }
        try expectEach(input["directory"], ["id", "name", "sceneCount"], "\(name) directory")
        let favorites = try #require(input["favorites"] as? [String: Any])
        try expectKeys(favorites, ["performers", "scenes", "studios", "tags"], "\(name) favorites")
        try expectEach(favorites["performers"], entityKeys, "\(name) favorite performers")
        try expectEach(input["feedback"], ["action", "kind", "id", "libraryId"], "\(name) feedback")
        try expectEach(input["exposure"], ["libraryId", "sceneId", "seenAt"], "\(name) exposure")
        try expectEach(input["continueWatching"], ["sceneId", "positionSeconds", "durationSeconds", "completed", "updatedAt"], "\(name) continueWatching")
        let expected = try #require(item["expected"] as? [String: Any])
        try expectKeys(expected, ["pool", "recentPool", "personalHistory", "recommendations", "performers", "featuredPerformer", "performerRail", "feed", "continueWatching", "continueWatchingVisible"], "\(name) expected")
        try expectEach(expected["performers"], ["id", "reason"], "\(name) performers")
        if !(expected["featuredPerformer"] is NSNull) { try expectKeys(expected["featuredPerformer"], ["id", "name", "heading"], "\(name) featuredPerformer") }
        for card in try #require(expected["feed"] as? [[String: Any]]) {
            try expectKeys(card, ["id", "reason", "section"], "\(name) feed")
            let reason = try #require(card["reason"] as? [String: Any])
            let keys = try #require(reasonKeys[reason["type"] as? String ?? ""], "\(name): reason type")
            try expectKeys(reason, keys, "\(name) reason")
        }
    }

    let ruleIds = Set(fixture.rules.map(\.id))
    #expect(ruleIds.count == fixture.rules.count)
    #expect(Set(fixture.cases.map(\.name)).count == fixture.cases.count)
    #expect(Set(fixture.cases.flatMap(\.rules)) == ruleIds, "every rule has a case and every case names listed rules")

    let modes: Set<String> = ["off", "local", "account"]
    let sessionModes: Set<String> = ["ghost", "local", "forever"]
    let categories: Set<String> = ["all", "straight", "gay", "trans"]
    let vrFilters: Set<String> = ["all", "vr-only", "no-vr"]
    let sizes: Set<String> = ["small", "medium", "large"]
    let sources: Set<String> = ["recent", "related", "favorites", "exploration"]
    let feedbackActions: Set<String> = ["dismiss", "less", "more"]
    let feedbackKinds: Set<String> = ["scene", "performer", "studio", "tag"]
    for item in fixture.cases {
        let input = item.input
        #expect(modes.contains(input.settings.recommendationMode), "\(item.name)")
        #expect(sessionModes.contains(input.settings.sessionMode), "\(item.name)")
        #expect(categories.contains(input.settings.contentCategory), "\(item.name)")
        #expect(vrFilters.contains(input.settings.vrFilter), "\(item.name)")
        #expect(sizes.contains(input.settings.thumbnailSize), "\(item.name)")
        #expect(["show", "hide"].contains(input.settings.watchedSceneVisibility), "\(item.name)")
        for scene in input.catalog + input.candidates + input.extra {
            #expect(Set(scene.sources ?? []).isSubset(of: sources), "\(item.name): \(scene.id) sources")
        }
        for row in input.feedback {
            #expect(feedbackActions.contains(row.action), "\(item.name): feedback action")
            #expect(feedbackKinds.contains(row.kind), "\(item.name): feedback kind")
            // dismiss and more name a scene; less names a performer, studio or tag.
            #expect((row.action == "less") == (row.kind != "scene"), "\(item.name): feedback \(row.action) \(row.kind)")
        }
        let scenes = Set((input.catalog + input.candidates + input.extra).map(\.id) + input.history.map(\.id))
        let expected = item.expected
        for id in expected.pool + expected.recentPool + expected.recommendations + expected.performerRail + expected.feed.map(\.id) + expected.continueWatching {
            #expect(scenes.contains(id), "\(item.name): \(id) is an input scene")
        }
        #expect(Set(expected.personalHistory).isSubset(of: input.history.map(\.id)), "\(item.name)")
        #expect(Set(expected.performers.map(\.id)).isSubset(of: input.directory.map(\.id)), "\(item.name)")
        if let featured = expected.featuredPerformer {
            #expect(input.settings.recommendationMode != "off", "\(item.name): nobody is featured when off")
            if input.favorites.performers.contains(where: { $0.id == featured.id }) {
                #expect(featured.heading == "Because you liked \(featured.name)", "\(item.name)")
            } else {
                let watched = input.history.filter { expected.personalHistory.contains($0.id) }.flatMap(\.performers).map(\.id)
                #expect(watched.contains(featured.id), "\(item.name): a featured performer was watched")
                #expect(featured.heading == "Because you watch \(featured.name)", "\(item.name)")
            }
        } else {
            #expect(expected.performerRail.isEmpty, "\(item.name): no rail without a featured performer")
        }
        #expect(Set(expected.feed.map(\.id)).count == expected.feed.count, "\(item.name): feed IDs are unique")
        #expect(expected.feed.isEmpty || expected.feed[0].section != nil, "\(item.name): the first card has a heading")
    }

    // Discovery order: FNV-1a over the UTF-16 code units of seed + id, ascending, then by id.
    for item in fixture.seededOrder.cases {
        let ordered = item.ids.sorted {
            let (left, right) = (fnv1a(item.seed + $0), fnv1a(item.seed + $1))
            // Equal hashes: UTF-16 code unit order (Swift's String < compares Unicode scalars).
            return left != right ? left < right : Array($0.utf16).lexicographicallyPrecedes(Array($1.utf16))
        }
        #expect(ordered == item.expected)
    }
    for item in fixture.playbackCompleted.cases {
        let completed = item.durationSeconds > 0 && item.positionSeconds >= item.durationSeconds * fixture.constants.playbackCompletedFraction
        #expect(completed == item.completed)
    }
}

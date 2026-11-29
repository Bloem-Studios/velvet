package app.velvet.sdk

import com.fasterxml.jackson.databind.DeserializationFeature
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

// The home feed is composed on the client. api/fixtures/home-feed-cases.json holds the
// cases Web checks its rules against; these models are the schema an app decodes it with before
// running its own implementation of the rules over each case's input.
data class HomeFeedCases(
    val description: String,
    val version: String,
    val constants: Constants,
    val rules: List<Rule>,
    val seededOrder: SeededOrder,
    val playbackCompleted: PlaybackCompleted,
    val cases: List<Case>,
) {
    data class BySize(val small: Int, val medium: Int, val large: Int)
    data class Weights(val tag: Double, val performer: Double, val studio: Double)
    data class Constants(
        val discoverySeed: String,
        val feedPageSize: Int,
        val feedHeadroom: Int,
        val historyWindow: Int,
        val continueWatchingHistoryWindow: Int,
        val recommendationLimit: Int,
        val performerLimit: Int,
        val performerPicksPerPerformer: Int,
        val performerPickPerformers: Int,
        val sectionSize: BySize,
        val performerRailSize: BySize,
        val homepageWeights: Weights,
        val exposureTtlMs: Long,
        val exposureMaxEntries: Int,
        val playbackCompletedFraction: Double,
    )
    data class Rule(val id: String, val rule: String)
    data class SeededOrderCase(val seed: String, val ids: List<String>, val expected: List<String>)
    data class SeededOrder(val description: String, val cases: List<SeededOrderCase>)
    data class PlaybackCompletedCase(val positionSeconds: Double, val durationSeconds: Double, val completed: Boolean)
    data class PlaybackCompleted(val description: String, val cases: List<PlaybackCompletedCase>)
    data class Entity(val id: String, val name: String)
    data class Scene(
        val id: String,
        val title: String,
        val libraryId: String,
        val createdAt: String,
        val studios: List<Entity>,
        val performers: List<Entity>,
        val tags: List<Entity>,
        val rating: Double?,
        val sources: List<String>?,
    )
    data class History(
        val id: String,
        val title: String,
        val viewedAt: Long,
        val studio: Entity?,
        val performers: List<Entity>,
        val tags: List<Entity>,
        val activeWatchSeconds: Double?,
        val totalDuration: Double?,
        val rewatched: Boolean,
    )
    data class Excluded(val scenes: List<Entity>, val studios: List<Entity>, val performers: List<Entity>, val tags: List<Entity>)
    data class Settings(
        val recommendationMode: String,
        val sessionMode: String,
        val contentCategory: String,
        val vrFilter: String,
        val watchedSceneVisibility: String,
        val thumbnailSize: String,
        val excludedEntities: Excluded,
    )
    data class DirectoryPerformer(val id: String, val name: String, val sceneCount: Int)
    data class Favorites(val performers: List<Entity>, val scenes: List<String>, val studios: List<String>, val tags: List<String>)
    data class Feedback(val action: String, val kind: String, val id: String, val libraryId: String)
    data class Exposure(val libraryId: String, val sceneId: String, val seenAt: Long)
    /** updatedAt is fractional epoch seconds. */
    data class Progress(val sceneId: String, val positionSeconds: Double, val durationSeconds: Double, val completed: Boolean, val updatedAt: Double)
    data class Input(
        val now: Long,
        val libraryId: String,
        val settings: Settings,
        val catalog: List<Scene>,
        val candidates: List<Scene>,
        val extra: List<Scene>,
        val history: List<History>,
        val directory: List<DirectoryPerformer>,
        val favorites: Favorites,
        val feedback: List<Feedback>,
        val exposure: List<Exposure>,
        val delivered: List<String>,
        val continueWatching: List<Progress>,
    )
    data class Reason(val type: String, val because: String? = null, val studioName: String? = null, val performerName: String? = null)
    data class FeedItem(val id: String, val reason: Reason, val section: String?)
    data class Performer(val id: String, val reason: String?)
    data class Featured(val id: String, val name: String, val heading: String)
    data class Expected(
        val pool: List<String>,
        val recentPool: List<String>,
        val personalHistory: List<String>,
        val recommendations: List<String>,
        val performers: List<Performer>,
        val featuredPerformer: Featured?,
        val performerRail: List<String>,
        val feed: List<FeedItem>,
        val continueWatching: List<String>,
        val continueWatchingVisible: Boolean,
    )
    data class Case(val name: String, val rules: List<String>, val summary: String, val input: Input, val expected: Expected)
}

private fun fnv1a(value: String): UInt {
    var hash = 2_166_136_261u
    for (unit in value) hash = (hash xor unit.code.toUInt()) * 16_777_619u
    return hash
}

class HomeFeedFixtureTest : StringSpec({
    "home feed cases decode with the shared schema" {
        val mapper = ObjectMapper()
            .registerKotlinModule()
            .configure(DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES, true)
            .configure(DeserializationFeature.FAIL_ON_NULL_FOR_PRIMITIVES, true)
        val resource = requireNotNull(javaClass.getResource("/home-feed-cases.json"))
        val fixture = mapper.readValue(resource, HomeFeedCases::class.java)
        fixture.version shouldBe "2"
        fixture.constants.discoverySeed shouldBe "home-v1"
        fixture.constants.sectionSize.medium shouldBe 12

        val ruleIds = fixture.rules.map { it.id }.toSet()
        ruleIds.size shouldBe fixture.rules.size
        fixture.cases.map { it.name }.toSet().size shouldBe fixture.cases.size
        fixture.cases.flatMap { it.rules }.toSet() shouldBe ruleIds

        val reasonDetail = mapOf<String, (HomeFeedCases.Reason) -> String?>(
            "new_release" to { _ -> "" },
            "discovery" to { _ -> "" },
            "recommendation" to { it.because },
            "studio_new" to { it.studioName },
            "followed_studio" to { it.studioName },
            "performer_pick" to { it.performerName },
        )
        val sources = setOf("recent", "related", "favorites", "exploration")
        for (case in fixture.cases) {
            val input = case.input
            (input.settings.recommendationMode in setOf("off", "local", "account")) shouldBe true
            (input.settings.sessionMode in setOf("ghost", "local", "forever")) shouldBe true
            (input.catalog + input.candidates + input.extra).flatMap { it.sources ?: emptyList() }
                .filterNot { it in sources } shouldBe emptyList<String>()
            for (row in input.feedback) {
                (row.action in setOf("dismiss", "less", "more")) shouldBe true
                (row.kind in setOf("scene", "performer", "studio", "tag")) shouldBe true
                // dismiss and more name a scene; less names a performer, studio or tag.
                (row.action == "less") shouldBe (row.kind != "scene")
            }
            (input.settings.contentCategory in setOf("all", "straight", "gay", "trans")) shouldBe true
            (input.settings.vrFilter in setOf("all", "vr-only", "no-vr")) shouldBe true
            (input.settings.thumbnailSize in setOf("small", "medium", "large")) shouldBe true
            (input.settings.watchedSceneVisibility in setOf("show", "hide")) shouldBe true
            val scenes = (input.catalog + input.candidates + input.extra).map { it.id }.toSet() + input.history.map { it.id }
            val expected = case.expected
            val sceneIds = expected.pool + expected.recentPool + expected.recommendations + expected.performerRail +
                expected.feed.map { it.id } + expected.continueWatching
            sceneIds.filterNot { it in scenes } shouldBe emptyList<String>()
            expected.personalHistory.filterNot { id -> input.history.any { it.id == id } } shouldBe emptyList<String>()
            expected.performers.filterNot { p -> input.directory.any { it.id == p.id } } shouldBe emptyList<HomeFeedCases.Performer>()
            val featured = expected.featuredPerformer
            if (featured == null) {
                expected.performerRail shouldBe emptyList<String>()
            } else {
                (input.settings.recommendationMode != "off") shouldBe true
                if (input.favorites.performers.any { it.id == featured.id }) {
                    featured.heading shouldBe "Because you liked ${featured.name}"
                } else {
                    val watched = input.history.filter { it.id in expected.personalHistory }
                        .flatMap { it.performers }.map { it.id }
                    (featured.id in watched) shouldBe true
                    featured.heading shouldBe "Because you watch ${featured.name}"
                }
            }
            (expected.feed.isEmpty() || expected.feed[0].section != null) shouldBe true
            expected.feed.map { it.id }.toSet().size shouldBe expected.feed.size
            for (card in expected.feed) {
                val detail = requireNotNull(reasonDetail[card.reason.type]) { "${case.name}: reason ${card.reason.type}" }
                (detail(card.reason) != null) shouldBe true
            }
        }

        // Discovery order: FNV-1a over the UTF-16 code units of seed + id, ascending, then by id in
        // UTF-16 code unit order (Kotlin's String comparison).
        for (case in fixture.seededOrder.cases) {
            case.ids.sortedWith(compareBy<String> { fnv1a(case.seed + it) }.thenBy { it }) shouldBe case.expected
        }
        for (case in fixture.playbackCompleted.cases) {
            val completed = case.durationSeconds > 0 &&
                case.positionSeconds >= case.durationSeconds * fixture.constants.playbackCompletedFraction
            completed shouldBe case.completed
        }
    }
})

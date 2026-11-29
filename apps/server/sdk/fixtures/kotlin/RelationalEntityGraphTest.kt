package app.velvet.sdk

import app.velvet.sdk.models.CatalogEntityGraph
import com.fasterxml.jackson.databind.DeserializationFeature
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.shouldThrow
import io.kotlintest.specs.StringSpec

class RelationalEntityGraphTest : StringSpec({
    "relational entity graphs decode nullable, partial, and deep navigation" {
        val mapper = ObjectMapper().registerKotlinModule().registerModule(JavaTimeModule())
            .enable(DeserializationFeature.FAIL_ON_MISSING_CREATOR_PROPERTIES)
        val libraryID = "00000000-0000-4000-8000-000000000100"
        fun identifier(depth: Int) = "00000000-0000-4000-8000-" + (101 + depth).toString().padStart(12, 48.toChar())
        fun entity(depth: Int) = mapOf(
            "id" to identifier(depth), "libraryId" to libraryID, "kind" to "tag",
            "name" to "Nested tag $depth", "description" to "",
            "sceneCount" to 1, "artworkState" to "missing", "artworkUrl" to "",
            "parentId" to if (depth == 0) null else identifier(depth - 1),
            "createdAt" to "2026-08-10T00:00:00Z", "updatedAt" to "2026-08-10T00:00:00Z",
        )
        val payload = (0 until 32).map { depth ->
            mapOf(
                "entity" to entity(depth),
                "parent" to if (depth == 0) null else entity(depth - 1),
                "children" to if (depth == 31) emptyList<Any>() else listOf(entity(depth + 1)),
                "scenes" to listOf(mapOf("id" to "00000000-0000-4000-8000-000000000200", "title" to "Related")),
                "markers" to emptyList<Any>(), "childCount" to if (depth == 31) 0 else 1,
                "sceneCount" to 1, "markerCount" to 0,
                "externalAliasCount" to 0, "metadataClaimCount" to 0,
                "externalAliases" to emptyList<Any>(), "metadataClaims" to emptyList<Any>(),
            )
        }
        val graphs = mapper.readValue(mapper.writeValueAsBytes(payload), Array<CatalogEntityGraph>::class.java)
        graphs.size shouldBe 32
        graphs.first().parent shouldBe null
        graphs.last().children.isEmpty() shouldBe true
        graphs[17].parent?.id.toString() shouldBe identifier(16)

        val partial = payload.first().toMutableMap().also { it.remove("markerCount") }
        shouldThrow<Exception> {
            mapper.readValue(mapper.writeValueAsBytes(partial), CatalogEntityGraph::class.java)
        }
    }
})

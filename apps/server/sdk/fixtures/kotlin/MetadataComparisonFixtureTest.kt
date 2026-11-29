package app.velvet.sdk

import app.velvet.sdk.models.MetadataClaimStatus
import app.velvet.sdk.models.MetadataComparison
import com.fasterxml.jackson.databind.DeserializationFeature
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

class MetadataComparisonFixtureTest : StringSpec({
    "metadata comparison decodes claims with their status, nullable resolution, and override history" {
        val mapper = ObjectMapper().registerKotlinModule().registerModule(JavaTimeModule())
            .enable(DeserializationFeature.FAIL_ON_MISSING_CREATOR_PROPERTIES)
        val fixture = requireNotNull(javaClass.getResource("/metadata-comparison.json"))
        val comparison = mapper.readValue(fixture, MetadataComparison::class.java)
        comparison.claims.size shouldBe 2
        comparison.claims[0].status shouldBe MetadataClaimStatus.eligible
        comparison.claims[0].expiredAt shouldBe null
        comparison.claims[1].status shouldBe MetadataClaimStatus.expired
        comparison.claims[1].expiredAt.toString() shouldBe "2026-07-15T09:30:01Z"
        comparison.resolution?.reason shouldBe "only provider claim"
        comparison.overrideHistory.size shouldBe 1

        val empty = mapper.readValue(
            """{"claims":[],"resolution":null,"overrideHistory":[]}""",
            MetadataComparison::class.java,
        )
        empty.resolution shouldBe null
    }
})

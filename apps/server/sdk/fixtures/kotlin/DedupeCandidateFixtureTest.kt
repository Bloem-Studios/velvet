package app.velvet.sdk

import app.velvet.sdk.models.DedupeCandidate
import com.fasterxml.jackson.databind.DeserializationFeature
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

class DedupeCandidateFixtureTest : StringSpec({
    "dedupe candidate decodes layered evidence and persisted review" {
        val mapper = ObjectMapper().registerKotlinModule().registerModule(JavaTimeModule())
            .enable(DeserializationFeature.FAIL_ON_MISSING_CREATOR_PROPERTIES)
        val fixture = requireNotNull(javaClass.getResource("/dedupe-candidate.json"))
        val candidate = mapper.readValue(fixture, DedupeCandidate::class.java)
        candidate.evidenceRevision shouldBe 2L
        candidate.reviewedRevision shouldBe 2L
        candidate.evidence.size shouldBe 2
    }
})

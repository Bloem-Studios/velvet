package app.velvet.sdk

import app.velvet.sdk.models.OperationalJob
import com.fasterxml.jackson.databind.DeserializationFeature
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

class OperationalJobFixtureTest : StringSpec({
    "operational job decodes shared terminal result" {
        val mapper = ObjectMapper().registerKotlinModule().registerModule(JavaTimeModule())
            .enable(DeserializationFeature.FAIL_ON_MISSING_CREATOR_PROPERTIES)
        val fixture = requireNotNull(javaClass.getResource("/operational-job.json"))
        val job = mapper.readValue(fixture, OperationalJob::class.java)
        job.status.toString() shouldBe "succeeded"
        job.progress.current shouldBe 2L
        job.subtasks.size shouldBe 1
    }
})

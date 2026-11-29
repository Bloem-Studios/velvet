package app.velvet.sdk

import app.velvet.sdk.models.AssistedPreview
import com.fasterxml.jackson.databind.DeserializationFeature
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

class AssistedPreviewFixtureTest : StringSpec({
    "assisted preview decodes versioned evidence and safe consequences" {
        val mapper = ObjectMapper().registerKotlinModule().registerModule(JavaTimeModule())
            .enable(DeserializationFeature.FAIL_ON_MISSING_CREATOR_PROPERTIES)
        val fixture = requireNotNull(javaClass.getResource("/assisted-preview.json"))
        val preview = mapper.readValue(fixture, AssistedPreview::class.java)
        preview.type.toString() shouldBe "filename"
        preview.parserVersion shouldBe "1.0.0"
        preview.proposals.size shouldBe 1
        preview.consequences.physicalChanges shouldBe 0L
        preview.consequences.outboundSubmissions shouldBe 0L
    }
})

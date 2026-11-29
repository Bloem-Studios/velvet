package app.velvet.sdk

import app.velvet.sdk.models.ReleaseFollowing
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

class ReleaseFollowingFixtureTest : StringSpec({
    "release choices retain independent states keyed by external identity" {
        val mapper = ObjectMapper().registerKotlinModule()
        val decoded = mapper.readValue(
            """{"follows":[],"items":[],"choices":{"release-one":"wanted","release-two":"ignored"}}""",
            ReleaseFollowing::class.java,
        )
        val encoded = mapper.readTree(mapper.writeValueAsString(decoded))
        encoded["choices"]["release-one"].asText() shouldBe "wanted"
        encoded["choices"]["release-two"].asText() shouldBe "ignored"
    }
})

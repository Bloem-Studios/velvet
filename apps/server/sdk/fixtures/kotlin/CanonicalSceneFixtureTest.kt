package app.velvet.sdk

import app.velvet.sdk.models.CanonicalScene
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

class CanonicalSceneFixtureTest : StringSpec({
    "canonical scene fixture decodes" {
        val input = checkNotNull(javaClass.classLoader.getResourceAsStream("canonical-scene.json"))
        val mapper = ObjectMapper().registerKotlinModule().registerModule(JavaTimeModule())
        val scene = mapper.readValue(input, CanonicalScene::class.java)

        scene.title shouldBe "Canonical Fixture Scene"
        scene.editions.first().presentations.first().projection shouldBe "equirectangular_180"
        scene.editions.first().presentations.first().renditions.first().availability.first().available shouldBe true
    }
})

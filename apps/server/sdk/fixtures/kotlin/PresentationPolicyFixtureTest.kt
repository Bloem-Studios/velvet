package app.velvet.sdk

import app.velvet.sdk.models.PresentationPolicyFixture
import app.velvet.sdk.models.PresentationPolicyCase
import com.fasterxml.jackson.databind.DeserializationFeature
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.module.kotlin.registerKotlinModule
import io.kotlintest.shouldBe
import io.kotlintest.shouldThrow
import io.kotlintest.specs.StringSpec
import java.time.Instant
import java.util.Date

class PresentationPolicyFixtureTest : StringSpec({
    "presentation policy cases decode across Android, TV, and XR clients" {
        val mapper = ObjectMapper()
            .registerKotlinModule()
            .configure(DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES, true)
        val fixture = requireNotNull(javaClass.getResource("/presentation-policy-cases.json"))
        val policy = mapper.readValue(fixture, PresentationPolicyFixture::class.java)
        val ids = policy.cases.map { it.policy.id }

        ids shouldBe listOf(
            "web-french-custom-copy",
            "mobile-locale-fallback",
            "tv-sfw-presentation",
            "xr-controller-accessibility",
            "isolated-demo-catalog",
            "xr-gaze-language-order",
        )
        policy.cases.all { it.policy.accessibility.screenReaderLabel.isNotBlank() } shouldBe true

        val webFixture = policy.cases.first { it.policy.id == "web-french-custom-copy" }
        val web = webFixture.policy
        val expected = webFixture.expected
        web.validateForPresentation()
        web.locale.resolvedLocale() shouldBe expected.resolvedLocale
        web.locale.message("library.title") shouldBe expected.customMessage
        web.locale.message("unknown.fallback") shouldBe expected.fallbackMessage
        web.locale.message("missing.key") shouldBe expected.missingMessage
        web.locale.formatNumber(1234.5).contains(expected.numberDecimalSeparator) shouldBe true
        val formattedDate = web.locale.formatDate(Date.from(Instant.parse("2026-08-11T00:00:00Z")))
        formattedDate.contains(expected.dateYear) shouldBe true
        formattedDate.lowercase().contains(expected.dateMonthToken.lowercase()) shouldBe true
        formattedDate.contains(expected.dateDay) shouldBe true
        policy.cases.all { it.policy.locale.resolvedLocale() == it.expected.resolvedLocale } shouldBe true

        mapOf(
            "web-french-custom-copy" to "pointer",
            "mobile-locale-fallback" to "touch",
            "tv-sfw-presentation" to "remote",
            "xr-controller-accessibility" to "controller",
            "xr-gaze-language-order" to "gaze",
        ).forEach { (id, inputMode) ->
            val item = policy.cases.first { it.policy.id == id }.policy
            val attributes = item.nativePresentationAttributes()
            attributes.inputMode shouldBe inputMode
            attributes.accessibilityLabel shouldBe item.accessibility.screenReaderLabel
            attributes.textScale shouldBe item.accessibility.textScale.toDouble()
            attributes.reducedMotion shouldBe item.accessibility.reducedMotion
        }

        val tv = policy.cases.first { it.policy.id == "tv-sfw-presentation" }.policy.contentPresentation()
        tv.imageTreatment shouldBe "placeholder"
        tv.labels["scene"] shouldBe "Feature"
        tv.hiddenFields.contains("performers") shouldBe true

        val demo = policy.cases.first { it.policy.id == "isolated-demo-catalog" }.policy
        shouldThrow<PresentationPolicyException> {
            demo.copy(environment = PresentationPolicyCase.Environment.production)
                .validateForPresentation()
        }
    }
})

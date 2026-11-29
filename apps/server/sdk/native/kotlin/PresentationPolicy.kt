package app.velvet.sdk

import app.velvet.sdk.models.LocalePresentationPolicy
import app.velvet.sdk.models.PresentationPolicyCase
import java.text.DateFormat
import java.text.NumberFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone

class PresentationPolicyException(message: String) : IllegalArgumentException(message)

data class NativePresentationAttributes(
    val textScale: Double,
    val reducedMotion: Boolean,
    val contrast: String,
    val focus: String,
    val accessibilityLabel: String,
    val inputMode: String,
)

data class ContentPresentation(
    val imageTreatment: String,
    val labels: Map<String, String>,
    val visibleFields: Set<String>,
    val hiddenFields: Set<String>,
)

fun PresentationPolicyCase.validateForPresentation() {
    if (locale.supported.none { it.equals(locale.defaultLocale, ignoreCase = true) }) {
        throw PresentationPolicyException("The default locale must be supported.")
    }
    val visible = category.visibleFields.map { it.value }.toSet()
    val hidden = category.hiddenFields.map { it.value }.toSet()
    val allowed = setOf("title", "performers", "studio", "tags", "group")
    if (visible.intersect(hidden).isNotEmpty() || visible.union(hidden) != allowed) {
        throw PresentationPolicyException("Fields cannot be both visible and hidden.")
    }
    if (environment == PresentationPolicyCase.Environment.production &&
        (category.dataSource.value == "bundled_demo" || category.allowDemoFallback)) {
        throw PresentationPolicyException("Production presentation policy cannot use demo data.")
    }
}

fun PresentationPolicyCase.nativePresentationAttributes(): NativePresentationAttributes {
    validateForPresentation()
    return NativePresentationAttributes(
        textScale = accessibility.textScale.toDouble(),
        reducedMotion = accessibility.reducedMotion,
        contrast = accessibility.contrast.value,
        focus = accessibility.focus.value,
        accessibilityLabel = accessibility.screenReaderLabel,
        inputMode = accessibility.inputMode.value,
    )
}

fun PresentationPolicyCase.contentPresentation(): ContentPresentation {
    validateForPresentation()
    return ContentPresentation(
        imageTreatment = category.imageTreatment.value,
        labels = category.labelOverrides,
        visibleFields = category.visibleFields.map { it.value }.toSet(),
        hiddenFields = category.hiddenFields.map { it.value }.toSet(),
    )
}

fun LocalePresentationPolicy.resolvedLocale(): String {
    supported.firstOrNull { it.equals(requested, ignoreCase = true) }?.let { return it }
    val language = requested.substringBefore('-').lowercase()
    return supported.firstOrNull {
        it.substringBefore('-').lowercase() == language
    } ?: defaultLocale
}

fun LocalePresentationPolicy.message(key: String): String =
    customTranslations[key]
        ?: messages[resolvedLocale()]?.get(key)
        ?: messages[defaultLocale]?.get(key)
        ?: key

fun LocalePresentationPolicy.formatNumber(value: Double): String =
    NumberFormat.getNumberInstance(Locale.forLanguageTag(resolvedLocale())).format(value)

fun LocalePresentationPolicy.formatDate(value: Date): String {
    val policy = this
    return DateFormat.getDateInstance(DateFormat.MEDIUM, Locale.forLanguageTag(resolvedLocale())).apply {
        timeZone = TimeZone.getTimeZone(policy.timeZone.value)
    }.format(value)
}

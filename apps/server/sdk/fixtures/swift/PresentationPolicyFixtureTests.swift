import Foundation
import Testing
@testable import VelvetServerSDK

@Test func presentationPolicyCasesDecodeAcrossAppleClients() throws {
    let fixture = try #require(Bundle.module.url(forResource: "presentation-policy-cases", withExtension: "json"))
    let policy = try JSONDecoder().decode(PresentationPolicyFixture.self, from: Data(contentsOf: fixture))
    let ids = Set(policy.cases.map(\.policy.id))

    #expect(ids.contains("web-french-custom-copy"))
    #expect(ids.contains("mobile-locale-fallback"))
    #expect(ids.contains("tv-sfw-presentation"))
    #expect(ids.contains("xr-controller-accessibility"))
    #expect(ids.contains("isolated-demo-catalog"))
    #expect(policy.cases.allSatisfy { !$0.policy.accessibility.screenReaderLabel.isEmpty })

    let webFixture = try #require(policy.cases.first { $0.policy.id == "web-french-custom-copy" })
    let web = webFixture.policy
    let expected = webFixture.expected
    try web.validateForPresentation()
    #expect(web.locale.resolvedLocale() == expected.resolvedLocale)
    #expect(web.locale.message(for: "library.title") == expected.customMessage)
    #expect(web.locale.message(for: "unknown.fallback") == expected.fallbackMessage)
    #expect(web.locale.message(for: "missing.key") == expected.missingMessage)
    #expect(web.locale.format(number: 1234.5).contains(expected.numberDecimalSeparator))
    let date = try #require(ISO8601DateFormatter().date(from: "2026-08-11T00:00:00Z"))
    let formattedDate = web.locale.format(date: date)
    #expect(formattedDate.contains(expected.dateYear))
    #expect(formattedDate.lowercased().contains(expected.dateMonthToken.lowercased()))
    #expect(formattedDate.contains(expected.dateDay))
    #expect(policy.cases.allSatisfy { $0.policy.locale.resolvedLocale() == $0.expected.resolvedLocale })

    let nativeCases = [
        ("web-french-custom-copy", "pointer"),
        ("mobile-locale-fallback", "touch"),
        ("tv-sfw-presentation", "remote"),
        ("xr-controller-accessibility", "controller"),
        ("xr-gaze-language-order", "gaze"),
    ]
    for (id, inputMode) in nativeCases {
        let item = try #require(policy.cases.first { $0.policy.id == id }).policy
        let attributes = try item.nativePresentationAttributes()
        #expect(attributes.inputMode == inputMode)
        #expect(attributes.accessibilityLabel == item.accessibility.screenReaderLabel)
        #expect(attributes.textScale == item.accessibility.textScale)
        #expect(attributes.reducedMotion == item.accessibility.reducedMotion)
    }

    let tv = try #require(policy.cases.first { $0.policy.id == "tv-sfw-presentation" }).policy
    let presentation = try tv.contentPresentation()
    #expect(presentation.imageTreatment == "placeholder")
    #expect(presentation.labels["scene"] == "Feature")
    #expect(presentation.hiddenFields.contains("performers"))

    var invalidDemo = try #require(policy.cases.first { $0.policy.id == "isolated-demo-catalog" }).policy
    invalidDemo.environment = .production
    #expect(throws: PresentationPolicyError.productionDemoData) {
        try invalidDemo.validateForPresentation()
    }
}

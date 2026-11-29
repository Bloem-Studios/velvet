import Foundation

public enum PresentationPolicyError: Error, Equatable {
    case unsupportedDefaultLocale
    case conflictingFields
    case productionDemoData
}

public struct NativePresentationAttributes: Equatable, Sendable {
    public let textScale: Double
    public let reducedMotion: Bool
    public let contrast: String
    public let focus: String
    public let accessibilityLabel: String
    public let inputMode: String
}

public struct ContentPresentation: Equatable, Sendable {
    public let imageTreatment: String
    public let labels: [String: String]
    public let visibleFields: Set<String>
    public let hiddenFields: Set<String>
}

public extension PresentationPolicyCase {
    func validateForPresentation() throws {
        let supported = Set(locale.supported.map { $0.lowercased() })
        guard supported.contains(locale.defaultLocale.lowercased()) else {
            throw PresentationPolicyError.unsupportedDefaultLocale
        }
        let visible = Set(category.visibleFields.map(\.rawValue))
        let hidden = Set(category.hiddenFields.map(\.rawValue))
        let allowed = Set(["title", "performers", "studio", "tags", "group"])
        guard visible.isDisjoint(with: hidden), visible.union(hidden) == allowed else {
            throw PresentationPolicyError.conflictingFields
        }
        if environment == .production &&
            (category.dataSource == .bundledDemo || category.allowDemoFallback) {
            throw PresentationPolicyError.productionDemoData
        }
    }

    func nativePresentationAttributes() throws -> NativePresentationAttributes {
        try validateForPresentation()
        return NativePresentationAttributes(
            textScale: accessibility.textScale,
            reducedMotion: accessibility.reducedMotion,
            contrast: accessibility.contrast.rawValue,
            focus: accessibility.focus.rawValue,
            accessibilityLabel: accessibility.screenReaderLabel,
            inputMode: accessibility.inputMode.rawValue
        )
    }

    func contentPresentation() throws -> ContentPresentation {
        try validateForPresentation()
        return ContentPresentation(
            imageTreatment: category.imageTreatment.rawValue,
            labels: category.labelOverrides,
            visibleFields: Set(category.visibleFields.map(\.rawValue)),
            hiddenFields: Set(category.hiddenFields.map(\.rawValue))
        )
    }
}

public extension LocalePresentationPolicy {
    func resolvedLocale() -> String {
        let requestedLower = requested.lowercased()
        if let exact = supported.first(where: { $0.lowercased() == requestedLower }) {
            return exact
        }
        let language = requestedLower.split(separator: "-").first.map(String.init) ?? requestedLower
        return supported.first(where: {
            $0.lowercased().split(separator: "-").first.map(String.init) == language
        }) ?? defaultLocale
    }

    func message(for key: String) -> String {
        if let custom = customTranslations[key] { return custom }
        let resolved = resolvedLocale()
        return messages[resolved]?[key] ?? messages[defaultLocale]?[key] ?? key
    }

    func format(number: Double) -> String {
        let formatter = NumberFormatter()
        formatter.locale = Locale(identifier: resolvedLocale())
        formatter.numberStyle = .decimal
        return formatter.string(from: NSNumber(value: number)) ?? String(number)
    }

    func format(date: Date) -> String {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: resolvedLocale())
        formatter.timeZone = Foundation.TimeZone(identifier: timeZone.rawValue)
        formatter.dateStyle = .medium
        return formatter.string(from: date)
    }
}

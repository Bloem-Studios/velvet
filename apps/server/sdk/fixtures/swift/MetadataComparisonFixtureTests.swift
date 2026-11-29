import Foundation
import Testing
@testable import VelvetServerSDK

@Test func metadataComparisonDecodesClaimsNullableResolutionAndOverrideHistory() throws {
    let fixture = try #require(Bundle.module.url(forResource: "metadata-comparison", withExtension: "json"))
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let comparison = try decoder.decode(MetadataComparison.self, from: Data(contentsOf: fixture))
    #expect(comparison.claims.count == 2)
    #expect(comparison.claims[0].status == .eligible)
    #expect(comparison.claims[0].expiredAt == nil)
    #expect(comparison.claims[1].status == .expired)
    #expect(comparison.claims[1].expiredAt == ISO8601DateFormatter().date(from: "2026-07-15T09:30:01Z"))
    #expect(comparison.resolution?.reason == "only provider claim")
    #expect(comparison.overrideHistory.count == 1)

    let empty = try JSONSerialization.data(withJSONObject: [
        "claims": [], "resolution": NSNull(), "overrideHistory": [],
    ])
    let emptyComparison = try decoder.decode(MetadataComparison.self, from: empty)
    #expect(emptyComparison.resolution == nil)

}

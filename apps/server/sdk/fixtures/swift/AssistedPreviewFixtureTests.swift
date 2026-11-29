import Foundation
import Testing
@testable import VelvetServerSDK

@Test func assistedPreviewDecodesVersionedEvidenceAndSafeConsequences() throws {
    let fixture = try #require(Bundle.module.url(forResource: "assisted-preview", withExtension: "json"))
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let preview = try decoder.decode(AssistedPreview.self, from: Data(contentsOf: fixture))
    #expect(preview.type == .filename)
    #expect(preview.parserVersion == "1.0.0")
    #expect(preview.proposals.count == 1)
    #expect(preview.consequences.physicalChanges == 0)
    #expect(preview.consequences.outboundSubmissions == 0)
}

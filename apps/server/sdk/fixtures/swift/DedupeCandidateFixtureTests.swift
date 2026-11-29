import Foundation
import Testing
@testable import VelvetServerSDK

@Test func dedupeCandidateDecodesLayeredEvidenceAndPersistedReview() throws {
    let fixture = try #require(Bundle.module.url(forResource: "dedupe-candidate", withExtension: "json"))
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let candidate = try decoder.decode(DedupeCandidate.self, from: Data(contentsOf: fixture))
    #expect(candidate.evidenceRevision == 2)
    #expect(candidate.reviewedRevision == 2)
    #expect(candidate.evidence.count == 2)
}

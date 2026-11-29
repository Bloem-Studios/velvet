import Foundation
import Testing
@testable import VelvetServerSDK

@Test func releaseChoicesRetainIndependentStatesKeyedByExternalIdentity() throws {
    let wire = Data(#"{"follows":[],"items":[],"choices":{"release-one":"wanted","release-two":"ignored"}}"#.utf8)
    let decoded = try JSONDecoder().decode(ReleaseFollowing.self, from: wire)
    let encoded = try JSONEncoder().encode(decoded)
    let object = try #require(JSONSerialization.jsonObject(with: encoded) as? [String: Any])
    let choices = try #require(object["choices"] as? [String: String])
    #expect(choices["release-one"] == "wanted")
    #expect(choices["release-two"] == "ignored")
}

import Foundation
import Testing
@testable import VelvetServerSDK

@Test func canonicalSceneFixtureDecodes() throws {
    let url = try #require(Bundle.module.url(forResource: "canonical-scene", withExtension: "json"))
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let scene = try decoder.decode(CanonicalScene.self, from: Data(contentsOf: url))

    #expect(scene.title == "Canonical Fixture Scene")
    #expect(scene.editions.first?.presentations.first?.projection == "equirectangular_180")
    #expect(scene.editions.first?.presentations.first?.renditions.first?.availability.first?.available == true)
}

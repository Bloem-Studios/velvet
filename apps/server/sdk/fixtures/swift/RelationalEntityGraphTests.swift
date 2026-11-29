import Foundation
import Testing
@testable import VelvetServerSDK

@Test func relationalEntityGraphsDecodeNullablePartialAndDeepNavigation() throws {
    let libraryID = "00000000-0000-4000-8000-000000000100"
    func identifier(_ depth: Int) -> String {
        "00000000-0000-4000-8000-\(String(format: "%012d", 101 + depth))"
    }
    func entity(_ depth: Int) -> [String: Any] {
        [
            "id": identifier(depth), "libraryId": libraryID, "kind": "tag",
            "name": "Nested tag \(depth)", "description": "",
            "sceneCount": 1, "artworkState": "missing", "artworkUrl": "",
            "parentId": depth == 0 ? NSNull() : identifier(depth - 1),
            "createdAt": "2026-08-10T00:00:00Z", "updatedAt": "2026-08-10T00:00:00Z",
        ]
    }
    let payload: [[String: Any]] = (0..<32).map { depth in
        [
            "entity": entity(depth),
            "parent": depth == 0 ? NSNull() : entity(depth - 1),
            "children": depth == 31 ? [] : [entity(depth + 1)],
            "scenes": [["id": "00000000-0000-4000-8000-000000000200", "title": "Related"]],
            "markers": [], "childCount": depth == 31 ? 0 : 1,
            "sceneCount": 1, "markerCount": 0,
            "externalAliasCount": 0, "metadataClaimCount": 0,
            "externalAliases": [], "metadataClaims": [],
        ]
    }
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let graphs = try decoder.decode(
        [CatalogEntityGraph].self,
        from: JSONSerialization.data(withJSONObject: payload)
    )
    #expect(graphs.count == 32)
    #expect(graphs.first?.parent == nil)
    #expect(graphs.last?.children.isEmpty == true)
    #expect(graphs[17].parent?.id.uuidString.lowercased() == identifier(16))

    var partial = payload[0]
    partial.removeValue(forKey: "markerCount")
    #expect(throws: DecodingError.self) {
        try decoder.decode(CatalogEntityGraph.self, from: JSONSerialization.data(withJSONObject: partial))
    }
}

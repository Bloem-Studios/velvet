import Foundation
import XCTest
import VelvetServerSDK

#if canImport(CryptoKit)
final class OfflineAuthorizationFixtureTests: XCTestCase {
    func testServerIssuedGrantRequiresMatchingContentAccountSignatureAndTime() throws {
        struct Fixture: Decodable { let token: String; let trusted: OfflineAuthorizationContext; let media: OfflineMediaIdentity }
        let url = try XCTUnwrap(Bundle.module.url(forResource: "offline-authorization", withExtension: "json"))
        let fixture = try JSONDecoder().decode(Fixture.self, from: Data(contentsOf: url))
        let grant = try OfflineAuthorization.verify(token: fixture.token, trusted: fixture.trusted, media: fixture.media, now: 1001)
        XCTAssertEqual(grant.exp, 4600); XCTAssertEqual(grant.iat, 1000); XCTAssertEqual(grant.policyRevision, 7)
        XCTAssertTrue(grant.permissions.immersive); XCTAssertFalse(grant.permissions.passthrough); XCTAssertFalse(grant.permissions.mixedReality)
        var otherAccount = fixture.trusted; otherAccount.subject = String(repeating: "c", count: 64)
        var demo = fixture.trusted; demo.environment = .demo
        var otherBytes = fixture.media; otherBytes.sha256 = String(repeating: "c", count: 64)
        var otherRendition = fixture.media; otherRendition.renditionId = "other"
        var otherSize = fixture.media; otherSize.sizeBytes = 12344
        let corrupted = fixture.token.split(separator: ".").prefix(2).joined(separator: ".") + "." + Data(repeating: 0, count: 64).base64EncodedString().replacingOccurrences(of: "=", with: "").replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_")
        for (token, context, media, now, highWater, expected) in [
            (fixture.token, fixture.trusted, fixture.media, Int64(4600), Int64(0), OfflineAuthorizationError.expired),
            (fixture.token, fixture.trusted, fixture.media, 999, 0, .clock),
            (fixture.token, fixture.trusted, fixture.media, 1001, 1002, .clock),
            (fixture.token, otherAccount, fixture.media, 1001, 0, .identity),
            (fixture.token, demo, fixture.media, 1001, 0, .identity),
            (fixture.token, fixture.trusted, otherBytes, 1001, 0, .identity),
            (fixture.token, fixture.trusted, otherRendition, 1001, 0, .identity),
            (fixture.token, fixture.trusted, otherSize, 1001, 0, .identity),
            (corrupted, fixture.trusted, fixture.media, 1001, 0, .signature)
        ] {
            XCTAssertThrowsError(try OfflineAuthorization.verify(token: token, trusted: context, media: media, now: now, lastObservedTime: highWater)) { XCTAssertEqual($0 as? OfflineAuthorizationError, expected) }
        }
    }
    // Go-issued offline playback grants bind account, installation, media, signature and time.
    func testServerIssuedPlaybackGrantRequiresMatchingInstallationAccountContentSignatureAndTime() throws {
        struct Fixture: Decodable {
            let context: OfflineAuthorizationContext; let media: OfflineMediaIdentity; let token: String
            let installationId: String; let offlineGrants: [String: String]; let offlineGrantIds: [String: String]
        }
        let url = try XCTUnwrap(Bundle.module.url(forResource: "offline-download", withExtension: "json"))
        let fixture = try JSONDecoder().decode(Fixture.self, from: Data(contentsOf: url))
        let valid = try XCTUnwrap(fixture.offlineGrants["valid"])
        let grant = try OfflineAuthorization.verifyPlaybackGrant(token: valid, trusted: fixture.context, media: fixture.media, installationId: fixture.installationId, now: 1001)
        XCTAssertEqual(grant.jti, fixture.offlineGrantIds["valid"]); XCTAssertEqual(grant.iat, 1000); XCTAssertEqual(grant.exp, 4000)
        XCTAssertEqual(grant.sub, fixture.context.subject); XCTAssertEqual(grant.installation, fixture.installationId); XCTAssertFalse(grant.permissions.immersive)
        let parts = valid.split(separator: ".").map(String.init)
        func encode(_ data: Data) -> String { data.base64EncodedString().replacingOccurrences(of: "=", with: "").replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_") }
        let zeroSignature = parts[0] + "." + parts[1] + "." + encode(Data(repeating: 0, count: 64))
        // A payload edited to another installation keeps the old signature.
        var claims = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(base64Encoded: parts[1].replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
            + String(repeating: "=", count: (4 - parts[1].count % 4) % 4))!) as? [String: Any])
        claims["installation"] = "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d15"
        let edited = parts[0] + "." + encode(try JSONSerialization.data(withJSONObject: claims)) + "." + parts[2]
        var otherAccount = fixture.context; otherAccount.subject = String(repeating: "c", count: 64)
        var otherRendition = fixture.media; otherRendition.renditionId = "66666666-6666-4666-8666-666666666666"
        let cases: [(String, OfflineAuthorizationContext, OfflineMediaIdentity, String, Int64, Int64, OfflineAuthorizationError)] = [
            (valid, fixture.context, fixture.media, fixture.installationId, 4000, 0, .expired),
            (valid, fixture.context, fixture.media, fixture.installationId, 999, 0, .clock),
            (valid, fixture.context, fixture.media, fixture.installationId, 1001, 1002, .clock),
            (valid, fixture.context, fixture.media, "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d15", 1001, 0, .identity),
            (valid, otherAccount, fixture.media, fixture.installationId, 1001, 0, .identity),
            (valid, fixture.context, otherRendition, fixture.installationId, 1001, 0, .identity),
            (fixture.offlineGrants["otherInstallation"]!, fixture.context, fixture.media, fixture.installationId, 1001, 0, .identity),
            (fixture.offlineGrants["otherAccount"]!, fixture.context, fixture.media, fixture.installationId, 1001, 0, .identity),
            (fixture.offlineGrants["otherMedia"]!, fixture.context, fixture.media, fixture.installationId, 1001, 0, .identity),
            (fixture.token, fixture.context, fixture.media, fixture.installationId, 1001, 0, .invalid),
            (zeroSignature, fixture.context, fixture.media, fixture.installationId, 1001, 0, .signature),
            (edited, fixture.context, fixture.media, "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d15", 1001, 0, .signature),
        ]
        for (token, context, media, installation, now, highWater, expected) in cases {
            XCTAssertThrowsError(try OfflineAuthorization.verifyPlaybackGrant(token: token, trusted: context, media: media, installationId: installation, now: now, lastObservedTime: highWater)) {
                XCTAssertEqual($0 as? OfflineAuthorizationError, expected)
            }
        }
        // An unsigned token (alg none) and a token naming another key are refused, for both token types.
        func header(_ fields: [String: String]) throws -> String { encode(try JSONSerialization.data(withJSONObject: fields)) }
        let downloadParts = fixture.token.split(separator: ".").map(String.init)
        for (token, type) in [(parts, "velvet-offline-grant+jwt"), (downloadParts, "velvet-offline+jwt")] {
            let unsigned = try header(["alg": "none", "typ": type, "kid": fixture.context.serverId]) + "." + token[1] + "."
            let foreignKey = try header(["alg": "ES256", "typ": type, "kid": String(repeating: "c", count: 64)]) + "." + token[1] + "." + token[2]
            for forged in [unsigned, foreignKey] {
                XCTAssertThrowsError(try OfflineAuthorization.verifyPlaybackGrant(token: forged, trusted: fixture.context, media: fixture.media, installationId: fixture.installationId, now: 1001)) {
                    XCTAssertEqual($0 as? OfflineAuthorizationError, .invalid)
                }
                XCTAssertThrowsError(try OfflineAuthorization.verify(token: forged, trusted: fixture.context, media: fixture.media, now: 1001)) {
                    XCTAssertEqual($0 as? OfflineAuthorizationError, .invalid)
                }
            }
        }
        // A playback grant is never accepted as a download authorization.
        XCTAssertThrowsError(try OfflineAuthorization.verify(token: valid, trusted: fixture.context, media: fixture.media, now: 1001)) { XCTAssertEqual($0 as? OfflineAuthorizationError, .invalid) }
    }
}
#endif

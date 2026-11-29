import Foundation
import Testing
@testable import VelvetServerSDK

@Test func operationalJobDecodesSharedTerminalResult() throws {
    let fixture = try #require(Bundle.module.url(forResource: "operational-job", withExtension: "json"))
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let job = try decoder.decode(OperationalJob.self, from: Data(contentsOf: fixture))
    #expect(job.status == .succeeded)
    #expect(job.progress.current == 2)
    #expect(job.subtasks.count == 1)
}

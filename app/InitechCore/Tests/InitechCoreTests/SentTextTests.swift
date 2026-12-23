import XCTest
@testable import InitechCore

final class SentTextTests: XCTestCase {
    private let now = Date(timeIntervalSince1970: 1_000_000)
    private func his(_ id: String, _ text: String, _ ago: TimeInterval? = nil) -> Message {
        Message(id: id, at: ago.map { now.addingTimeInterval(-$0).ISO8601Format(.init(includingFractionalSeconds: $0 > 0)) }, kind: .nelson, text: text, footer: nil, tool: nil)
    }
    private func sent(after: String? = "m2", _ state: SentText.State = .lost) -> SentText {
        SentText(id: "local-1", text: "yes", at: now, after: after, state: state)
    }

    func testOnlyAMacThatSaidSo_MeansItDidNotGoIn() {
        XCTAssertEqual(SentText.judged(SendResult(verdict: "not_delivered", words: "eng1 is not running")), .notIn("eng1 is not running"))
        XCTAssertEqual(SentText.judged(ServiceError.status(404, "no running rig rig-z")), .notIn("no running rig rig-z"))
        XCTAssertEqual(SentText.judged(ServiceError.unauthorized), .notIn("not delivered: it refused this device's token"))
        for lost: Error in [ServiceError.unreachable("it did not answer in time"), ServiceError.status(502, nil), CancellationError(),
                            DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: ""))] {
            XCTAssertEqual(SentText.judged(lost), .lost, "\(lost)")
        }
        let held = SendResult(verdict: "held", words: "it waits")
        XCTAssertEqual(SentText.judged(held), .answered(held))
    }

    func testSendAgain_IsOfferedOnlyWhereItDidNotGoIn_AndAnywayWhereItIsNotKnown() {
        XCTAssertEqual(sent(.notIn("x")).again, .sendAgain)
        XCTAssertEqual(sent(.unknown).again, .sendAnyway)
        XCTAssertEqual(sent(.unknown).words, "It is not known if this arrived. Look at the pane first.")
        XCTAssertNil(sent(.lost).again)
        XCTAssertNil(sent(.going).again)
        XCTAssertNil(sent(.answered(SendResult(verdict: "held", words: "it waits"))).again)
    }

    func testAnOlderEqualText_IsNotTheOneJustSent() {
        XCTAssertNil(sent().carrier(in: [his("m1", "yes"), his("m2", "go")]))
        XCTAssertEqual(sent().carrier(in: [his("m1", "yes"), his("m2", "go"), his("m3", "yes")])?.id, "m3")
    }

    func testWhenTheNewestHeldEntryIsNotOnThePage_TheTimeDecides() {
        XCTAssertNil(sent(after: "gone").carrier(in: [his("m8", "yes", 3600)]))
        XCTAssertNil(sent(after: nil).carrier(in: [his("m8", "yes")]), "no time, no place: not known")
        XCTAssertEqual(sent(after: "gone").carrier(in: [his("m8", "yes", 3600), his("m9", "yes", -4)])?.id, "m9")
    }

    func testOnlyWhatIsStillHisOwnText_IsKept() {
        for s: SentText.State in [.going, .notIn("x"), .lost, .unknown] { XCTAssertTrue(sent(s).waits) }
        XCTAssertFalse(sent(.answered(SendResult(verdict: "delivered", words: ""))).waits)
    }

    // MARK: the line after Send

    func testTheTextTheKeyboardPutsBack_IsDropped() {
        var line = SentLine()
        line.sending("move it to teh")
        for back in ["move it to teh", "move it to the", "move it to the "] { XCTAssertTrue(line.cameBack(back), back) }
        line.sending("teh")
        XCTAssertTrue(line.cameBack("the"))
        line.sending("k")
        XCTAssertTrue(line.cameBack("k"))
    }

    func testWhatHeTypesNext_Stays() {
        var line = SentLine()
        line.sending("move it to teh")
        for next in ["", "a", "an", "and one more thing for bay two"] { XCTAssertFalse(line.cameBack(next), next) }
        line.settled()
        XCTAssertFalse(line.cameBack("move it to the"), "later, the same words are his")
    }
}

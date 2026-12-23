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

    /// Of a message the Mac has, an entry with its text is that message, also
    /// where the conversation was replaced and no time is given: it never stands twice.
    func testAMessageTheMacHas_IsTakenForItsEntry_WithoutATime() {
        let has = sent(after: "gone", .answered(SendResult(verdict: "delivered", words: "")))
        XCTAssertEqual(has.carrier(in: [his("t9", "yes")])?.id, "t9")
        XCTAssertNil(has.carrier(in: [his("t9", "yes", 3600)]), "an hour older")
    }

    func testOnlyWhatIsStillHisOwnText_IsKept() {
        for s: SentText.State in [.going, .notIn("x"), .lost, .unknown] { XCTAssertTrue(sent(s).waits) }
        XCTAssertFalse(sent(.answered(SendResult(verdict: "delivered", words: ""))).waits)
    }

    // MARK: the line after Send

    private func line(_ sent: String) -> SentLine { var l = SentLine(); l.sending(sent); return l }

    func testTheTextTheKeyboardOrDictationPutsBack_IsTakenOut() {
        for (sent, back) in [("move it to teh", "move it to teh"), ("move it to teh", "move it to the"), ("move it to teh", "Move it to the. "),
                             ("teh", "the"), ("and label it", "And label it.")] {
            var l = line(sent)
            _ = l.left(in: "", from: sent)
            XCTAssertEqual(l.left(in: back, from: ""), "", back)
        }
        // The correction lands before the line was drawn empty: from the sent text to its correction.
        var l = line("move it to teh")
        XCTAssertEqual(l.left(in: "move it to the", from: "move it to teh"), "")
    }

    func testWhatHeSaysAfterSend_IsKeptWithoutTheSentText() {
        var l = line("move it")
        _ = l.left(in: "", from: "move it")
        XCTAssertEqual(l.left(in: "Move it to bay three", from: ""), "to bay three")
    }

    func testWhatHeTypesNext_Stays() {
        for sent in ["move it to teh", "yes", "no", "no and", "go on"] {
            var old = "", l = line(sent)
            _ = l.left(in: "", from: sent)
            for c in "no, and one more thing for bay two" {
                let new = old + String(c)
                XCTAssertNil(l.left(in: new, from: old), "\(sent) then \(new)")
                old = new
            }
        }
        var l = line("yes")
        XCTAssertNil(l.left(in: "yep do it", from: ""), "pasted or spoken, another text")
        l.sending("move it to teh")
        l.settled()
        XCTAssertNil(l.left(in: "move it to the", from: ""), "later, the same words are his")
    }
}

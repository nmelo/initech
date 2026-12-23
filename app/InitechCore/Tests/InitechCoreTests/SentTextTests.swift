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

    /// "not delivered" on the Mac is "still in the box, or never written": the
    /// text may stand there, so a second send could put it in twice. Only a
    /// request turned away before anything was typed surely did not go in.
    func testOnlyARefusalMeansNothingWasTyped() {
        for words in ["not submitted: your text is in eng1's box",
                      "not submitted: too short to prove it is ours; your text is in eng1's box, peek eng1",
                      "Enter not taken twice; the text is still in the composer"] {
            let t = sent(SentText.judged(SendResult(verdict: "not_delivered", words: words)))
            XCTAssertEqual(t.words, words, "the Mac's own words are gone")
            XCTAssertEqual(t.again, .sendAnyway, words)
            XCTAssertTrue(t.waits)
        }
        XCTAssertEqual(sent(SentText.judged(SendResult(verdict: "refused", words: "no such pane"))).again, .sendAgain)
        XCTAssertEqual(sent(SentText.judged(ServiceError.status(404, "no running rig rig-z"))).again, .sendAgain)
        XCTAssertEqual(sent(SentText.judged(ServiceError.status(404, "no running rig rig-z"))).words, "no running rig rig-z")
        XCTAssertEqual(sent(SentText.judged(ServiceError.unauthorized)).again, .sendAgain)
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
        for s: SentText.State in [.going, .notIn("x"), .unsure("x"), .lost, .unknown] { XCTAssertTrue(sent(s).waits) }
        XCTAssertFalse(sent(.answered(SendResult(verdict: "delivered", words: ""))).waits)
    }

    // MARK: the line after Send

    /// after is a line that was sent from and has been seen empty since.
    private func after(_ sent: String) -> SentLine {
        var l = SentLine()
        l.sending(sent)
        _ = l.left(in: "", from: sent)
        return l
    }

    func testTheSentTextComeBackWhole_IsTakenOut() {
        for (sent, back) in [("move it to bay", "move it to bay"), ("move it to bay", "Move it to bay. "), ("and label it", "And label it.")] {
            var l = after(sent)
            XCTAssertEqual(l.left(in: back, from: ""), "", back)
        }
    }

    /// The keyboard's correction written in the moment of Send, before the line was ever empty: no hand is that quick.
    func testACorrectionInTheMomentOfSend_IsTakenOut() {
        for (sent, back) in [("move it to teh", "move it to the"), ("adn", "and"), ("look at tomorow", "look at tomorrow")] {
            var l = SentLine()
            l.sending(sent)
            XCTAssertEqual(l.left(in: back, from: sent), "", back)
        }
        var l = SentLine()
        l.sending("restart eng4")
        XCTAssertNil(l.left(in: "restart eng5", from: "restart eng4"), "a number is never a correction")
    }

    /// His next text wins, always: spoken, pasted or a suggested word, however
    /// much it looks like the one before. A leftover word is a glitch; a lost one is his.
    func testHisNextText_IsNeverCutOrErased() {
        for (sent, next) in [("restart eng4", "restart eng5"), ("open 12", "open 13"), ("no", "no wait stop"), ("yes", "yes and restart eng4"),
                             ("1.5", "15"), ("ready", "ready?"), ("stop it now", "stop it not"), ("open file", "open files"), ("go on", "go no"),
                             ("restart the eng4 pane", "restart the eng4 pane\nand then eng5"), ("teh", "the"), ("yes", "yep do it")] {
            var l = after(sent)
            XCTAssertNil(l.left(in: next, from: ""), "sent \"\(sent)\", then \"\(next)\"")
        }
        for sent in ["move it to teh", "yes", "no", "no and", "go on"] {
            var old = "", l = after(sent)
            for c in "no, and one more thing for bay two" {
                let new = old + String(c)
                XCTAssertNil(l.left(in: new, from: old), "\(sent) then \(new)")
                old = new
            }
        }
        var l = after("move it to bay")
        l.settled()
        XCTAssertNil(l.left(in: "move it to bay", from: ""), "later, the same words are his")
    }
}

import XCTest
@testable import InitechApp
@testable import InitechCore

/// What becomes of a message he sends when it does not go in, or when the
/// answer is lost on the way: never lost, never sent twice, never claimed.
@MainActor
final class SendTests: XCTestCase {
    private let ref = PaneRef(rig: "rig-a", pane: "eng1")
    private func entry(_ id: String, _ kind: Message.Kind, _ text: String) -> Message {
        Message(id: id, at: nil, kind: kind, text: text, footer: nil, tool: nil)
    }
    private func page(_ m: [Message]) -> [Conversation] { [Conversation(session: "s", messages: m, startReached: true, before: 0)] }
    private let gone = ServiceError.unreachable("the connection dropped")

    private func opened(_ mac: StubMac, _ box: Outbox = Outbox()) async -> PaneModel {
        let pane = PaneModel(service: mac, ref: ref, outbox: box, now: { Date(timeIntervalSince1970: 0) })
        await pane.load()
        return pane
    }

    /// Two models of one pane share the outbox: the one behind the lock, or left
    /// by going back, whose send is still on its way, and the one on screen.
    /// Whichever sees the entry first, his message shows once.
    func testASendOnItsWay_ShowsOnce_AfterALockOrAReopen() async {
        for locks in [true, false] { for oldFirst in [true, false] {
            let what = "\(locks ? "lock" : "reopen"), \(oldFirst ? "old" : "new") model first"
            let mac = StubMac(), box = Outbox()
            mac.pages = page([entry("m1", .agent, "hi")])
            let gate = AsyncStream<Void>.makeStream()
            mac.answer = { for await _ in gate.stream { break }; return SendResult(verdict: "delivered", words: "") }
            let old = await opened(mac, box)
            let sending = Task { await old.send("carry on") }
            for _ in 0..<2000 where mac.sentTexts.isEmpty { await Task.yield() }
            if locks { box.locked() }
            let new = await opened(mac, box)
            XCTAssertEqual(new.messages.map(\.text), ["hi", "carry on"], what)
            XCTAssertNil(new.sent(new.messages[1].id)?.again, "\(what): offered to send again while the first is on its way")
            let came = FeedEvent.transcript(rig: "rig-a", pane: "eng1", message: entry("m2", .nelson, "carry on"))
            for m in oldFirst ? [old, new] : [new, old] { m.apply(came) }
            XCTAssertEqual(new.messages.map(\.id), ["m1", "m2"], "\(what): it shows twice")
            gate.continuation.yield()
            await sending.value
            XCTAssertEqual(new.messages.map(\.id), ["m1", "m2"], what)
            XCTAssertEqual(mac.sentTexts.count, 1, what)
        } }
    }

    /// He leaves the pane while a send is on its way and comes back: the Mac's
    /// answer reaches the model that sent, and the one on screen says it too.
    func testAnAnswerThatComesAfterHeIsBack_IsShown() async throws {
        for r in [SendResult(verdict: "held", words: "it waits for the dialog"), SendResult(verdict: "unconfirmed", words: "not confirmed"),
                  SendResult(verdict: "delivered", words: "")] {
            let mac = StubMac(), box = Outbox()
            mac.pages = page([entry("m1", .agent, "hi")])
            let gate = AsyncStream<Void>.makeStream()
            mac.answer = { for await _ in gate.stream { break }; return r }
            let old = await opened(mac, box)
            let sending = Task { await old.send("carry on") }
            for _ in 0..<2000 where mac.sentTexts.isEmpty { await Task.yield() }
            let new = await opened(mac, box)
            gate.continuation.yield()
            await sending.value
            XCTAssertEqual(new.verdict(of: try XCTUnwrap(new.messages.last).id), r, "\(r.verdict): nothing says what the Mac answered")
            new.apply(.transcript(rig: "rig-a", pane: "eng1", message: entry("m2", .nelson, "carry on")))
            XCTAssertEqual(new.messages.map(\.id), ["m1", "m2"])
            XCTAssertEqual(new.verdict(of: "m2"), r, "\(r.verdict): lost as the entry came")
        }
    }

    /// The conversation was replaced while the feed was down: what was held is of the old one.
    func testAConversationReplacedMeanwhile_LeavesNothingOfTheOldOne() async {
        let mac = StubMac()
        mac.pages = page([entry("o1", .agent, "old"), entry("o2", .agent, "older talk")])
        let pane = await opened(mac)
        mac.pages = page([entry("n1", .agent, "new")])
        mac.answer = { [gone] in throw gone }
        await pane.send("yes")
        XCTAssertEqual(pane.messages.map(\.text), ["new", "yes"], "the old conversation stands under the new one")
    }

    func testAMessageThatDidNotGoIn_CanBeSentAgain_OrRemoved() async throws {
        let mac = StubMac()
        mac.pages = page([entry("m1", .agent, "hi")])
        mac.answer = { SendResult(verdict: "refused", words: "eng1 is not running") }
        let pane = await opened(mac)
        await pane.send("move it")
        let first = try XCTUnwrap(pane.messages.last)
        XCTAssertEqual(pane.sent(first.id)?.words, "eng1 is not running")
        XCTAssertEqual(pane.sent(first.id)?.again, .sendAgain)

        mac.answer = { SendResult(verdict: "delivered", words: "") }
        await pane.sendAgain(first.id)
        XCTAssertEqual(mac.sentTexts, ["move it", "move it"])
        XCTAssertEqual(pane.messages.map(\.text), ["hi", "move it"], "the failed one is still there beside the new one")
        XCTAssertEqual(pane.verdicts[pane.messages[1].id]?.outcome, .delivered)
        await pane.sendAgain(first.id) // a second tap on the same key
        XCTAssertEqual(mac.sentTexts.count, 2, "one tap too many sent it twice")

        mac.answer = { SendResult(verdict: "refused", words: "eng1 is not running") }
        await pane.send("and this")
        pane.remove(try XCTUnwrap(pane.messages.last).id)
        XCTAssertEqual(pane.messages.map(\.text), ["hi", "move it"])
    }

    func testALostAnswer_IsDelivered_WhenTheConversationCarriesTheText() async {
        let mac = StubMac()
        mac.pages = page([entry("m1", .nelson, "yes"), entry("m2", .agent, "ok")])
        let pane = await opened(mac)
        mac.answer = { [gone, mac, self] in
            mac.pages = page([entry("m1", .nelson, "yes"), entry("m2", .agent, "ok"), entry("m3", .nelson, "yes")])
            throw gone
        }
        await pane.send("yes")
        XCTAssertEqual(pane.messages.map(\.id), ["m1", "m2", "m3"])
        XCTAssertEqual(pane.verdicts["m3"]?.outcome, .delivered)
    }

    /// The "yes" of an hour ago is not the one just sent.
    func testALostAnswer_IsNotKnown_WhenOnlyAnOlderEqualTextIsThere() async throws {
        let mac = StubMac()
        mac.pages = page([entry("m1", .nelson, "yes"), entry("m2", .agent, "ok")])
        let pane = await opened(mac)
        mac.answer = { [gone] in throw gone }
        await pane.send("yes")
        let mine = try XCTUnwrap(pane.sent(try XCTUnwrap(pane.messages.last).id))
        XCTAssertEqual(mine.words, "It is not known if this arrived. Look at the pane first.")
        XCTAssertEqual(mine.again, .sendAnyway)
        XCTAssertEqual(mac.sentTexts.count, 1)
    }

    /// With the connection down nothing is claimed; once it is back the
    /// conversation is read again and decides. Nothing is sent by itself.
    func testWhenTheConnectionIsBack_ALostAnswerIsJudged() async throws {
        let mac = StubMac()
        mac.pages = page([entry("m1", .agent, "hi")])
        let pane = await opened(mac)
        mac.answer = { [gone] in throw gone }
        mac.down = gone
        await pane.send("move it")
        let id = try XCTUnwrap(pane.messages.last).id
        XCTAssertEqual(pane.sent(id)?.state, .lost)
        XCTAssertNil(pane.sent(id)?.again, "nothing to send again while it is not known")
        mac.down = nil
        pane.apply(.back)
        for _ in 0..<2000 where pane.sent(id)?.state == .lost { await Task.yield() }
        XCTAssertEqual(pane.sent(id)?.state, .unknown)
        XCTAssertEqual(mac.sentTexts.count, 1, "it was sent by itself")
        pane.apply(.transcript(rig: "rig-a", pane: "eng1", message: entry("m2", .nelson, "move it")))
        XCTAssertEqual(pane.messages.map(\.id), ["m1", "m2"])
        XCTAssertEqual(pane.verdicts["m2"]?.outcome, .delivered)
    }

    /// Past the lock the pane is a new model: his text is still there, judged
    /// from a fresh read, and sent only by his tap.
    func testAfterALock_WhatDidNotGoInIsStillThere_AndIsNotSentByItself() async {
        let mac = StubMac(), box = Outbox()
        mac.pages = page([entry("m1", .agent, "hi")])
        let before = await opened(mac, box)
        mac.answer = { SendResult(verdict: "not_delivered", words: "eng1 is not running") }
        await before.send("one")
        mac.answer = { [gone] in throw gone }
        await before.send("two")
        mac.answer = { SendResult(verdict: "held", words: "it waits for the dialog") }
        await before.send("three")
        box.locked()
        mac.pages = page([entry("m1", .agent, "hi"), entry("m2", .nelson, "two")])
        let after = await opened(mac, box)
        XCTAssertEqual(after.messages.map(\.text), ["hi", "two", "one"])
        XCTAssertEqual(after.verdicts["m2"]?.outcome, .delivered)
        XCTAssertEqual(mac.sentTexts.count, 3)
        XCTAssertEqual(box.texts[ref]?.map(\.text), ["one"], "what the conversation shows, or the Mac has, is still in memory")
    }

    /// The place he read at can be a message the outbox no longer holds: no page has it, so none is read.
    func testGoingBackToAMessageThatLeftTheOutbox_ReadsNoOlderPages() async {
        let mac = StubMac()
        mac.pages = [Conversation(session: "s", messages: [entry("m2", .agent, "new")], startReached: false, before: 2),
                     Conversation(session: "s", messages: [entry("m1", .agent, "old")], startReached: true, before: 0)]
        let pane = await opened(mac)
        let there = await pane.reach("local-9")
        XCTAssertFalse(there)
        XCTAssertEqual(pane.messages.map(\.id), ["m2"])
        let found = await pane.reach("m1")
        XCTAssertTrue(found, "control: an entry on an older page is reached")
    }

    /// Two lost answers and one entry: one arrived, of the other it is not known.
    func testTwoEqualTextsLost_OneEntryStandsForOnlyOneOfThem() async {
        let mac = StubMac()
        mac.pages = page([entry("m1", .agent, "hi")])
        let pane = await opened(mac)
        mac.answer = { [gone] in throw gone }
        mac.down = gone
        await pane.send("yes")
        await pane.send("yes")
        mac.down = nil
        mac.pages = page([entry("m1", .agent, "hi"), entry("m2", .nelson, "yes")])
        await pane.load()
        XCTAssertEqual(pane.messages.map(\.text), ["hi", "yes", "yes"], "one entry was taken for both")
        XCTAssertEqual(pane.messages.compactMap { pane.sent($0.id)?.state }, [.unknown])
    }

    /// The read after a lost answer can itself be cancelled, which shows no
    /// problem; the connection's return still settles the message.
    func testALostAnswer_WhoseReadWasCancelled_IsJudgedWhenTheConnectionIsBack() async throws {
        let mac = StubMac()
        mac.pages = page([entry("m1", .agent, "hi")])
        let pane = await opened(mac)
        mac.answer = { [gone] in throw gone }
        mac.down = CancellationError()
        await pane.send("move it")
        let id = try XCTUnwrap(pane.messages.last).id
        XCTAssertEqual(pane.sent(id)?.state, .lost)
        XCTAssertNil(pane.problem, "control: the cancelled read showed a problem")
        mac.down = nil
        pane.apply(.back)
        for _ in 0..<2000 where pane.sent(id)?.state == .lost { await Task.yield() }
        XCTAssertEqual(pane.sent(id)?.state, .unknown)
    }

    /// One entry stands for one text: the second "yes" is not the first one's entry.
    func testTwoEqualTexts_EachNeedTheirOwnEntry() async {
        let mac = StubMac()
        mac.pages = page([entry("m1", .agent, "hi")])
        let pane = await opened(mac)
        await pane.send("yes")
        pane.apply(.transcript(rig: "rig-a", pane: "eng1", message: entry("m2", .nelson, "yes")))
        mac.pages = page([entry("m1", .agent, "hi"), entry("m2", .nelson, "yes")])
        mac.answer = { [gone] in throw gone }
        await pane.send("yes")
        XCTAssertEqual(pane.messages.map(\.text), ["hi", "yes", "yes"])
        XCTAssertEqual(pane.sent(pane.messages[2].id)?.state, .unknown)
    }
}

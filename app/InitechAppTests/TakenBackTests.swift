import XCTest
@testable import InitechApp
@testable import InitechCore

/// A message he took back on the Mac goes from the pane that is open, and
/// nothing else does. In doubt an entry is shown.
@MainActor
final class TakenBackTests: XCTestCase {
    private let ref = PaneRef(rig: "rig-a", pane: "eng1")

    private func entry(_ id: String, _ kind: Message.Kind = .agent, _ text: String? = nil) -> Message {
        Message(id: id, at: nil, kind: kind, text: text ?? "text of \(id)", footer: nil, tool: nil)
    }
    private func page(_ ids: [String], start: Bool = true, before: Int64 = 0) -> Conversation {
        Conversation(session: "s", messages: ids.map { entry($0) }, startReached: start, before: before)
    }
    private func opened(_ mac: StubMac) async -> PaneModel {
        let pane = PaneModel(service: mac, ref: ref, now: { Date(timeIntervalSince1970: 0) })
        await pane.load()
        return pane
    }
    private func takenBack(_ ids: [String], rig: String = "rig-a", pane: String = "eng1") -> FeedEvent {
        .takenBack(rig: rig, pane: pane, ids: ids)
    }
    /// read lets the page an event asked for come in.
    private func read(_ mac: StubMac, after reads: Int) async {
        for _ in 0..<2000 where mac.pageReads <= reads { await Task.yield() }
        for _ in 0..<50 { await Task.yield() }
    }

    // MARK: the event

    func testTheMacSaysTakenBack_TheMessageGoes_WithItsReplyAndItsTools() async {
        let mac = StubMac()
        mac.pages = [page(["a", "b", "taken", "reply", "tool"])]
        let pane = await opened(mac)
        pane.apply(takenBack(["taken", "reply", "tool"]))
        pane.apply(.transcript(rig: "rig-a", pane: "eng1", message: entry("next", .nelson)))
        XCTAssertEqual(pane.messages.map(\.id), ["a", "b", "next"])
        pane.apply(takenBack(["taken", "reply", "tool"]))
        XCTAssertEqual(pane.messages.map(\.id), ["a", "b", "next"], "the same event a second time")
    }

    func testAnotherPanesEvent_AndIdsItDoesNotHold_ChangeNothing() async {
        let mac = StubMac()
        mac.pages = [page(["a", "b"])]
        let pane = await opened(mac)
        for e in [takenBack(["b"], pane: "eng2"), takenBack(["b"], rig: "rig-b"), takenBack(["x"]), takenBack([])] {
            pane.apply(e)
            XCTAssertEqual(pane.messages.map(\.id), ["a", "b"], "\(e)")
        }
        pane.apply(takenBack(["x", "b"]))
        XCTAssertEqual(pane.messages.map(\.id), ["a"], "control: one it holds, beside one it does not")
    }

    /// The page left the Mac before he took the message back, and arrives after the event.
    func testAPageAlreadyOnItsWay_DoesNotBringItBack() async {
        for older in [false, true] {
            let mac = StubMac()
            mac.pages = [page(["c", "d"], start: false, before: 7), page(["a", "b"])]
            let pane = await opened(mac)
            mac.onItsWay = { [ref] in await MainActor.run { pane.apply(.takenBack(rig: ref.rig, pane: ref.pane, ids: ["b", "d"])) } }
            if older { await pane.loadOlder() } else { await pane.load() }
            XCTAssertEqual(pane.messages.map(\.id), older ? ["a", "c"] : ["c"], older ? "an older page" : "the newest page")
        }
    }

    /// The first branch went on after all: a page asked for later has it again, and it is shown.
    func testAPageAskedForLater_IsTheTruth() async {
        let mac = StubMac()
        mac.pages = [page(["a", "b"])]
        let pane = await opened(mac)
        pane.apply(takenBack(["b"]))
        XCTAssertEqual(pane.messages.map(\.id), ["a"])
        await pane.load()
        XCTAssertEqual(pane.messages.map(\.id), ["a", "b"])
    }

    // MARK: a page read again

    /// The connection was cut between the two messages, and no event came: the
    /// one taken back is the last entry the phone holds.
    func testAfterACut_WhatTheNewestPageNoLongerHas_Goes() async {
        for e in [FeedEvent.back, .reset] {
            let mac = StubMac()
            mac.pages = [page(["c", "d", "taken", "reply"], start: false, before: 7), page(["a", "b"])]
            let pane = await opened(mac)
            await pane.loadOlder()
            XCTAssertEqual(pane.messages.map(\.id), ["a", "b", "c", "d", "taken", "reply"], "control")
            mac.pages[0] = page(["c", "d", "next"], start: false, before: 7)
            let reads = mac.pageReads
            pane.apply(e)
            await read(mac, after: reads)
            XCTAssertEqual(pane.messages.map(\.id), ["a", "b", "c", "d", "next"], "\(e): the older pages stay, the one taken back goes")
        }
    }

    /// A whole long turn is taken back and the next message comes by the feed:
    /// the first entry both have is that message, and all that went stands before it.
    func testWhatWentStandsBeforeTheFirstEntryBothHave_ItGoesToo() async {
        for start in [false, true] {
            let mac = StubMac()
            let turn = (1...6).map { "t\($0)" }
            mac.pages = [page(turn, start: false, before: 9), page(["a"])]
            let pane = await opened(mac)
            pane.apply(.transcript(rig: "rig-a", pane: "eng1", message: entry("next")))
            mac.pages = start ? [page(["next"])] : [page(["b", "c", "next"], start: false, before: 5), page(["a"])]
            await pane.load()
            XCTAssertEqual(pane.messages.map(\.id), start ? ["next"] : ["b", "c", "next"])
            XCTAssertEqual(pane.startReached, start, "the way to the older messages is the page's own")
            await pane.loadOlder()
            XCTAssertEqual(pane.messages.map(\.id), start ? ["next"] : ["a", "b", "c", "next"])
        }
    }

    /// More than a page was missed, and the newest entry comes by the feed while
    /// the page is on its way: the pages between are read all the same, and the
    /// lines he reads stay.
    func testAfterALongBreak_AnEntryThatComesMeanwhile_DoesNotEndTheWayBackToHisPlace() async {
        let mac = StubMac()
        mac.pages = [page(["a", "b"], start: false, before: 9)]
        let pane = await opened(mac)
        mac.pages = [page(["x3", "new"], start: false, before: 30), page(["x1", "x2"], start: false, before: 20), page(["a", "b"], start: false, before: 9)]
        let new = FeedEvent.transcript(rig: "rig-a", pane: "eng1", message: entry("new"))
        mac.onItsWay = { await MainActor.run { pane.apply(new) } }
        await pane.load()
        XCTAssertEqual(pane.messages.map(\.id), ["a", "b", "x1", "x2", "x3", "new"])
    }

    /// An older page comes in while the newest is on its way, and a whole turn
    /// went meanwhile: nothing older stands behind the page.
    func testAnOlderPageThatCrossesTheNewest_NeverStandsBehindIt() async {
        let mac = StubMac()
        let was = [page(["t1", "t2"], start: false, before: 9), page(["o"])]
        mac.pages = was
        let pane = await opened(mac)
        pane.apply(.transcript(rig: "rig-a", pane: "eng1", message: entry("new")))
        let gate = AsyncStream<Void>.makeStream()
        let reads = mac.pageReads
        let now = [page(["c", "new"], start: false, before: 5), page(["o"])]
        mac.pages = now
        mac.onItsWay = { for await _ in gate.stream { break } }
        let first = Task { await pane.load() }
        for _ in 0..<2000 where mac.pageReads == reads { await Task.yield() }
        (mac.onItsWay, mac.pages) = (nil, was)
        await pane.loadOlder()
        XCTAssertEqual(pane.messages.map(\.id), ["o", "t1", "t2", "new"], "control")
        mac.pages = now
        gate.continuation.yield()
        await first.value
        XCTAssertEqual(pane.messages.map(\.id), ["c", "new"])
        await pane.loadOlder()
        XCTAssertEqual(pane.messages.map(\.id), ["o", "c", "new"], "and comes back at its place")
    }

    /// The Mac finds no transcript for a moment: what is held stays, and the way to the older messages too.
    func testAnEmptyPage_LeavesTheWayToTheOlderMessages() async {
        let mac = StubMac()
        let was = [page(["b"], start: false, before: 9), page(["a"])]
        mac.pages = was
        let pane = await opened(mac)
        mac.pages = [page([])]
        await pane.load()
        XCTAssertEqual(pane.messages.map(\.id), ["b"])
        XCTAssertFalse(pane.startReached)
        mac.pages = was
        await pane.loadOlder()
        XCTAssertEqual(pane.messages.map(\.id), ["a", "b"])
    }

    /// Two reads run at once after a break. The one asked first answers last:
    /// it is older than what is shown, so nothing of it is taken.
    func testTwoReads_TheOlderAnswerComesLast_AndIsDropped() async {
        for older in [false, true] {
            let mac = StubMac()
            mac.pages = [page(["b", "taken"], start: false, before: 7), page(["a", "x"])]
            let pane = await opened(mac)
            let gate = AsyncStream<Void>.makeStream()
            let reads = mac.pageReads
            mac.onItsWay = { for await _ in gate.stream { break } }
            let first = Task { if older { await pane.loadOlder() } else { await pane.load() } }
            for _ in 0..<2000 where mac.pageReads == reads { await Task.yield() }
            mac.onItsWay = nil
            mac.pages = [page(["b", "next"], start: false, before: 7), page(["a"])]
            await pane.load()
            XCTAssertEqual(pane.messages.map(\.id), ["b", "next"], "control: the newer read")
            gate.continuation.yield()
            await first.value
            XCTAssertEqual(pane.messages.map(\.id), older ? ["a", "b", "next"] : ["b", "next"], older ? "an older page is asked for again" : "the older answer was taken")
            XCTAssertNil(pane.problem)
        }
    }

    /// The older of the two fails after the newer is shown: nothing is wrong on the screen.
    func testTwoReads_TheOlderOneFailsLast_AndSaysNothing() async {
        let mac = StubMac()
        mac.pages = [page(["a"])]
        let pane = await opened(mac)
        let gate = AsyncStream<Void>.makeStream()
        let reads = mac.pageReads
        mac.onItsWay = { for await _ in gate.stream { break }; throw ServiceError.unreachable("the connection dropped") }
        let first = Task { await pane.load() }
        for _ in 0..<2000 where mac.pageReads == reads { await Task.yield() }
        mac.onItsWay = nil
        await pane.load()
        gate.continuation.yield()
        await first.value
        XCTAssertNil(pane.problem)
        mac.onItsWay = { throw ServiceError.unreachable("the connection dropped") }
        await pane.load()
        XCTAssertNotNil(pane.problem, "control: a read that fails now says so")
    }

    /// "yes" is in the conversation; then T; "yes" once more, and it does not go
    /// in. T is taken back: the first "yes" must not stand for the second.
    func testHisFailedMessage_IsNotTakenForAnOlderEqualOne_WhenWhatStoodBetweenGoes() async {
        for byEvent in [true, false] {
            let mac = StubMac()
            let yes = Message(id: "yes", at: "1970-01-01T00:00:00Z", kind: .nelson, text: "yes", footer: nil, tool: nil)
            let was = Conversation(session: "s", messages: [entry("a"), yes, entry("taken")], startReached: true, before: 0)
            mac.pages = [was]
            let pane = await opened(mac)
            mac.answer = { SendResult(verdict: "refused", words: "eng1 is not running") }
            await pane.send("yes")
            if byEvent { pane.apply(takenBack(["taken"])) }
            mac.pages = [Conversation(session: "s", messages: [entry("a"), yes, entry("next")], startReached: true, before: 0)]
            await pane.load()
            XCTAssertEqual(pane.messages.map(\.text), ["text of a", "yes", "text of next", "yes"], byEvent ? "by the event" : "by the page")
            XCTAssertNotNil(pane.sent(pane.messages.last!.id)?.again, "his failed message is gone, as if delivered")
        }
    }

    /// What comes in while the page is on its way is newer than the page.
    func testAnEntryThatComesWhileThePageIsRead_Stays() async {
        let mac = StubMac()
        mac.pages = [page(["a", "b"])]
        let pane = await opened(mac)
        let new = FeedEvent.transcript(rig: "rig-a", pane: "eng1", message: entry("new"))
        mac.onItsWay = { await MainActor.run { pane.apply(new) } }
        await pane.load()
        XCTAssertEqual(pane.messages.map(\.id), ["a", "b", "new"])
    }

    /// An initech that knows no rewind still has the message on its page and sends no event.
    func testWithAnOlderInitech_TheMessageStays() async {
        let mac = StubMac()
        mac.pages = [page(["a", "taken"])]
        let pane = await opened(mac)
        mac.pages = [page(["a", "taken", "next"])]
        pane.apply(.transcript(rig: "rig-a", pane: "eng1", message: entry("next")))
        await pane.load()
        XCTAssertEqual(pane.messages.map(\.id), ["a", "taken", "next"])
    }

    // MARK: his own

    /// He took "go on" back on the Mac; the "go on" he sent from the phone, and the one that failed, are his.
    func testHisOwnUnsentMessages_NeverGo_WithTheSameTextToo() async throws {
        let mac = StubMac()
        mac.pages = [page(["a"])]
        let pane = await opened(mac)
        mac.answer = { SendResult(verdict: "refused", words: "eng1 is not running") }
        await pane.send("go on")
        mac.answer = { SendResult(verdict: "held", words: "it waits for the dialog") }
        await pane.send("and then")
        let his = pane.messages.map(\.id).filter { $0.hasPrefix("local-") }
        XCTAssertEqual(his.count, 2, "control")
        pane.apply(.transcript(rig: "rig-a", pane: "eng1", message: Message(id: "taken", at: "1960-01-01T00:00:00Z", kind: .nelson, text: "go on", footer: nil, tool: nil)))
        XCTAssertEqual(pane.messages.count, 4, "control: typed on the Mac long before, so not his copy's entry")
        pane.apply(takenBack(["taken"] + his))
        XCTAssertEqual(pane.messages.map(\.id), ["a"] + his)
        await pane.load()
        XCTAssertEqual(pane.messages.map(\.id), ["a"] + his, "a page read again took them")
        XCTAssertNotNil(pane.sent(his[0])?.again)
    }
}

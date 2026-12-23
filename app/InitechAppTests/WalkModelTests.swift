import XCTest
@testable import InitechApp
@testable import InitechCore

/// StubMac is the Mac in memory: what the service holds, changed by the test,
/// with a switch for each way a read can go wrong. It opens no socket.
final class StubMac: Service, BlockersSource, ProgressSource, @unchecked Sendable {
    var held: [Pin] = []
    var rigsNow: [RigStatus] = []
    var pages: [Conversation] = [] // newest first
    var waitingNow: [RigBlockers] = []
    var down: Error?
    private(set) var statusReads = 0, blockerReads = 0
    /// holdStatus keeps every status read waiting until let(go:) is called.
    var holdStatus = false
    private var waiting: [CheckedContinuation<Void, Never>] = []
    private let events = AsyncStream<FeedEvent>.makeStream()

    func emit(_ e: FeedEvent) { events.continuation.yield(e) }
    func letGo() { holdStatus = false; waiting.forEach { $0.resume() }; waiting = [] }

    private func up() throws { if let down { throw down } }
    func rigs() async throws -> [RigInfo] { [] }
    func status() async throws -> StatusReply {
        statusReads += 1
        if holdStatus { await withCheckedContinuation { waiting.append($0) } }
        try up()
        return StatusReply(rigs: rigsNow)
    }
    func pins() async throws -> [Pin] { try up(); return held }
    /// versioned is a service that names the version of the list; between runs
    /// before each save, as another device would; lostAnswers stores and says nothing.
    var versioned = true
    var between: () -> Void = {}
    var lostAnswers = 0
    private(set) var saves: [String?] = []
    private var version: String { held.map { "\($0.rig)/\($0.pane)=\($0.name)" }.joined(separator: ",") }
    func pinList() async throws -> PinList { try up(); return PinList(pins: held, version: versioned ? version : nil) }
    func savePins(_ pins: [Pin], ifVersion: String?) async throws {
        try up()
        between()
        saves.append(ifVersion)
        if let ifVersion, ifVersion != version { throw ServiceError.status(412, "the pins changed on another device; read them again") }
        held = pins
        if lostAnswers > 0 { lostAnswers -= 1; throw ServiceError.unreachable("the connection dropped") }
    }
    func savePins(_ pins: [Pin]) async throws { try await savePins(pins, ifVersion: nil) }
    func conversation(rig: String, pane: String, before: Int64?, limit: Int) async throws -> Conversation {
        try up()
        return before == nil ? pages[0] : pages[pages.firstIndex { $0.before == before }! + 1]
    }
    /// answer is what a send gets; sentTexts is every text that reached the Mac.
    var answer: () async throws -> SendResult = { SendResult(verdict: "delivered", words: "") }
    private(set) var sentTexts: [String] = []
    func send(rig: String, pane: String, text: String) async throws -> SendResult { sentTexts.append(text); return try await answer() }
    func key(rig: String, pane: String, key: PaneKey) async throws -> SendResult { SendResult(verdict: "delivered", words: "") }
    private(set) var feeds = 0
    func feed() -> AsyncStream<FeedEvent> { feeds += 1; return events.stream }
    func blockers() async throws -> [RigBlockers] { blockerReads += 1; try up(); return waitingNow }
    func progress() async throws -> [ProgressReport] { try up(); return [] }
}

/// WalkModelTests holds what the walk of 2026-12-23 taught the models: each
/// test is a glitch a person met on a screen.
@MainActor
final class WalkModelTests: XCTestCase {
    private func agent(_ role: String, _ state: String = "idle", banner: String = "none") -> AgentStatus {
        AgentStatus(role: role, state: state, alive: true, beads: nil, contextPercent: 10, banner: banner, screen: nil)
    }
    private func rig(_ name: String, _ agents: [AgentStatus], error: String? = nil) -> RigStatus {
        var r = RigStatus(rig: name, root: "/work/\(name)", readAt: nil, agents: agents)
        r.error = error
        return r
    }
    private func pin(_ pane: String, _ order: Int) -> Pin { Pin(rig: "rig-a", pane: pane, name: pane, order: order) }
    private func said(_ id: String) -> Message { Message(id: id, at: nil, kind: .agent, text: id, footer: nil, tool: nil) }
    private let unreadable = DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "SECRET-DEBUG"))

    /// settle lets the tasks a feed event started run, without a clock.
    private func settle(until done: () -> Bool) async {
        for _ in 0..<2000 where !done() { await Task.yield() }
    }

    // MARK: his pins are never erased

    func testAnEditOfThePins_KeepsAPinMadeOnAnotherDevice() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        let home = HomeModel(service: mac)
        await home.reload()
        mac.held.append(pin("made on the iPad", 2))
        await home.rename(PaneRef(rig: "rig-a", pane: "eng1"), to: "One")
        XCTAssertEqual(mac.held.map(\.name), ["One", "eng2", "made on the iPad"])
        mac.held.append(pin("and another", 3))
        await home.unpin(PaneRef(rig: "rig-a", pane: "eng2"))
        XCTAssertEqual(mac.held.map(\.name), ["One", "made on the iPad", "and another"])
        XCTAssertEqual(home.rows.map(\.name), mac.held.map(\.name), "the screen shows what is stored")
        mac.held.append(pin("a third", 3))
        await home.move(from: IndexSet(integer: 0), to: home.rows.count)
        XCTAssertEqual(mac.held.map(\.name), ["made on the iPad", "and another", "One", "a third"])
    }

    func testPinning_WhenThePinsWereNeverRead_ErasesNothing() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        mac.rigsNow = [rig("rig-a", [agent("eng9")])]
        mac.down = ServiceError.unreachable("it could not be reached")
        let home = HomeModel(service: mac)
        await home.reload()
        mac.down = nil
        await home.apply(.stuck(rig: "rig-a", pane: "eng9", reason: "x")) // status is read again, the pins are not
        XCTAssertEqual(home.rigPanes.map(\.rig), ["rig-a"], "the Rigs screen lists the pane, so he can pin it")
        await home.pin(PaneRef(rig: "rig-a", pane: "eng9"))
        XCTAssertEqual(mac.held.map(\.pane), ["eng1", "eng2", "eng9"])
    }

    func testTwoEditsAtOnce_BothAreStored() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        let home = HomeModel(service: mac)
        await home.reload()
        async let one: Void = home.rename(PaneRef(rig: "rig-a", pane: "eng1"), to: "One")
        async let two: Void = home.unpin(PaneRef(rig: "rig-a", pane: "eng2"))
        async let three: Void = home.pin(PaneRef(rig: "rig-a", pane: "eng3"))
        _ = await (one, two, three)
        XCTAssertEqual(mac.held.map(\.name), ["One", "eng3"])
    }

    func testAnOrderThatIsNotStored_GoesBack() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        let home = HomeModel(service: mac)
        await home.reload()
        mac.down = ServiceError.unreachable("this device is offline")
        await home.move(from: IndexSet(integer: 0), to: 2)
        XCTAssertEqual(home.rows.map(\.name), ["eng1", "eng2"])
    }

    func testAnEditWhoseReadFails_StoresNothing() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0)]
        let home = HomeModel(service: mac)
        await home.reload()
        mac.down = ServiceError.unreachable("this device is offline")
        await home.unpin(PaneRef(rig: "rig-a", pane: "eng1"))
        XCTAssertEqual(mac.held.map(\.pane), ["eng1"])
        XCTAssertEqual(home.rows.map(\.name), ["eng1"], "the row left the screen though it is still stored")
        XCTAssertNotNil(home.problem)
    }

    // MARK: plain words

    func testAnAnswerTheAppCannotRead_IsPlainOnEveryScreen() async {
        let mac = StubMac()
        mac.down = unreadable
        let home = HomeModel(service: mac), pane = PaneModel(service: mac, ref: PaneRef(rig: "rig-a", pane: "eng1"))
        let waiting = BlockersModel(source: mac), progress = ProgressModel(source: mac)
        await home.reload(); await pane.load(); await waiting.reload(); await progress.reload()
        for line in [home.problem, pane.problem, waiting.problem, progress.problem] {
            let line = line ?? "nothing"
            XCTAssertTrue(line.contains("cannot read"), line)
            XCTAssertFalse(line.contains("SECRET") || line.contains("Decoding") || line.contains("codingPath"), line)
        }
    }

    // MARK: a connection that comes back

    func testWhenTheConnectionIsBack_AScreenInTroubleReadsAgain() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0)]
        mac.rigsNow = [rig("rig-a", [agent("eng1")])]
        mac.pages = [Conversation(session: "s", messages: [said("m1")], startReached: true, before: 0)]
        mac.down = ServiceError.unreachable("it could not be reached")
        let home = HomeModel(service: mac), pane = PaneModel(service: mac, ref: PaneRef(rig: "rig-a", pane: "eng1"))
        let waiting = BlockersModel(source: mac), progress = ProgressModel(source: mac)
        await home.reload(); await pane.load(); await waiting.reload(); await progress.reload()
        XCTAssertNotNil(home.problem)
        mac.down = nil
        await home.apply(.back); await waiting.apply(.back); await progress.apply(.back)
        pane.apply(.back)
        await settle { pane.problem == nil }
        XCTAssertNil(home.problem); XCTAssertNil(waiting.problem); XCTAssertNil(progress.problem); XCTAssertNil(pane.problem)
        XCTAssertEqual(home.rows.map(\.stateLabel), ["idle"])
        XCTAssertEqual(pane.messages.map(\.id), ["m1"])
        let reads = mac.statusReads
        await home.apply(.back)
        XCTAssertEqual(mac.statusReads, reads, "a screen with no trouble read everything again for nothing")
    }

    // MARK: a rig that could not be read

    func testARigThatCouldNotBeRead_DoesNotShowItsPanesAsStopped() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0)]
        mac.rigsNow = [rig("rig-a", [agent("eng1", "running")])]
        let home = HomeModel(service: mac)
        await home.reload()
        mac.rigsNow = [rig("rig-a", [], error: "initech status: timed out")]
        await home.reload()
        XCTAssertEqual(home.rows.map(\.gone), [false])
        XCTAssertEqual(home.rows.map(\.stateLabel), ["working"])
    }

    // MARK: a pane

    func testTheOlderPagesLine_LeavesOnceAPageIsRead() async {
        let mac = StubMac()
        mac.pages = [Conversation(session: "s", messages: [said("m2")], startReached: false, before: 5),
                     Conversation(session: "s", messages: [said("m1")], startReached: true, before: 0)]
        let pane = PaneModel(service: mac, ref: PaneRef(rig: "rig-a", pane: "eng1"))
        await pane.load()
        mac.down = ServiceError.unreachable("it could not be reached")
        await pane.loadOlder()
        XCTAssertNotNil(pane.problem)
        mac.down = nil
        await pane.loadOlder()
        XCTAssertEqual(pane.messages.map(\.id), ["m1", "m2"])
        XCTAssertNil(pane.problem)
    }

    // MARK: a busy rig on a slow connection

    func testAPaneState_ShowsAtOnce_ThoughAReadIsStillWaiting() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        mac.rigsNow = [rig("rig-a", [agent("eng1"), agent("eng2")])]
        let home = HomeModel(service: mac)
        await home.reload()
        home.startFeed()
        defer { mac.letGo(); home.stopFeed() }
        mac.holdStatus = true
        mac.emit(.paneState(rig: "rig-a", pane: "eng1", from: "idle", to: "waiting", banner: "dialog")) // asks for a status read
        await settle { mac.statusReads == 2 }
        mac.emit(.paneState(rig: "rig-a", pane: "eng2", from: "idle", to: "running", banner: "none"))
        await settle { home.rows[1].stateLabel == "working" }
        XCTAssertEqual(home.rows.map(\.stateLabel), ["dialog", "working"])
    }

    /// The answer on its way was read before the event: it must not put the old state back.
    /// The count beside a rig's name is of panes that were read: a rig that
    /// could not be read has no count, not none.
    func testARigThatCouldNotBeRead_HasNoCountOfPanes() async {
        let mac = StubMac()
        mac.rigsNow = [rig("rig-a", [], error: "initech status: context deadline exceeded"), rig("rig-b", [])]
        let home = HomeModel(service: mac)
        await home.reload()
        XCTAssertNil(home.paneCount("rig-a"))
        XCTAssertEqual(home.paneCount("rig-b"), 0)
        mac.rigsNow = [rig("rig-a", [agent("eng1"), agent("eng2")])]
        await home.reload()
        XCTAssertEqual(home.paneCount("rig-a"), 2)
        mac.rigsNow = [rig("rig-a", [], error: "initech status: context deadline exceeded")]
        await home.reload()
        XCTAssertEqual(home.paneCount("rig-a"), 2, "the panes last seen are kept, and so is their count")
    }

    /// Before the first answer, and after one that failed, nothing is known of any rig.
    func testBeforeTheFirstAnswer_NoRigIsSaidToBeMissing() async {
        let mac = StubMac()
        let home = HomeModel(service: mac)
        XCTAssertFalse(home.rigsLoaded)
        mac.down = ServiceError.unreachable("this device is offline")
        await home.reload()
        XCTAssertFalse(home.rigsLoaded, "a Mac that did not answer has no rigs to speak of")
        XCTAssertNotNil(home.problem)
        mac.down = nil
        await home.reload()
        XCTAssertTrue(home.rigsLoaded, "control: an answer with no rig is an answer")
    }

    /// A rig the service could not read at the first look after an unlock says
    /// nothing about its panes: the kept one is not "no longer running".
    func testARigThatCouldNotBeRead_DoesNotSayItsPaneStopped() async {
        let mac = StubMac()
        mac.rigsNow = [rig("rig-a", [], error: "initech status: context deadline exceeded"), rig("rig-b", [agent("eng1")])]
        mac.held = [pin("eng1", 0), Pin(rig: "rig-b", pane: "eng2", name: "eng2", order: 1)]
        let home = HomeModel(service: mac)
        let kept = PaneRef(rig: "rig-a", pane: "eng1")
        XCTAssertTrue(home.mayRun(kept), "nothing is known yet")
        await home.reload()
        XCTAssertTrue(home.mayRun(kept))
        XCTAssertEqual(home.rows.map(\.gone), [false, true], "only the pane that was looked for and not found is not running")
        XCTAssertEqual(home.row(for: kept)?.stateLabel, "unknown")
        XCTAssertTrue(home.mayRun(PaneRef(rig: "rig-b", pane: "eng1")))
        XCTAssertFalse(home.mayRun(PaneRef(rig: "rig-b", pane: "eng3")), "read, and not there")
        XCTAssertFalse(home.mayRun(PaneRef(rig: "rig-z", pane: "eng1")), "no such rig runs")
    }

    /// The header names the engine and model of the open pane, and follows a
    /// change of model while it stays open; an older initech names none.
    func testTheEngineAndModel_FollowTheOpenPane() async {
        let mac = StubMac()
        var now = agent("eng1")
        mac.held = [pin("eng1", 0)]
        mac.rigsNow = [rig("rig-a", [now])]
        let home = HomeModel(service: mac, wait: { _ in try await Task.sleep(for: .seconds(3600)) })
        await home.reload()
        let eng1 = PaneRef(rig: "rig-a", pane: "eng1")
        home.open(eng1)
        XCTAssertNil(home.row(for: eng1)?.engine)
        for model in ["claude-opus-5-6", "claude-haiku-5-5"] {
            now.engine = "claude"
            now.account = .init(model: model)
            mac.rigsNow = [rig("rig-a", [now])]
            await home.apply(.transcript(rig: "rig-a", pane: "eng1", message: said("m-\(model)")))
            XCTAssertEqual(home.row(for: eng1)?.engine, EngineWord(engine: "claude", model: model))
        }
        home.stopFeed()
    }

    // MARK: a pane's strip and unsent text, told by the feed

    private func quiet(_ mac: StubMac) async -> (HomeModel, PaneRef) {
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        mac.rigsNow = [rig("rig-a", [agent("eng1", "pending"), agent("eng2")])]
        let home = HomeModel(service: mac, wait: { _ in try await Task.sleep(for: .seconds(3600)) })
        await home.reload()
        let eng1 = PaneRef(rig: "rig-a", pane: "eng1")
        home.open(eng1)
        return (home, eng1)
    }

    /// Set, changed and cleared on a quiet pane: the event alone shows it, with no read.
    func testAStripAndAnUnsentText_FollowTheEventAlone() async {
        let mac = StubMac()
        let (home, eng1) = await quiet(mac)
        let reads = mac.statusReads
        for (strip, draft) in [(["#1 Release?"], ""), (["#1 Release?", "#2 Order?"], "loo"), ([], "looks good"), ([], "")] {
            await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: strip, draft: draft))
            XCTAssertEqual(home.row(for: eng1)?.strip, strip)
            XCTAssertEqual(home.row(for: eng1)?.draft, draft)
        }
        await home.apply(.paneText(rig: "rig-a", pane: "eng2", strip: ["#1 other"], draft: nil))
        XCTAssertEqual(home.row(for: eng1)?.strip, [], "another pane's strip shows here")
        await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: nil, draft: nil))
        XCTAssertEqual(home.row(for: eng1)?.strip, [])
        XCTAssertNil(home.row(for: eng1)?.draft, "not known is not empty")
        XCTAssertEqual(mac.statusReads, reads, "the event carries it all: nothing is read")
        home.stopFeed()
    }

    /// What he sees under the conversation. The state comes from a poll every
    /// thirty seconds, so where the text is told it does not wait for it, neither
    /// to come nor to go.
    func testTheUnsentBand_ComesAndGoesWithTheText_NotWithTheLaterState() async {
        let mac = StubMac()
        let (home, eng1) = await quiet(mac)
        func band() -> PaneRow.Band? { home.row(for: eng1)?.band }
        await home.apply(.paneState(rig: "rig-a", pane: "eng1", from: "pending", to: "idle", banner: "none"))
        XCTAssertEqual(band(), PaneRow.Band.none)
        await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: [], draft: "looks good\nland it"))
        XCTAssertEqual(band(), .unsent(["looks good", "land it"]), "the state has not said pending yet")
        await home.apply(.paneState(rig: "rig-a", pane: "eng1", from: "idle", to: "running", banner: "none"))
        XCTAssertEqual(band(), .unsent(["looks good", "land it"]), "a change of state took the text away")
        await home.apply(.paneState(rig: "rig-a", pane: "eng1", from: "running", to: "pending", banner: "none"))
        await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: [], draft: ""))
        XCTAssertEqual(band(), PaneRow.Band.none, "the box is empty; the state says so only later")
        home.stopFeed()
    }

    /// The band by what is known: at a dialog the screen; an unsent text whole,
    /// or cut from the screen by an older service; else nothing.
    func testTheBand_ByWhatIsKnown() {
        let rule = String(repeating: "─", count: 40)
        let screen = ["done", rule, "❯ half a text", rule]
        func band(_ state: String?, _ banner: String = "none", _ draft: String? = nil, told: Bool = false, _ lines: [String]? = nil) -> PaneRow.Band {
            PaneRow(ref: PaneRef(rig: "r", pane: "p"), name: "p", state: state, banner: banner, screen: lines, draft: draft, textTold: told, gone: false).band
        }
        XCTAssertEqual(band("waiting", "permission_prompt", "x", told: true, screen), .screen(screen), "a question comes first")
        XCTAssertEqual(band("waiting", "none", nil, screen), .screen(screen))
        XCTAssertEqual(band("pending", "none", "whole text", screen), .unsent(["whole text"]))
        XCTAssertEqual(band("pending", "none", nil, screen), .unsent(["half a text"]), "an older service: cut from the screen")
        XCTAssertEqual(band("pending", "none", nil, told: true, screen), .unsent(["half a text"]), "told as not known")
        XCTAssertEqual(band("pending", "none", nil, ["no box here"]), .screen(["no box here"]), "never a wrong cut")
        XCTAssertEqual(band("idle", "none", "left over", screen), PaneRow.Band.none, "an older service: only while it is pending")
        XCTAssertEqual(band("idle"), PaneRow.Band.none)
    }

    /// The reads that stood in for the event stop once it is known to come, and
    /// start again with a new connection, which may be to an older service.
    func testTheReadsForTheStrip_StopWhereTheEventComes_AndStayWhereItDoesNot() async {
        let mac = StubMac()
        let (home, _) = await quiet(mac)
        func speaks(_ id: String) async -> Int {
            let before = mac.statusReads
            await home.apply(.transcript(rig: "rig-a", pane: "eng1", message: said(id)))
            return mac.statusReads - before
        }
        let older = await speaks("m1")
        XCTAssertEqual(older, 1, "an older service: read as today")
        await home.apply(.paneText(rig: "rig-a", pane: "eng2", strip: [], draft: nil))
        let newer = await speaks("m2")
        XCTAssertEqual(newer, 0, "the event is known to come, and it was read all the same")
        await home.apply(.back)
        let again = await speaks("m3")
        XCTAssertEqual(again, 1, "a new connection may be to an older service")
        home.stopFeed()
    }

    /// Without those reads the model still follows: the open pane's change of state is the sign to look.
    func testTheModel_FollowsWhereTheEventComes() async {
        let mac = StubMac()
        let (home, eng1) = await quiet(mac)
        await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: [], draft: ""))
        var now = agent("eng1")
        (now.engine, now.account) = ("claude", .init(model: "claude-haiku-5-5"))
        mac.rigsNow = [rig("rig-a", [now, agent("eng2")])]
        let reads = mac.statusReads
        await home.apply(.paneState(rig: "rig-a", pane: "eng2", from: "idle", to: "running", banner: "none"))
        XCTAssertEqual(mac.statusReads, reads, "a pane that is not open costs no read")
        await home.apply(.paneState(rig: "rig-a", pane: "eng1", from: "pending", to: "idle", banner: "none"))
        XCTAssertEqual(home.row(for: eng1)?.engine?.model, "haiku-5-5")
        home.stopFeed()
    }

    /// A pane whose state flaps costs one read at once and then one in ten
    /// seconds, the last of them after the last change. A pane he has left, and
    /// a feed that is stopped (the lock), cost none.
    func testAStateThatFlaps_IsReadOnceInTenSeconds_AndOnceAfterTheLastChange() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        mac.rigsNow = [rig("rig-a", [agent("eng1"), agent("eng2")])]
        let clock = AsyncStream<Void>.makeStream()
        var waits: [Duration] = []
        let home = HomeModel(service: mac, wait: { d in
            await MainActor.run { waits.append(d) }
            for await _ in clock.stream { return }
            throw CancellationError()
        })
        await home.reload()
        home.open(PaneRef(rig: "rig-a", pane: "eng1"))
        await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: [], draft: ""))
        let start = mac.statusReads
        func flap(_ n: Int) async {
            for i in 0..<n { await home.apply(.paneState(rig: "rig-a", pane: "eng1", from: "x", to: i % 2 == 0 ? "running" : "idle", banner: "none")) }
        }
        await flap(6)
        await settle { waits.count == 1 }
        XCTAssertEqual(mac.statusReads - start, 1, "one at once, however often it changes")
        XCTAssertEqual(waits, [.seconds(10)])
        clock.continuation.yield()
        await settle { waits.count == 2 }
        XCTAssertEqual(mac.statusReads - start, 2, "one after the last change")
        clock.continuation.yield()
        for _ in 0..<200 { await Task.yield() }
        XCTAssertEqual(mac.statusReads - start, 2, "nothing changed since: nothing is read")

        await flap(2) // reads at once, and owes one
        await settle { waits.count == 3 }
        home.selection = nil // he goes back
        clock.continuation.yield()
        for _ in 0..<200 { await Task.yield() }
        XCTAssertEqual(mac.statusReads - start, 3, "the pane is closed")

        home.open(PaneRef(rig: "rig-a", pane: "eng1"))
        await flap(2)
        await settle { waits.count == 4 }
        home.stopFeed() // the lock
        clock.continuation.yield()
        for _ in 0..<200 { await Task.yield() }
        XCTAssertEqual(mac.statusReads - start, 4, "it read behind the lock")
    }

    /// A status answer that was on its way when the event came is older than it.
    func testAnOlderStatusAnswer_DoesNotUndoANewerText() async {
        let mac = StubMac()
        let (home, eng1) = await quiet(mac)
        mac.holdStatus = true
        let reads = mac.statusReads
        let read = Task { await home.apply(.stuck(rig: "rig-a", pane: "eng1", reason: "x")) }
        await settle { mac.statusReads == reads + 1 }
        await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: ["#1 new"], draft: "new"))
        mac.letGo()
        await read.value
        XCTAssertEqual(home.row(for: eng1)?.strip, ["#1 new"])
        XCTAssertEqual(home.row(for: eng1)?.draft, "new")
        home.stopFeed()
    }

    /// The service keeps a status for five seconds: one read after the event can
    /// still be from before it. What was told stands, until the connection is a new one.
    func testAStatusFromBeforeTheEvent_ReadAfterIt_DoesNotUndoIt() async {
        let mac = StubMac()
        let (home, eng1) = await quiet(mac)
        await home.apply(.paneText(rig: "rig-a", pane: "eng1", strip: ["#1 new"], draft: "new"))
        var old = agent("eng1")
        (old.strip, old.draft) = (["#1 old"], "old")
        mac.rigsNow = [rig("rig-a", [old, agent("eng2")])]
        await home.reload()
        XCTAssertEqual(home.row(for: eng1)?.strip, ["#1 new"])
        XCTAssertEqual(home.row(for: eng1)?.draft, "new")
        await home.apply(.back)
        await home.reload()
        XCTAssertEqual(home.row(for: eng1)?.strip, ["#1 old"], "a new connection: the status is all that is known")
        home.stopFeed()
    }

    // MARK: pins from two devices

    private func twoPins(_ mac: StubMac) async -> HomeModel {
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        let home = HomeModel(service: mac)
        await home.reload()
        return home
    }
    private func other(_ mac: StubMac, times: Int, _ change: @escaping (Int) -> PinEdit) {
        var n = 0
        mac.between = { [unowned mac] in if n < times { n += 1; mac.held = change(n).applied(to: mac.held) } }
    }

    /// Another device stores between my read and my save, once or twice: both changes stand.
    func testASaveThatMeetsAnotherDevices_IsMadeAgainOnItsList() async {
        for times in [1, 2] {
            let mac = StubMac()
            let home = await twoPins(mac)
            other(mac, times: times) { .pin(rig: "rig-b", pane: "eng\($0)") }
            await home.pin(PaneRef(rig: "rig-a", pane: "eng9"))
            XCTAssertEqual(mac.held.map(\.pane), ["eng1", "eng2"] + (1...times).map { "eng\($0)" } + ["eng9"], "\(times)")
            XCTAssertEqual(home.rows.map(\.name), mac.held.map(\.name))
            XCTAssertNil(home.problem)
            XCTAssertEqual(mac.saves.count, times + 1)
        }
    }

    /// Three times in a row: nothing of mine is stored, he is told, and the Mac's list shows.
    func testAfterThreeTries_HeIsTold_AndTheMacsListShows() async {
        for moves in [false, true] {
            let mac = StubMac()
            let home = await twoPins(mac)
            other(mac, times: 99) { .pin(rig: "rig-b", pane: "eng\($0)") }
            if moves { await home.move(from: IndexSet(integer: 0), to: 2) } else { await home.pin(PaneRef(rig: "rig-a", pane: "eng9")) }
            XCTAssertEqual(mac.saves.count, 3)
            XCTAssertEqual(home.problem, "The pins kept changing on another device. Your change was not stored.")
            XCTAssertEqual(home.pins.map(\.pane), mac.held.map(\.pane), "a list that is not stored shows")
            XCTAssertFalse(mac.held.contains { $0.pane == "eng9" })
        }
    }

    func testTheSameChangeOnBothDevices_IsMadeOnce() async {
        let mac = StubMac()
        let home = await twoPins(mac)
        other(mac, times: 1) { _ in .pin(rig: "rig-a", pane: "eng9") }
        await home.pin(PaneRef(rig: "rig-a", pane: "eng9"))
        XCTAssertEqual(mac.held.map(\.pane), ["eng1", "eng2", "eng9"])
        XCTAssertEqual(mac.saves.count, 1, "it was there already: nothing to store")
        XCTAssertNil(home.problem)
        other(mac, times: 1) { _ in .unpin(rig: "rig-a", pane: "eng9") }
        await home.unpin(PaneRef(rig: "rig-a", pane: "eng9"))
        XCTAssertEqual(mac.held.map(\.pane), ["eng1", "eng2"])
        XCTAssertNil(home.problem)
    }

    /// A rename that meets the pane's removal does not bring it back.
    func testARenameThatMeetsARemoval_LeavesItRemoved() async {
        let mac = StubMac()
        let home = await twoPins(mac)
        other(mac, times: 1) { _ in .unpin(rig: "rig-a", pane: "eng2") }
        await home.rename(PaneRef(rig: "rig-a", pane: "eng2"), to: "Two")
        XCTAssertEqual(mac.held.map(\.pane), ["eng1"])
        XCTAssertEqual(home.rows.map(\.ref.pane), ["eng1"])
    }

    /// The Mac stored it and the answer was lost: doing it again does nothing.
    func testASaveWhoseAnswerWasLost_IsNotMadeTwice() async {
        let mac = StubMac()
        let home = await twoPins(mac)
        mac.lostAnswers = 1
        await home.pin(PaneRef(rig: "rig-a", pane: "eng9"))
        XCTAssertNotNil(home.problem, "no answer is said as that")
        await home.pin(PaneRef(rig: "rig-a", pane: "eng9"))
        XCTAssertEqual(mac.held.map(\.pane), ["eng1", "eng2", "eng9"])
        XCTAssertEqual(mac.saves.count, 1)
        XCTAssertNil(home.problem)
    }

    /// An older service names no version: saved as before, with none.
    func testAnOlderService_IsSavedToWithoutAVersion() async {
        let mac = StubMac()
        mac.versioned = false
        let home = await twoPins(mac)
        await home.pin(PaneRef(rig: "rig-a", pane: "eng9"))
        XCTAssertEqual(mac.saves, [nil])
        XCTAssertEqual(mac.held.map(\.pane), ["eng1", "eng2", "eng9"])
    }

    /// N5: the feed has no event for the list strip, so what the agent set while
    /// it worked is read when the open pane speaks, and once more after the
    /// service's own five seconds.
    func testTheStrip_ComesAndGoes_AsTheOpenPaneSpeaks() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0), pin("eng2", 1)]
        var quiet = agent("eng1"), asking = agent("eng1")
        quiet.strip = []; asking.strip = ["#1 Release tonight? Recommend yes"]
        mac.rigsNow = [rig("rig-a", [quiet, agent("eng2")])]
        let late = AsyncStream<Void>.makeStream()
        let home = HomeModel(service: mac, wait: { _ in for await _ in late.stream { return } })
        await home.reload()
        let eng1 = PaneRef(rig: "rig-a", pane: "eng1")
        home.open(eng1)
        mac.rigsNow = [rig("rig-a", [asking, agent("eng2")])]
        await home.apply(.transcript(rig: "rig-a", pane: "eng1", message: said("m1")))
        XCTAssertEqual(home.row(for: eng1)?.strip, ["#1 Release tonight? Recommend yes"])
        mac.rigsNow = [rig("rig-a", [quiet, agent("eng2")])]
        late.continuation.yield()
        await settle { home.row(for: eng1)?.strip.isEmpty == true }
        XCTAssertEqual(home.row(for: eng1)?.strip, [], "the strip was cleared and still shows")
        let reads = mac.statusReads
        await home.apply(.transcript(rig: "rig-a", pane: "eng2", message: said("m2")))
        XCTAssertEqual(mac.statusReads, reads, "a pane that is not open costs the Mac a read")
    }

    func testAnOlderStatusAnswer_DoesNotUndoANewerEvent() async {
        let mac = StubMac()
        mac.held = [pin("eng1", 0)]
        mac.rigsNow = [rig("rig-a", [agent("eng1", "idle")])]
        let home = HomeModel(service: mac)
        await home.reload()
        mac.holdStatus = true
        let read = Task { await home.apply(.stuck(rig: "rig-a", pane: "eng1", reason: "x")) }
        await settle { mac.statusReads == 2 }
        await home.apply(.paneState(rig: "rig-a", pane: "eng1", from: "idle", to: "running", banner: "none"))
        mac.letGo()
        await read.value
        XCTAssertEqual(home.rows.map(\.stateLabel), ["working"])
    }

    // MARK: Progress

    func testARepeatedFlag_HasItsOwnPlaceInTheList() throws {
        let json = #"[{"rig":"rig-a","prefix":"rga-w.","beads":null,"stuck_ids":["rga-w.1","rga-w.1"],"quiet":[{"id":"rga-w.2","owner":"eng1","wait":"2h"},{"id":"rga-w.2","owner":"eng1","wait":"2h"}]}]"#
        let rows = ProgressCard(try JSONDecoder.service.decode([ProgressReport].self, from: Data(json.utf8))[0]).offRows
        XCTAssertEqual(Set(rows).count, rows.count, "two rows of the list share an identity: \(rows)")
        XCTAssertEqual(rows.count, 2)
    }
}

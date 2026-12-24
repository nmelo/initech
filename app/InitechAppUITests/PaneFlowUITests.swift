import XCTest

/// PaneFlowUITests taps through the real app: pin from Rigs, rename, reorder,
/// open a pane and send. simctl has no tap, so this is how those taps get
/// driven at all.
///
/// With no environment they run against FixtureServer. Against a real
/// `initech app-serve`, app/scripts/live-ui-test.sh sets:
///   TEST_RUNNER_LIVE_PAIRING  the pairing link
///   TEST_RUNNER_LIVE_PANES    two panes of a running rig, "eng1,eng2"; the
///                             first takes the send and the prompts
///   TEST_RUNNER_SHOT_DIR      where the test asks the script for a prompt:
///                             it writes prompt-<key>.need, and prompt-<key>.pressed
///                             once the key is pressed, so the script can check
///                             the effect in the rig
final class PaneFlowUITests: XCTestCase {
    private var server: FixtureServer?
    private var link = ""
    private var paneA = "eng1"
    private var paneB = "eng2"
    private var dir = ""
    private var app: XCUIApplication!

    /// A live pane's state reaches the app on the service's 30 s poll.
    private var stateTimeout: TimeInterval { server == nil ? 90 : 10 }

    private static let promptLines = ["Do you want to create hello.txt?", "❯ 1. Yes", "  2. No"]

    override func setUp() async throws {
        continueAfterFailure = false
        let env = ProcessInfo.processInfo.environment
        if let live = env["LIVE_PAIRING"], !live.isEmpty {
            link = live
            let panes = (env["LIVE_PANES"] ?? "").split(separator: ",").map(String.init)
            guard panes.count == 2 else { throw XCTSkip("TEST_RUNNER_LIVE_PANES needs two panes") }
            (paneA, paneB) = (panes[0], panes[1])
            dir = env["SHOT_DIR"] ?? ""
            return
        }
        let s = try FixtureServer()
        try await s.start()
        s.status = status(a: "idle", banner: "none", screen: nil)
        s.setTranscript(rig: "initech", pane: paneA,
                        (1...120).map { Message(id: "m\($0)", at: nil, kind: .agent, text: "entry \($0) of the transcript", footer: nil, tool: nil) },
                        pageSize: 50)
        server = s
        link = s.pairingURL
    }

    override func tearDown() {
        // Here, not in a defer: a test that fails is cut off, and its defer never runs.
        if usedTheList { listBack() }
        server?.stop()
    }

    private func status(a state: String, banner: String, screen: [String]?) -> StatusReply {
        StatusReply(rigs: [RigStatus(rig: "initech", root: "/r/initech", readAt: nil, agents: [
            AgentStatus(role: paneA, state: state, alive: true, beads: nil, contextPercent: 20, banner: banner, screen: screen),
            AgentStatus(role: paneB, state: "idle", alive: true, beads: nil, contextPercent: 30, banner: "none", screen: nil),
        ])])
    }

    // MARK: helpers

    private var probe: [String] = []
    /// What stands where when a tall one goes from above the last line, at the end:
    /// v0 the code as it is, v1 the mend; straight after opening, and after scrolling up and back.
    func testProbeTallGoes() throws {
        for v in [2] { for scrolled in [false, true] {
            let file = NSTemporaryDirectory() + "tall-\(v)-\(scrolled).txt"
            probe = ["-trace", file, "-variant", "\(v)"]
            server?.setTranscript(rig: "initech", pane: paneA, (1...120).map { Message(id: "m\($0)", at: nil, kind: .agent, text: "entry \($0) of the transcript", footer: nil, tool: nil) }, pageSize: 50)
            launch()
            if !scrolled { unpinAll(); pinFromRigs([paneA]) }
            row(paneA).tap()
            XCTAssertTrue(entry(120).waitForExistence(timeout: 15))
            Thread.sleep(forTimeInterval: 1)
            if scrolled {
                conversation.swipeDown(velocity: .slow)
                emit(1, from: 125)
                XCTAssertTrue(element("new below").waitForExistence(timeout: 10))
                element("new below").tap()
                Thread.sleep(forTimeInterval: 1)
            }
            let tall = (1...14).map { "- shelf \($0) is in place and carries its label" }.joined(separator: "\\n")
            server?.emit("transcript", #"{"rig":"initech","pane":"\#(paneA)","message":{"id":"tall","kind":"agent","text":"\#(tall)"}}"#)
            emit(1, from: 126)
            XCTAssertTrue(entry(126).waitForExistence(timeout: 10))
            Thread.sleep(forTimeInterval: 2)
            func read() -> [Substring] { ((try? String(contentsOfFile: file, encoding: .utf8)) ?? "no trace").split(separator: "\n") }
            let seen = read().count
            print("PROBE v\(v) scrolled \(scrolled) before under \(under(entry(126)))")
            for l in read().suffix(4) { print("PROBE v\(v) scrolled \(scrolled) before | \(l)") }
            server?.emit("taken_back", #"{"rig":"initech","pane":"\#(paneA)","ids":["tall"]}"#)
            Thread.sleep(forTimeInterval: 2)
            print("PROBE v\(v) scrolled \(scrolled) after under \(under(entry(126)))")
            for l in read()[min(seen, read().count)...].prefix(40) { print("PROBE v\(v) scrolled \(scrolled) after | \(l)") }
        } }
        probe = []
    }
    private func launch() {
        app = XCUIApplication()
        // The permission answer is given, as in the screenshot test: with none, iOS's own
        // question about notifications comes up on a fresh simulator and stays until answered,
        // and under it the app is not in front, so it stays on its lock screen.
        app.launchArguments = ["-uitest-pairing", link, "-uitest-push-permission", "allowed"] + probe
        app.launch()
        if !app.buttons["Rigs"].waitForExistence(timeout: 30) { XCTFail("home did not open. \(onScreen())") }
    }

    /// onScreen says what the app and iOS show, for a failure's message: a test
    /// that cannot find home says whether it met the lock screen, an alert of
    /// the app's or a question of iOS's.
    private func onScreen() -> String {
        let alert = XCUIApplication(bundleIdentifier: "com.apple.springboard").alerts.firstMatch
        let ios = alert.exists ? "iOS asks: \(alert.label). " : ""
        let words = (app.staticTexts.allElementsBoundByIndex + app.buttons.allElementsBoundByIndex).prefix(14).map { $0.label }
        return ios + "The app shows: " + words.filter { !$0.isEmpty }.joined(separator: " | ")
    }

    private func element(_ text: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", text)).firstMatch
    }

    /// row is a home row: every row's label ends "<pane> · <rig>".
    private func row(_ text: String) -> XCUIElement {
        app.descendants(matching: .any)
            .matching(NSPredicate(format: "label CONTAINS %@ AND label CONTAINS %@", text, " · ")).firstMatch
    }

    /// unpinAll empties the list, so a live run starts from a known place.
    private func unpinAll() {
        for _ in 0..<12 {
            let any = app.cells.containing(NSPredicate(format: "label CONTAINS %@", " · ")).firstMatch
            guard any.waitForExistence(timeout: 2) else { break }
            any.swipeLeft()
            guard app.buttons["Unpin"].waitForExistence(timeout: 3) else { break }
            app.buttons["Unpin"].tap()
            _ = any.waitForNonExistence(timeout: 3)
        }
        XCTAssertTrue(element("No pinned panes yet").waitForExistence(timeout: 10), "the list did not empty")
    }

    private func pinFromRigs(_ panes: [String]) {
        app.buttons["Rigs"].tap()
        for pane in panes {
            // A pane is pinned by sliding its row left, which shows the pin key.
            let line = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "\(pane) · ")).firstMatch
            XCTAssertTrue(line.waitForExistence(timeout: 10), "Rigs does not list \(pane)")
            // A short slide, which opens the row on its key. A far one (swipeLeft) pins at once,
            // and the key this waits for never shows.
            line.coordinate(withNormalizedOffset: CGVector(dx: 0.8, dy: 0.5))
                .press(forDuration: 0.05, thenDragTo: line.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)))
            let pin = app.buttons["Pin \(pane)"]
            XCTAssertTrue(pin.waitForExistence(timeout: 10), "sliding \(pane) left did not offer to pin it")
            pin.tap()
            XCTAssertTrue(pin.waitForNonExistence(timeout: 10), "\(pane) stayed unpinned in Rigs")
        }
        app.buttons["Pinned"].tap() // Rigs is a screen of the bottom bar, not a sheet: back to the list
    }

    private func rename(_ from: String, to: String) {
        let cell = row(from)
        XCTAssertTrue(cell.waitForExistence(timeout: 10), "no row for \(from)")
        cell.swipeLeft()
        XCTAssertTrue(app.buttons["Rename"].waitForExistence(timeout: 5))
        app.buttons["Rename"].tap()
        let field = app.textFields["Name"] // the app's own rename prompt, not a system alert
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: from.count) + to)
        app.buttons["Save"].tap()
        XCTAssertTrue(row(to).waitForExistence(timeout: 10), "the new name did not show")
    }

    private func assertAbove(_ upper: String, _ lower: String, _ why: String, line: UInt = #line) {
        XCTAssertTrue(row(upper).waitForExistence(timeout: 10), "no row for \(upper)", line: line)
        XCTAssertTrue(row(lower).waitForExistence(timeout: 10), "no row for \(lower)", line: line)
        XCTAssertLessThan(row(upper).frame.minY, row(lower).frame.minY, why, line: line)
    }

    private func touch(_ name: String) {
        guard !dir.isEmpty else { return }
        FileManager.default.createFile(atPath: "\(dir)/\(name)", contents: nil)
    }

    // MARK: the flows

    /// AC 2: pin from Rigs, rename and reorder by tap; a relaunch reads the
    /// same list back from the Mac.
    func testRigsPinRenameReorder_PersistOnTheMac() throws {
        launch()
        unpinAll()
        pinFromRigs([paneA, paneB])
        assertAbove(paneA, paneB, "pins keep the order they were pinned in")

        rename(paneA, to: "first name")
        rename(paneB, to: "second name")

        app.buttons["Edit"].tap()
        let handles = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Reorder"))
        XCTAssertTrue(handles.element(boundBy: 1).waitForExistence(timeout: 5), "no reorder handles in edit mode")
        handles.element(boundBy: 1).press(forDuration: 0.6, thenDragTo: handles.element(boundBy: 0))
        app.buttons["Done"].tap()
        assertAbove("second name", "first name", "the drag did not reorder the rows")

        if let server {
            XCTAssertEqual(server.pins.map(\.name), ["second name", "first name"], "the Mac does not hold the list")
            XCTAssertEqual(server.pins.map(\.order), [0, 1])
        }

        app.terminate()
        launch()
        assertAbove("second name", "first name", "a relaunch did not read the same list")
    }

    /// AC 3, AC 4: a pane opens from its row, scrolls back to its start (on the
    /// fixture, whose transcript has a known start) and a send shows its verdict.
    func testAPaneOpens_ScrollsBack_AndASendShowsItsVerdict() throws {
        launch()
        unpinAll()
        pinFromRigs([paneA])
        XCTAssertTrue(row(paneA).waitForExistence(timeout: 10))
        row(paneA).tap()

        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews.firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 15), "the pane did not open")

        if server != nil {
            XCTAssertTrue(element("entry 120 of the transcript").waitForExistence(timeout: 10), "the newest page did not show")
            let start = app.staticTexts["entry 1 of the transcript"]
            // Older entries load on a tap of "Show older messages" at the top: the
            // first tap brings in entries 21-70 above entry 71, which stays on screen.
            let older = app.buttons["Show older messages"]
            for _ in 0..<20 where !older.isHittable { conversation.swipeDown(velocity: .fast) }
            XCTAssertTrue(older.isHittable, "no Show older messages at the top")
            XCTAssertFalse(app.staticTexts["entry 70 of the transcript"].exists, "an older page came in before the tap")
            older.tap()
            XCTAssertTrue(olderPagesRead(1), "the tap brought no older page")
            for _ in 0..<10 where !start.exists {
                for _ in 0..<20 where !older.isHittable { conversation.swipeDown(velocity: .fast) }
                if older.exists { older.tap() }
                _ = start.waitForExistence(timeout: 3)
            }
            for _ in 0..<20 where !start.isHittable { conversation.swipeDown(velocity: .fast) }
            XCTAssertTrue(start.exists, "scrolling up did not reach the transcript start")

            // A new entry must not pull him away from what he is reading.
            server?.emit("transcript", #"{"rig":"initech","pane":"\#(paneA)","message":{"id":"m121","kind":"agent","text":"entry 121 of the transcript"}}"#)
            Thread.sleep(forTimeInterval: 2)
            XCTAssertTrue(start.isHittable, "a new entry scrolled him away from the start")
        }

        field.tap()
        let text = "say hello from the ui test"
        field.typeText(text)
        app.buttons["Send"].tap()
        XCTAssertTrue(element(text).waitForExistence(timeout: 10), "the sent message did not show")
        let verdict = app.descendants(matching: .any).matching(NSPredicate(
            format: "label == 'Delivered' OR label CONTAINS 'deferred to' OR label CONTAINS 'not delivered' OR label CONTAINS 'not confirmed'")).firstMatch
        XCTAssertTrue(verdict.waitForExistence(timeout: 30), "no verdict on the message")
        if server != nil { XCTAssertEqual(verdict.label, "Delivered") }
    }

    // MARK: keeping his place (fixture only: the entries come from the fixture's feed)

    private func entry(_ n: Int) -> XCUIElement { app.staticTexts["entry \(n) of the transcript"] }

    /// emit sends n new entries to paneA's conversation, numbered from first.
    private func emit(_ n: Int, from first: Int) {
        for i in first..<(first + n) {
            server?.emit("transcript", #"{"rig":"initech","pane":"\#(paneA)","message":{"id":"m\#(i)","kind":"agent","text":"entry \#(i) of the transcript"}}"#)
        }
    }

    /// olderPagesRead waits until the app has read n older pages and shown them.
    private func olderPagesRead(_ n: Int) -> Bool {
        let end = Date().addingTimeInterval(10)
        func read() -> Int { server?.requests.filter { $0.path.hasPrefix("/v1/conversation/") && $0.query["before"] != nil }.count ?? 0 }
        while read() < n && Date() < end { Thread.sleep(forTimeInterval: 0.1) }
        Thread.sleep(forTimeInterval: 0.5)
        return read() >= n
    }

    /// conversation is the open pane's scroll: the largest, since a list can sit
    /// beside it and the keyboard's suggestions are a scroll view too.
    private var conversation: XCUIElement {
        app.scrollViews.allElementsBoundByIndex.max { $0.frame.height * $0.frame.width < $1.frame.height * $1.frame.width } ?? app.scrollViews.firstMatch
    }

    /// topEntry is the first entry line on screen and where it sits.
    private func topEntry() -> (label: String, y: CGFloat)? {
        let top = conversation.frame.minY
        return app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH 'entry '")).allElementsBoundByIndex
            .filter { $0.isHittable && $0.frame.minY >= top }
            .map { ($0.label, $0.frame.minY) }
            .min { $0.1 < $1.1 }
    }

    /// openPaneA opens paneA on its newest entry, with paneB pinned as well
    /// when reopening is what the test does (see reopenPaneA).
    private func openPaneA(toReopen: Bool = false) throws {
        if toReopen {
            server?.setTranscript(rig: "initech", pane: paneB,
                                  [Message(id: "o1", at: nil, kind: .agent, text: "the other pane", footer: nil, tool: nil)],
                                  pageSize: 50)
        }
        launch()
        unpinAll()
        pinFromRigs(toReopen ? [paneA, paneB] : [paneA])
        XCTAssertTrue(row(paneA).waitForExistence(timeout: 10))
        row(paneA).tap()
        XCTAssertTrue(entry(120).waitForExistence(timeout: 15), "the pane did not open on its newest entry")
    }

    /// Two screens up, new entries leave the line he reads where it is and show
    /// "3 new below"; a tap goes to the bottom and clears it; at the bottom the
    /// view follows and no line shows.
    func testNewEntries_KeepHisPlace_AndSayNewBelow() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        conversation.swipeDown(velocity: .slow)
        conversation.swipeDown(velocity: .slow)
        let before = try XCTUnwrap(topEntry(), "no entry on screen two screens up")
        emit(3, from: 121)
        XCTAssertTrue(element("3 new below").waitForExistence(timeout: 10), "no new-below line")
        let after = try XCTUnwrap(topEntry())
        XCTAssertEqual(after.label, before.label, "the first line he was reading changed")
        XCTAssertEqual(after.y, before.y, accuracy: 4, "the line he was reading moved")
        XCTAssertFalse(entry(123).isHittable, "the view went to the new entries")

        element("3 new below").tap()
        XCTAssertTrue(entry(123).waitForExistence(timeout: 5))
        XCTAssertTrue(entry(123).isHittable, "the tap did not go to the bottom")
        XCTAssertFalse(element("new below").exists, "the line stayed after the tap")

        emit(1, from: 124)
        XCTAssertTrue(entry(124).waitForExistence(timeout: 10), "the entry did not arrive")
        Thread.sleep(forTimeInterval: 1)
        XCTAssertTrue(entry(124).isHittable, "at the bottom, the view did not follow")
        XCTAssertFalse(element("new below").exists, "a line showed at the bottom")
    }

    /// He takes a message back on the Mac with the pane open here: it goes with
    /// its reply, without a tap. At the end he stays at the end; further up the
    /// line he reads stays where it is, and the next message is still announced.
    func testAMessageTakenBackOnTheMac_GoesFromTheOpenPane_AndHisPlaceStays() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        func takenBack(_ ids: ClosedRange<Int>) {
            let list = ids.map { "\"m\($0)\"" }.joined(separator: ",")
            server?.emit("taken_back", #"{"rig":"initech","pane":"\#(paneA)","ids":[\#(list)]}"#)
        }
        emit(2, from: 121)
        XCTAssertTrue(entry(122).waitForExistence(timeout: 10))
        takenBack(121...122)
        XCTAssertTrue(entry(122).waitForNonExistence(timeout: 10), "what he took back is still there")
        XCTAssertFalse(entry(121).exists)
        emit(2, from: 123)
        XCTAssertTrue(entry(124).waitForExistence(timeout: 10))
        Thread.sleep(forTimeInterval: 1)
        XCTAssertTrue(entry(124).isHittable, "he was at the end and is not any more")
        XCTAssertTrue(entry(120).exists, "an entry he did not take back went too")

        conversation.swipeDown(velocity: .slow)
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1)
        let before = try XCTUnwrap(topEntry(), "no entry on screen further up")
        XCTAssertFalse(entry(124).isHittable, "control: he is still at the end")
        takenBack(123...124)
        emit(1, from: 125)
        XCTAssertTrue(element("new below").waitForExistence(timeout: 10), "nothing says that a message came after the one taken back")
        let after = try XCTUnwrap(topEntry())
        XCTAssertEqual(after.label, before.label, "the first line he was reading changed")
        XCTAssertEqual(after.y, before.y, accuracy: 4, "the line he was reading moved")
        element("new below").tap()
        XCTAssertTrue(entry(125).waitForExistence(timeout: 5))
        XCTAssertFalse(entry(124).exists, "what he took back is still there")

        // At the end, a tall one goes from above the last line, which stays: so does the room under it.
        let tall = (1...14).map { "- shelf \($0) is in place and carries its label" }.joined(separator: "\\n")
        server?.emit("transcript", #"{"rig":"initech","pane":"\#(paneA)","message":{"id":"tall","kind":"agent","text":"\#(tall)"}}"#)
        emit(1, from: 126)
        XCTAssertTrue(entry(126).waitForExistence(timeout: 10))
        Thread.sleep(forTimeInterval: 2)
        let room = under(entry(126))
        XCTAssertTrue(element("shelf 14 is in place").exists, "control: the tall one is not there")
        server?.emit("taken_back", #"{"rig":"initech","pane":"\#(paneA)","ids":["tall"]}"#)
        XCTAssertTrue(element("shelf 14 is in place").waitForNonExistence(timeout: 10))
        Thread.sleep(forTimeInterval: 1)
        XCTAssertEqual(under(entry(126)), room, accuracy: 4, "at the end, something went above him and he is not at the end")

        // It goes from above what he reads: the same line stays at the same height.
        emit(60, from: 127)
        XCTAssertTrue(entry(186).waitForExistence(timeout: 10))
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1)
        let reading = try XCTUnwrap(topEntry())
        let first = Int(reading.label.split(separator: " ")[1]) ?? 0
        XCTAssertGreaterThan(first, 130, "control: what goes must stand above him")
        takenBack((first - 4)...(first - 2))
        Thread.sleep(forTimeInterval: 2)
        let then = try XCTUnwrap(topEntry())
        XCTAssertEqual(then.label, reading.label, "what went above him moved him")
        XCTAssertEqual(then.y, reading.y, accuracy: 4, "what went above him moved him")
    }

    /// Scrolling back to the bottom by hand clears the line; a burst of 50 is
    /// one line with its count, and the view stays put.
    func testABurstOf50_IsOneLine_AndScrollingDownClearsIt() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        conversation.swipeDown(velocity: .slow)
        let before = try XCTUnwrap(topEntry())
        emit(50, from: 121)
        Thread.sleep(forTimeInterval: 3)
        XCTAssertTrue(element("50 new below").waitForExistence(timeout: 15), "no single line with the count")
        XCTAssertEqual(try XCTUnwrap(topEntry()).label, before.label, "the burst moved the view")
        for _ in 0..<30 where element("new below").exists { conversation.swipeUp(velocity: .fast) }
        XCTAssertFalse(element("new below").exists, "reaching the bottom by hand did not clear the line")
    }

    /// assertNotEditingTheList fails if the pane list is in edit mode, where a
    /// tap on a row lands on its Reorder control and opens nothing.
    private func assertNotEditingTheList() {
        let reorder = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Reorder'"))
        XCTAssertEqual(reorder.count, 0, "the pane list is in edit mode")
    }

    /// reopenPaneA closes paneA and opens it again, each way that happens. On
    /// iPhone the back button goes to the list. On iPad the list stays beside
    /// the pane and there is no back button: paneA closes when another pane
    /// opens, so paneB opens first and paneA has to be gone.
    private func reopenPaneA() {
        if UIDevice.current.userInterfaceIdiom == .pad {
            assertNotEditingTheList()
            row(paneB).tap()
            XCTAssertTrue(app.staticTexts["the other pane"].waitForExistence(timeout: 10), "the other pane did not open")
            XCTAssertFalse(entry(120).exists, "paneA did not leave")
        } else {
            app.buttons["BackButton"].tap() // the pane's own way back, "‹ pinned"
        }
        XCTAssertTrue(row(paneA).waitForExistence(timeout: 10))
        assertNotEditingTheList()
        row(paneA).tap()
    }

    /// A pane opened again is at the bottom before anything scrolls, and
    /// nothing has yet reported what is in view: the first new entry is
    /// followed and no line shows.
    func testAReopenedPane_FollowsTheFirstNewEntry() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA(toReopen: true)
        reopenPaneA()
        XCTAssertTrue(entry(120).waitForExistence(timeout: 15), "the reopened pane shows nothing")
        emit(1, from: 121)
        XCTAssertTrue(entry(121).waitForExistence(timeout: 10), "the new entry is not on screen: the view did not follow it")
        Thread.sleep(forTimeInterval: 1)
        XCTAssertTrue(entry(121).isHittable, "a reopened pane did not follow the new entry")
        XCTAssertFalse(element("new below").exists, "a line showed at the bottom")
    }

    /// Closing the pane and opening it again opens it on its newest entry.
    func testReopening_OpensAtTheBottom() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA(toReopen: true)
        conversation.swipeDown(velocity: .slow)
        reopenPaneA()
        XCTAssertTrue(entry(120).waitForExistence(timeout: 15), "the reopened pane shows nothing")
        XCTAssertTrue(entry(120).isHittable, "reopening did not open at the bottom")
    }

    /// A feed reset while he reads back keeps his place; reopening the pane
    /// opens at the bottom.
    func testAReset_KeepsHisPlace_AndReopeningOpensAtTheBottom() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA(toReopen: true)
        conversation.swipeDown(velocity: .slow)
        let before = try XCTUnwrap(topEntry())
        server?.emit("reset", "{}")
        Thread.sleep(forTimeInterval: 2)
        XCTAssertEqual(try XCTUnwrap(topEntry()).label, before.label, "a reset moved him")

        reopenPaneA()
        XCTAssertTrue(entry(120).waitForExistence(timeout: 15))
        XCTAssertTrue(entry(120).isHittable, "reopening did not open at the bottom")
    }

    /// Paging back while entries arrive keeps his place: entries that came in
    /// before the older page are still counted, and entries after it leave the
    /// line he reads where it is.
    func testPagingBack_WhileEntriesArrive_KeepsHisPlace() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        let older = app.buttons["Show older messages"]
        for _ in 0..<20 where !older.isHittable { conversation.swipeDown(velocity: .fast) }
        XCTAssertTrue(older.isHittable, "no Show older messages at the top")
        emit(2, from: 121)
        XCTAssertTrue(element("2 new below").waitForExistence(timeout: 10), "no new-below line before the page")
        older.tap()
        XCTAssertTrue(olderPagesRead(1), "the tap brought no older page")
        Thread.sleep(forTimeInterval: 1)
        let before = try XCTUnwrap(topEntry(), "no entry on screen after paging back")
        emit(2, from: 123)
        XCTAssertTrue(element("4 new below").waitForExistence(timeout: 10), "the count did not carry across the page")
        let after = try XCTUnwrap(topEntry())
        XCTAssertEqual(after.label, before.label, "the first line he was reading changed")
        XCTAssertEqual(after.y, before.y, accuracy: 4, "the line he was reading moved")
        XCTAssertFalse(entry(124).isHittable, "the view went to the new entries")
    }

    /// He reads the last reply, a screen and more tall, from a little above its
    /// end. Whatever comes in, the line he reads stays where it is.
    func testWhileHeReads_NothingMovesHim() throws {
        try XCTSkipIf(server == nil, "fixture only")
        // One paragraph, so that it is one text on screen whatever draws it.
        let reply = (1...60).map { "Shelf \($0) carries its label." }.joined(separator: "\n")
        server?.setTranscript(rig: "initech", pane: paneA, [
            Message(id: "t1", at: nil, kind: .agent, text: "a short one first", footer: nil, tool: nil),
            Message(id: "t2", at: nil, kind: .agent, text: reply, footer: nil, tool: nil)], pageSize: 50)
        launch()
        unpinAll()
        pinFromRigs([paneA])
        XCTAssertTrue(row(paneA).waitForExistence(timeout: 10))
        row(paneA).tap()
        let long = app.staticTexts.matching(NSPredicate(format: "label CONTAINS 'Shelf 60 carries'")).firstMatch
        XCTAssertTrue(long.waitForExistence(timeout: 15), "the pane did not open")
        Thread.sleep(forTimeInterval: 1)
        let end = long.frame.minY
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1.5)
        let reading = long.frame.minY
        XCTAssertGreaterThan(reading, end + 100, "control: he is still at the end")
        func come(_ id: String, _ kind: String, _ text: String) {
            server?.emit("transcript", #"{"rig":"initech","pane":"\#(paneA)","message":{"id":"\#(id)","kind":"\#(kind)","text":"\#(text)"}}"#)
        }
        func holds(_ what: String) {
            Thread.sleep(forTimeInterval: 1.5)
            XCTAssertEqual(long.frame.minY, reading, accuracy: 2, "\(what) moved the reply he reads")
        }
        come("x1", "agent", "one more reply")
        holds("a new reply")
        come("x2", "nelson", "typed on the Mac")
        holds("a line he typed on the Mac")
        for i in 3...6 { come("x\(i)", "tool", "") }
        holds("a run of tools growing")
        server?.status = status(a: "waiting", banner: "permission_prompt", screen: Self.promptLines)
        server?.emit("pane_state", #"{"rig":"initech","pane":"\#(paneA)","from":"idle","to":"waiting","banner":"permission_prompt"}"#)
        XCTAssertTrue(app.descendants(matching: .any)["pane-screen"].firstMatch.waitForExistence(timeout: 10), "the dialog's band did not show")
        holds("a dialog")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        holds("the keyboard")
        XCTAssertTrue(element("new below").exists, "nothing says there is something new")
        element("new below").tap()
        XCTAssertTrue(element("typed on the Mac").waitForExistence(timeout: 5))
        Thread.sleep(forTimeInterval: 1)
        XCTAssertFalse(element("new below").exists, "he went down, and the line stayed")
    }

    /// He sends, then scrolls up to read; the pane's own copy of his message
    /// comes in a moment later and must not pull him down.
    func testHisOwnMessageComingBack_DoesNotPullHimDown() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        field.typeText("carry on")
        app.buttons["Send"].tap()
        XCTAssertTrue(element("carry on").waitForExistence(timeout: 10))
        Thread.sleep(forTimeInterval: 1)
        conversation.swipeDown(velocity: .slow)
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1.5)
        let before = try XCTUnwrap(topEntry())
        server?.emit("transcript", #"{"rig":"initech","pane":"\#(paneA)","message":{"id":"m121","kind":"nelson","text":"carry on"}}"#)
        Thread.sleep(forTimeInterval: 2)
        let after = try XCTUnwrap(topEntry())
        XCTAssertEqual(after.label, before.label, "his own message coming back pulled him away")
        XCTAssertEqual(after.y, before.y, accuracy: 2)
    }

    /// After Send the line is empty, every time, also when the keyboard still
    /// held a correction for the last word.
    func testAfterSend_TheLineIsEmpty_EveryTime() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        let send = app.buttons["Send"]
        for text in ["move it to teh", "cehck the label", "adn then waht", "teh", "is it donw", "look at tomorow", "yes pleese",
                     "go on wiht it", "thier rack", "seperate them"] {
            field.typeText(text)
            send.tap()
            Thread.sleep(forTimeInterval: 0.7)
            XCTAssertFalse(send.isEnabled, "after sending \"\(text)\" the line can still be sent")
            let left = field.value as? String ?? ""
            XCTAssertTrue(["", "message", "Message"].contains(left), "after sending \"\(text)\" the line holds \"\(left)\"")
        }
        // Typed on the keys themselves, as a finger does, which is when the keyboard corrects.
        for word in ["teh", "adn", "waht"] {
            for c in word {
                let key = app.keys[String(c)].exists ? app.keys[String(c)] : app.keys[String(c).uppercased()]
                key.tap()
            }
            send.tap()
            Thread.sleep(forTimeInterval: 0.7)
            let left = field.value as? String ?? ""
            XCTAssertTrue(["", "message", "Message"].contains(left), "after the keys \"\(word)\" the line holds \"\(left)\"")
        }
        // What he types straight after a send is his next message.
        field.typeText("one")
        send.tap()
        field.typeText("and two")
        Thread.sleep(forTimeInterval: 0.7)
        XCTAssertEqual((field.value as? String)?.lowercased(), "and two")
    }

    /// An iPad on its side with the keyboard up has little room: under a dialog
    /// and a long list strip the end of the conversation still shows, and the
    /// message line too.
    func testAnIPadOnItsSide_StillShowsTheConversationAboveTheKeyboard() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "the iPhone app is upright only")
        try XCTSkipIf(server == nil, "fixture only")
        var s = status(a: "waiting", banner: "permission_prompt", screen: (1...8).map { "line \($0) of the dialog" } + Self.promptLines)
        s.rigs[0].agents[0].strip = (1...6).map { "#\($0) Renew the signing certificate? It runs out in nine days. Recommend yes" }
        server?.status = s
        XCUIDevice.shared.orientation = .landscapeLeft
        defer { XCUIDevice.shared.orientation = .portrait }
        try openPaneA(toReopen: true)
        XCTAssertTrue(entry(120).isHittable, "control: the end does not show before the keyboard")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        Thread.sleep(forTimeInterval: 2)
        XCTAssertTrue(field.isHittable, "the message line is under the keyboard")
        XCTAssertTrue(entry(120).exists && entry(120).isHittable, "the conversation is empty above the keyboard")
        // The same while he reads higher up: the line he reads stays, and shows.
        openOther()
        row(paneA).tap()
        XCTAssertTrue(entry(120).waitForExistence(timeout: 10))
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1.5)
        let before = try XCTUnwrap(topEntry(), "no entry on screen before the keyboard")
        XCTAssertNotEqual(before.label, "entry 120 of the transcript", "control: he is still at the end")
        field.tap()
        Thread.sleep(forTimeInterval: 2)
        let after = try XCTUnwrap(topEntry(), "the conversation is empty above the keyboard while he reads")
        XCTAssertEqual(after.label, before.label, "the keyboard moved him")
        XCTAssertEqual(after.y, before.y, accuracy: 2)
    }

    /// The steps of the test above, each rule a test of its own: v0 the code of d1041ecb,
    /// v1 the rule of 6877a07f, v2 only when entries went. One tap is timed: over 50 s means not at rest.
    func testProbeSidewaysV0() throws { try sideways(0) }
    func testProbeSidewaysV1() throws { try sideways(1) }
    func testProbeSidewaysV2() throws { try sideways(2) }
    private func text(_ f: String) -> [Substring] { ((try? String(contentsOfFile: f, encoding: .utf8)) ?? "no trace").split(separator: "\n") }
    private func sideways(_ v: Int) throws {
        executionTimeAllowance = 600
        var s = status(a: "waiting", banner: "permission_prompt", screen: (1...8).map { "line \($0) of the dialog" } + Self.promptLines)
        s.rigs[0].agents[0].strip = (1...6).map { "#\($0) Renew the signing certificate? It runs out in nine days. Recommend yes" }
        server?.status = s
        XCUIDevice.shared.orientation = .landscapeLeft
        try openPaneA(toReopen: true)
        app.terminate()
        for round in 1...2 {
            let file = NSTemporaryDirectory() + "side-\(round)-\(v).txt"
            probe = ["-trace", file, "-variant", "\(v)"]
            launch()
            row(paneA).tap()
            XCTAssertTrue(entry(120).waitForExistence(timeout: 15))
            let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
            field.tap()
            Thread.sleep(forTimeInterval: 2)
            let from = Date()
            row(paneB).tap()
            let took = Date().timeIntervalSince(from)
            Thread.sleep(forTimeInterval: 4)
            print("PROBE v\(v) r\(round) the tap took \(String(format: "%.1f", took)) s: \(took > 50 ? "NOT AT REST" : "at rest") | \(text(file).last ?? "-")")
            let a = text(file + ".anim")
            for l in a.prefix(4) + a.suffix(6) { print("PROBE v\(v) r\(round) anim | \(l)") }
            app.terminate()
        }
        probe = []
    }

    /// His place after leaving and coming back, on its side, with the height.
    func testProbeReturnOnItsSide() throws {
        executionTimeAllowance = 600
        XCUIDevice.shared.orientation = .landscapeLeft
        try openPaneA(toReopen: true)
        app.terminate()
        for v in [0, 2, 1] {
            probe = ["-trace", NSTemporaryDirectory() + "ret-\(v).txt", "-variant", "\(v)"]
            launch()
            row(paneA).tap()
            XCTAssertTrue(entry(120).waitForExistence(timeout: 15))
            let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
            field.tap()
            field.typeText("move it to bay")
            conversation.swipeDown(velocity: .slow)
            conversation.swipeDown(velocity: .slow)
            Thread.sleep(forTimeInterval: 1)
            let before = topEntry()
            XCUIDevice.shared.press(.home)
            Thread.sleep(forTimeInterval: 2)
            app.activate()
            XCTAssertTrue(field.waitForExistence(timeout: 15))
            Thread.sleep(forTimeInterval: 2)
            print("PROBE return v\(v) before \(before.map { "\($0.label) y \($0.y)" } ?? "-") after \(topEntry().map { "\($0.label) y \($0.y)" } ?? "-")")
            app.terminate()
        }
        probe = []
    }

    /// openOther opens the other pinned pane, which puts the keyboard away.
    private func openOther() {
        row(paneB).tap()
        XCTAssertTrue(element("the other pane").waitForExistence(timeout: 15))
    }

    /// An unsent text in the pane's own box can be hidden, here only: nothing is
    /// sent for it, the list strip beside it stays, another text shows again,
    /// and with both bands there the conversation still scrolls.
    func testAnUnsentTextInThePanesBox_CanBeHidden() throws {
        try XCTSkipIf(server == nil, "fixture only")
        func holds(_ text: String) -> StatusReply {
            var s = status(a: "pending", banner: "none", screen: ["❯ \(text)"])
            s.rigs[0].agents[0].draft = text
            s.rigs[0].agents[0].strip = ["#1 Release tonight? Recommend yes"]
            return s
        }
        server?.status = holds("looks good, land it")
        try openPaneA()
        let band = app.descendants(matching: .any)["pane-screen"].firstMatch
        XCTAssertTrue(band.waitForExistence(timeout: 10), "the unsent text does not show")
        XCTAssertTrue(band.label.contains("looks good, land it"), band.label)
        XCTAssertTrue(element("Release tonight?").exists, "the list strip does not show")
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1)
        XCTAssertFalse(entry(120).exists && entry(120).isHittable, "with the bands there the conversation does not scroll")
        app.buttons["Hide the unsent text"].tap()
        XCTAssertTrue(band.waitForNonExistence(timeout: 5), "it could not be hidden")
        XCTAssertTrue(element("Release tonight?").exists, "hiding it took the list strip too")
        XCTAssertFalse(server!.requests.contains { $0.method == "POST" }, "hiding it sent something to the Mac")
        server?.status = holds("no, wait for the tests")
        emit(1, from: 121) // the open pane speaks, and its status is read again
        XCTAssertTrue(band.waitForExistence(timeout: 15), "another text in that box does not show")
        XCTAssertTrue(band.label.contains("no, wait for the tests"), band.label)
    }

    /// A message that did not go in says why and has two keys.
    func testAMessageThatDidNotGoIn_IsSentAgainOrRemoved() throws {
        try XCTSkipIf(server == nil, "fixture only")
        server?.setSendVerdict(rig: "initech", pane: paneA, SendResult(verdict: "refused", words: "\(paneA) is not running"))
        try openPaneA()
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        func say(_ text: String) {
            field.tap()
            field.typeText(text)
            app.buttons["Send"].tap()
        }
        say("first")
        XCTAssertTrue(app.buttons["send again"].waitForExistence(timeout: 10), "no way to send it again")
        app.buttons["remove"].tap()
        XCTAssertTrue(app.buttons["send again"].waitForNonExistence(timeout: 5), "it could not be dismissed")
        XCTAssertFalse(element("is not running").exists)
        say("second")
        XCTAssertTrue(app.buttons["send again"].waitForExistence(timeout: 10))
        server?.setSendVerdict(rig: "initech", pane: paneA, SendResult(verdict: "delivered", words: ""))
        app.buttons["send again"].tap()
        XCTAssertTrue(app.staticTexts["Delivered"].firstMatch.waitForExistence(timeout: 10))
        XCTAssertFalse(app.buttons["send again"].exists)
        // Typed and not seen taken: his text may stand in the pane's box, and the key says what a second send is.
        server?.setSendVerdict(rig: "initech", pane: paneA, SendResult(verdict: "not_delivered", words: "not submitted: your text is in \(paneA)'s box"))
        say("third")
        XCTAssertTrue(app.buttons["send anyway"].waitForExistence(timeout: 10))
        XCTAssertTrue(element("your text is in \(paneA)'s box").exists, "the Mac's own words are gone")
        XCTAssertFalse(app.buttons["send again"].exists)
        XCTAssertEqual(server?.requests.filter { $0.method == "POST" }.count, 4)
    }

    /// Asking for older messages keeps him on the message he was on; the older
    /// ones are above it, one scroll away.
    func testShowOlder_StaysOnTheMessageHeWasReading() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        let older = app.buttons["Show older messages"]
        for _ in 0..<20 where !older.isHittable { conversation.swipeDown(velocity: .fast) }
        XCTAssertTrue(older.isHittable, "no Show older messages at the top")
        Thread.sleep(forTimeInterval: 1)
        XCTAssertEqual(topEntry()?.label, "entry 71 of the transcript", "control: the first entry held is not at the top")
        let before = entry(71).frame.minY
        older.tap()
        XCTAssertTrue(olderPagesRead(1), "the tap brought no older page")
        Thread.sleep(forTimeInterval: 1)
        XCTAssertTrue(entry(71).exists && entry(71).isHittable, "the older page threw him off the message he was on")
        XCTAssertEqual(entry(71).frame.minY, before, accuracy: 4, "the message he was on moved")
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1)
        let above = try XCTUnwrap(topEntry()?.label.split(separator: " ").dropFirst().first.flatMap { Int($0) })
        XCTAssertTrue((40...70).contains(above), "above entry 71 stands entry \(above), not the older page's end")
    }

    /// A reply several screens tall can never be half in view. At its end he is
    /// at the end: the next entry follows him, and no "new below" stays.
    func testAReplyTallerThanTheScreen_StillHasAnEnd() throws {
        try XCTSkipIf(server == nil, "fixture only")
        let tall = (1...160).map { "Shelf \($0) carries its label." }.joined(separator: "\n")
        server?.setTranscript(rig: "initech", pane: paneA, [
            Message(id: "t1", at: nil, kind: .agent, text: "a short one first", footer: nil, tool: nil),
            Message(id: "t2", at: nil, kind: .agent, text: tall, footer: nil, tool: nil)], pageSize: 50)
        launch()
        unpinAll()
        pinFromRigs([paneA])
        XCTAssertTrue(row(paneA).waitForExistence(timeout: 10))
        row(paneA).tap()
        XCTAssertTrue(element("Shelf 160").waitForExistence(timeout: 15), "the pane did not open")
        // Up to the short message, which can be in view whole, and down again to the end.
        for _ in 0..<20 where !element("a short one first").isHittable { conversation.swipeDown(velocity: .fast) }
        XCTAssertTrue(element("a short one first").isHittable, "control: he never left the tall reply")
        for _ in 0..<8 { conversation.swipeUp(velocity: .fast) }
        Thread.sleep(forTimeInterval: 1)
        emit(1, from: 1)
        XCTAssertTrue(entry(1).waitForExistence(timeout: 10), "the new entry is not in the conversation's view")
        Thread.sleep(forTimeInterval: 1)
        XCTAssertTrue(entry(1).isHittable, "at the end of a tall reply the next entry did not follow")
        XCTAssertFalse(element("new below").exists, "\"new below\" shows at the end of the conversation")
    }

    // MARK: the list folded away (iPad)

    private var foldKey: XCUIElement { app.buttons["FoldKey"] }
    private var usedTheList = false
    /// listBeside is where every test of the list starts, whatever the one before
    /// left: the iPad upright, the list beside the open pane.
    private func listBeside() {
        usedTheList = true
        XCTAssertTrue(foldKey.waitForExistence(timeout: 10))
        listBack()
        Thread.sleep(forTimeInterval: 2)
        XCTAssertEqual(foldKey.label, "Hide the list", "control: the list is not beside the pane")
    }
    /// listBack is how each of them ends, also when it fails (tearDown): the choice is stored.
    private func listBack() {
        XCUIDevice.shared.orientation = .portrait
        if foldKey.exists, foldKey.label == "Show the list" { foldKey.tap() }
    }
    /// entryEdge is where a line of the conversation begins, from the left.
    private func entryEdge(_ label: String) -> CGFloat { app.staticTexts[label].frame.minX }
    /// under is the empty room between the last line and the message line.
    private func under(_ last: XCUIElement) -> CGFloat {
        (app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]).frame.minY - last.frame.maxY
    }

    /// One tap gives the pane the whole width, one brings the list back, upright
    /// and on its side; the open pane, the half-typed text and the line he reads stay.
    func testFoldingTheList_GivesThePaneTheWidth_AndLosesNothing() throws {
        try XCTSkipIf(server == nil, "fixture only")
        if UIDevice.current.userInterfaceIdiom != .pad {
            try openPaneA()
            XCTAssertFalse(foldKey.exists, "the iPhone has no list beside the pane")
            throw XCTSkip("the rest is the iPad's")
        }
        try openPaneA(toReopen: true)
        listBeside()
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        field.typeText("move it to bay")
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1.5)
        for side in [UIDeviceOrientation.portrait, .landscapeLeft] {
            XCUIDevice.shared.orientation = side
            Thread.sleep(forTimeInterval: 2)
            let before = try XCTUnwrap(topEntry(), "no entry on screen")
            // The conversation's own frame reaches under the list, so it is as wide with
            // the list as without it: where the pane's header and its lines begin says how
            // much the pane has.
            let edge = foldKey.frame.minX, line = entryEdge(before.label)
            XCTAssertGreaterThan(edge, 300, "control: the list is not beside the pane")
            XCTAssertNotEqual(before.label, "entry 120 of the transcript", "control: he is still at the end")
            foldKey.tap()
            Thread.sleep(forTimeInterval: 2)
            XCTAssertFalse(app.buttons["Rigs"].exists && app.buttons["Rigs"].isHittable, "the list is still there")
            XCTAssertLessThan(foldKey.frame.minX, 40, "the pane does not have the whole width")
            XCTAssertEqual(line - entryEdge(before.label), edge - foldKey.frame.minX, accuracy: 4, "the lines did not come along")
            XCTAssertEqual(conversation.frame.maxX, app.windows.firstMatch.frame.maxX, accuracy: 2)
            XCTAssertEqual(topEntry()?.label, before.label, "folding moved him")
            XCTAssertEqual(field.value as? String, "move it to bay", "folding lost the half-typed text")
            foldKey.tap()
            Thread.sleep(forTimeInterval: 2)
            XCTAssertTrue(app.buttons["Rigs"].isHittable, "the list did not come back")
            XCTAssertEqual(foldKey.frame.minX, edge, accuracy: 2, "the pane did not give the list its room")
            XCTAssertEqual(topEntry()?.label, before.label, "bringing it back moved him")
            XCTAssertEqual(field.value as? String, "move it to bay")
        }
    }

    /// He reads inside a reply about as tall as the screen; the iPad is turned,
    /// and the list folded: he stays at the same part of it.
    func testTurningTheIPad_KeepsHisPlaceInALongReply() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "the iPhone app is upright only")
        try XCTSkipIf(server == nil, "fixture only")
        let words = "The rack in bay two is short by four millimetres on its left side, which matters only if the long one goes there. "
        let long = "START " + String(repeating: words, count: 14)
        func line(_ n: Int) -> Message { Message(id: "l\(n)", at: nil, kind: .agent, text: "entry \(n) of the transcript", footer: nil, tool: nil) }
        server?.setTranscript(rig: "initech", pane: paneA, (1...30).map(line)
            + [Message(id: "long", at: nil, kind: .agent, text: long, footer: nil, tool: nil)] + (31...60).map(line), pageSize: 100)
        launch()
        unpinAll()
        pinFromRigs([paneA])
        row(paneA).tap()
        XCTAssertTrue(entry(60).waitForExistence(timeout: 15))
        listBeside()
        let reply = app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH 'START '")).firstMatch
        /// edge is where he begins to see the conversation: under the pane's header,
        /// 7 points below its second line. The conversation itself begins at the
        /// window's top, so a share counted from there changes with every turn.
        let second = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "\(paneA)@initech"))
        func edge() -> CGFloat { (second.allElementsBoundByIndex.map { $0.frame }.first { $0.minX > foldKey.frame.minX - 10 && $0.maxY < 100 }?.maxY ?? -999) + 7 }
        XCTAssertGreaterThan(edge(), 60, "control: the header's second line is not found")
        /// share is how much of the reply is above that edge: the same share, the same words at the edge.
        func share() -> CGFloat { reply.exists ? (edge() - reply.frame.minY) / reply.frame.height : -9 }
        // Upright, part of the reply is above the screen at the end already: there he
        // stays at the end. He must have scrolled up, with the last line out of sight.
        func atEnd() -> Bool { entry(60).exists && entry(60).isHittable }
        for _ in 0..<12 where atEnd() || !(0.1...0.6).contains(share()) {
            let far = atEnd() || !reply.exists || share() > 0.6
            let from = conversation.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: far ? 0.3 : 0.6))
            from.press(forDuration: 0.05, thenDragTo: conversation.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: far ? 0.7 : 0.45)),
                       withVelocity: .slow, thenHoldForDuration: 0.2)
        }
        let before = share()
        XCTAssertTrue((0.1...0.6).contains(before), "control: he is not inside the reply: \(before)")
        XCTAssertFalse(atEnd(), "control: he never scrolled up")
        for turn in [UIDeviceOrientation.landscapeLeft, .portrait] {
            XCUIDevice.shared.orientation = turn
            Thread.sleep(forTimeInterval: 2)
            XCTAssertEqual(share(), before, accuracy: 0.05, "turning moved him")
            for _ in 0..<2 {
                foldKey.tap()
                Thread.sleep(forTimeInterval: 2)
                XCTAssertEqual(share(), before, accuracy: 0.05, "folding moved him")
            }
        }
    }

    /// At the end he stays at the end as the list goes and comes, both ways up,
    /// in a long conversation and in a short one with a tall reply.
    func testFoldingTheList_AtTheEnd_StaysAtTheEnd() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "the iPhone has no list beside the pane")
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        listBeside()
        // One-line entries, a tall reply, and replies of every height, where the list
        // guesses wrong how tall the ones off the screen are. Each is taller than the
        // screen at every width: else there is room under the last line by nature.
        func said(_ id: String, _ lines: Int) -> Message {
            let text = (1...lines).map { "- shelf \($0) is in place and carries its label, and the one beside it does too" }.joined(separator: "\n")
            return Message(id: id, at: nil, kind: .agent, text: lines > 0 ? text : "", footer: nil, tool: nil)
        }
        let noted = Message(id: "s9", at: nil, kind: .agent, text: "Noted. Nothing else changed.", footer: nil, tool: nil)
        let short = Message(id: "s0", at: nil, kind: .agent, text: "Yes.", footer: nil, tool: nil)
        for (tall, talk) in [("lines", []), ("tall", [said("s1", 40), noted]), ("mixed", [short, said("s2", 2), said("s3", 30), said("s4", 6), said("s5", 1), said("s6", 4), noted])] as [(String, [Message])] {
            var last = entry(120)
            if !talk.isEmpty {
                server?.setTranscript(rig: "initech", pane: paneA, talk, pageSize: 50)
                XCUIDevice.shared.orientation = .portrait
                launch()
                row(paneA).tap()
                last = app.staticTexts["Noted. Nothing else changed."]
                XCTAssertTrue(last.waitForExistence(timeout: 15))
            }
            Thread.sleep(forTimeInterval: 2)
            let room = under(last)
            XCTAssertLessThan(room, 44, "control: \(tall): the first measure has empty room already (32 is right)")
            for side in [UIDeviceOrientation.portrait, .landscapeLeft] {
                XCUIDevice.shared.orientation = side
                Thread.sleep(forTimeInterval: 2)
                XCTAssertTrue(last.isHittable, "turned, tall \(tall): the end is out of sight")
                XCTAssertEqual(under(last), room, accuracy: 4, "turned, \(tall): not at the end, or past it")
                for step in ["away", "back"] {
                    foldKey.tap()
                    Thread.sleep(forTimeInterval: 2)
                    XCTAssertTrue(last.exists && last.isHittable, "the list \(step), tall \(tall): the end is out of sight")
                    XCTAssertEqual(under(last), room, accuracy: 4, "the list \(step), \(tall): not at the end, or past it")
                }
            }
        }
    }

    /// A tool run he opened is open still when the pane gets another width.
    func testFoldingTheList_LeavesAnOpenToolRunOpen() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "the iPhone has no list beside the pane")
        try XCTSkipIf(server == nil, "fixture only")
        server?.setTranscript(rig: "initech", pane: paneA, [
            Message(id: "a1", at: nil, kind: .agent, text: "I look at the shelf.", footer: nil, tool: nil),
            Message(id: "a2", at: nil, kind: .tool, text: "Read shelf.txt", footer: nil, tool: Message.Tool(name: "Read", summary: "shelf.txt", detail: "the shelf is short")),
            Message(id: "a3", at: nil, kind: .agent, text: "It is short.", footer: nil, tool: nil),
            Message(id: "a4", at: nil, kind: .tool, text: "Grep bay.txt", footer: nil, tool: Message.Tool(name: "Grep", summary: "bay.txt", detail: "the bay is wide")),
            Message(id: "a5", at: nil, kind: .tool, text: "Bash measure", footer: nil, tool: Message.Tool(name: "Bash", summary: "measure", detail: "four millimetres")),
            Message(id: "a6", at: nil, kind: .agent, text: "Four.", footer: nil, tool: nil)], pageSize: 50)
        launch()
        unpinAll()
        pinFromRigs([paneA])
        row(paneA).tap()
        let run = app.buttons["Tool run Read"]
        XCTAssertTrue(run.waitForExistence(timeout: 15))
        listBeside()
        XCTAssertFalse(element("the shelf is short").exists, "control: it is open already")
        run.tap()
        XCTAssertTrue(element("the shelf is short").waitForExistence(timeout: 5))
        // A run of several calls: opened, and in it one call.
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Tool runs: '")).firstMatch.tap()
        let call = app.buttons["Tool run Bash"]
        XCTAssertTrue(call.waitForExistence(timeout: 5))
        call.tap()
        XCTAssertTrue(element("four millimetres").waitForExistence(timeout: 5))
        foldKey.tap()
        Thread.sleep(forTimeInterval: 2)
        XCTAssertTrue(element("the shelf is short").exists, "folding closed it")
        XCTAssertTrue(element("four millimetres").exists, "folding closed the call in the longer run")
        XCTAssertFalse(element("the bay is wide").exists, "a call he did not open is open")
        call.tap()
        XCTAssertTrue(element("four millimetres").waitForNonExistence(timeout: 5), "the call does not close any more")
        run.tap()
        XCTAssertTrue(element("the shelf is short").waitForNonExistence(timeout: 5), "it does not close any more")
    }

    /// The choice stays after the app was closed; with no pane open the list is there all the same.
    func testAFoldedList_StaysFolded_AndIsThereWithNoPaneOpen() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "the iPhone has no list beside the pane")
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        listBeside()
        foldKey.tap()
        XCTAssertTrue(app.buttons["Rigs"].waitForNonExistence(timeout: 5), "the list is still there")
        app.terminate()
        launch() // waits for the list's bar: with no pane open it must be there
        XCTAssertTrue(row(paneA).waitForExistence(timeout: 10))
        row(paneA).tap()
        XCTAssertTrue(entry(120).waitForExistence(timeout: 15))
        XCTAssertTrue(app.buttons["Rigs"].waitForNonExistence(timeout: 5), "his choice did not stay")
        foldKey.tap() // and back, for the tests after this one
        XCTAssertTrue(app.buttons["Rigs"].waitForExistence(timeout: 5), "no way back to the list")
    }

    /// Leaving locks the app and coming back unlocks it: he is where he was, in
    /// the pane he opened from Rigs, on the message he was reading, with the
    /// half-typed message still in the line. Another pane has its own line.
    func testComingBack_IsWhereHeWas_WithHisHalfTypedMessage() throws {
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA(toReopen: true)
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        field.typeText("move it to bay")
        conversation.swipeDown(velocity: .slow)
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1)
        let before = try XCTUnwrap(topEntry(), "no entry on screen before leaving")
        XCTAssertNotEqual(before.label, "entry 120 of the transcript", "control: he is still at the end")
        XCUIDevice.shared.press(.home)
        Thread.sleep(forTimeInterval: 2)
        app.activate()
        XCTAssertTrue(field.waitForExistence(timeout: 15), "coming back did not open the pane he was in")
        XCTAssertEqual(field.value as? String, "move it to bay", "the half-typed message is gone")
        Thread.sleep(forTimeInterval: 1)
        XCTAssertLessThan(field.frame.height, 40, "one line of text stands in a field several lines tall")
        XCTAssertTrue(element(before.label).waitForExistence(timeout: 10))
        Thread.sleep(forTimeInterval: 1)
        XCTAssertEqual(topEntry()?.label, before.label, "he is not where he was reading")
        XCTAssertEqual(topEntry()?.y ?? 0, before.y, accuracy: 4, "he is not at the exact place")

        if app.buttons["BackButton"].exists { app.buttons["BackButton"].tap() }
        row(paneB).tap()
        XCTAssertTrue(element("the other pane").waitForExistence(timeout: 15))
        XCTAssertNotEqual(field.value as? String, "move it to bay", "one pane's half-typed message shows in another")
        XCTAssertFalse(server!.requests.contains { $0.method == "POST" }, "a half-typed message was sent by itself")
    }

    /// On iPad the list sits beside the open pane: Edit and Done leave that pane
    /// open at the line he was reading.
    func testIPadEdit_KeepsTheOpenPaneAndItsPlace() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "the list and the pane share the screen only on iPad")
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA(toReopen: true)
        conversation.swipeDown(velocity: .slow)
        Thread.sleep(forTimeInterval: 1)
        let before = try XCTUnwrap(topEntry(), "no entry on screen before Edit: the test would show nothing")
        let reorder = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Reorder'"))
        func assertStillReading(_ when: String) throws {
            XCTAssertFalse(app.staticTexts["Pick a pane"].exists, "the open pane closed \(when)")
            let now = try XCTUnwrap(topEntry(), "no entry on screen \(when)")
            XCTAssertEqual(now.label, before.label, "the reader moved \(when)")
            XCTAssertEqual(now.y, before.y, accuracy: 1, "the reader moved \(when)")
        }
        app.buttons["Edit"].tap()
        Thread.sleep(forTimeInterval: 2)
        XCTAssertGreaterThan(reorder.count, 0, "the list is not in edit mode: Edit was not exercised")
        try assertStillReading("in edit mode")
        app.buttons["Done"].tap()
        Thread.sleep(forTimeInterval: 2)
        XCTAssertEqual(reorder.count, 0, "the list stayed in edit mode")
        try assertStillReading("after Done")
    }

    /// On iPhone the pane hides the system's bar; a swipe in from the left edge still goes back to the list.
    func testIPhone_ASwipeFromTheLeftEdge_GoesBackToTheList() throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom == .pad, "the pane covers the list only on iPhone")
        try XCTSkipIf(server == nil, "fixture only")
        try openPaneA()
        XCTAssertFalse(row(paneA).isHittable, "the list was on screen before the swipe: the test would show nothing")
        let edge = app.coordinate(withNormalizedOffset: CGVector(dx: 0.0, dy: 0.5))
        edge.press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.85, dy: 0.5)))
        XCTAssertTrue(row(paneA).waitForExistence(timeout: 10), "the swipe from the left edge did not go back to the list")
        XCTAssertTrue(row(paneA).isHittable, "the list is not on screen after the swipe")
        XCTAssertFalse(app.buttons["BackButton"].exists, "the pane is still open after the swipe")
    }

    /// Tapping a row in Rigs opens that pane though it is not pinned: beside the
    /// list on iPad, over it on iPhone, where the way back returns to Rigs.
    func testRigs_TappingARowOpensThatPane_PinnedOrNot() throws {
        try XCTSkipIf(server == nil, "fixture only")
        let pad = UIDevice.current.userInterfaceIdiom == .pad
        launch()
        unpinAll()
        if pad {
            XCTAssertTrue(app.staticTexts["Pick a pane"].waitForExistence(timeout: 10), "a pane was open before the tap: the test would show nothing")
        }
        app.buttons["Rigs"].tap()
        let line = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "\(paneA) · ")).firstMatch
        XCTAssertTrue(line.waitForExistence(timeout: 10), "Rigs does not list \(paneA)")
        XCTAssertFalse(entry(120).exists, "the conversation was on screen before the tap: the test would show nothing")
        line.tap()
        XCTAssertTrue(entry(120).waitForExistence(timeout: 15), "tapping an unpinned row in Rigs did not open its conversation")
        if pad {
            XCTAssertFalse(app.staticTexts["Pick a pane"].exists, "the pane side still asks to pick a pane")
            XCTAssertTrue(line.exists, "the list left Rigs")
        } else {
            XCTAssertTrue(element("‹ rigs").exists || app.buttons["BackButton"].exists, "the pane has no way back")
            app.buttons["BackButton"].tap()
            XCTAssertTrue(line.waitForExistence(timeout: 10), "the way back did not return to Rigs")
            XCTAssertFalse(element("No pinned panes yet").exists, "the way back went to Pinned, not Rigs")
        }
    }

    /// A conversation shorter than a screen never shows the line.
    func testAShortConversation_NeverShowsTheLine() throws {
        let server = try XCTUnwrap(server, "fixture only")
        server.setTranscript(rig: "initech", pane: paneB,
                             (1...3).map { Message(id: "s\($0)", at: nil, kind: .agent, text: "short \($0)", footer: nil, tool: nil) },
                             pageSize: 50)
        launch()
        unpinAll()
        pinFromRigs([paneB])
        row(paneB).tap()
        XCTAssertTrue(app.staticTexts["short 3"].waitForExistence(timeout: 15))
        server.emit("transcript", #"{"rig":"initech","pane":"\#(paneB)","message":{"id":"s4","kind":"agent","text":"short 4"}}"#)
        XCTAssertTrue(app.staticTexts["short 4"].waitForExistence(timeout: 10))
        XCTAssertFalse(element("new below").exists, "a short conversation showed the line")
    }
}

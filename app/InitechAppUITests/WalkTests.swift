import ImageIO
import UniformTypeIdentifiers
import XCTest

/// WalkTests walks the real app through every screen under the conditions a
/// person meets (long names, ninety efforts, a slow, broken and returning
/// connection, the largest text, light mode, an iPad on its side) and stops at
/// each for a picture. It judges nothing: a person looks at the pictures, and
/// the rules a picture taught are asserted in the other suites. So it runs only
/// in a run that names screens (SHOT_DIR), and skips in every other.
final class WalkTests: XCTestCase {
    private var server: FixtureServer!
    private var app: XCUIApplication!
    private var springboard: XCUIApplication { XCUIApplication(bundleIdentifier: "com.apple.springboard") }
    private var pad: Bool { UIDevice.current.userInterfaceIdiom == .pad }
    private let biggest = ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityXXXL"]

    override func setUp() async throws {
        let dir = ProcessInfo.processInfo.environment["SHOT_DIR"] ?? ""
        try XCTSkipIf(dir.isEmpty, "the walk is for pictures: a run that names no screens skips it")
        continueAfterFailure = true
        server = try FixtureServer()
        try await server.start()
        server.status = WalkFixtures.status
        server.pins = WalkFixtures.pins
        server.setRawGET("blockers", WalkFixtures.blockers)
        server.setRawGET("progress", WalkFixtures.progress)
        server.setTranscript(rig: "rig-a", pane: "super", WalkFixtures.shapes, pageSize: 50)
        server.setTranscript(rig: "rig-a", pane: "eng2", WalkFixtures.shapes, pageSize: 50)
        server.setTranscript(rig: "rig-a", pane: "qa1", WalkFixtures.shapes, pageSize: 50)
        server.setTranscript(rig: WalkFixtures.longRig, pane: WalkFixtures.longPane, WalkFixtures.long(120), pageSize: 50)
        server.setTranscript(rig: "rig-b", pane: "arch", WalkFixtures.tall, pageSize: 50)
    }

    override func tearDown() async throws {
        await MainActor.run {
            XCUIDevice.shared.appearance = .dark
            XCUIDevice.shared.orientation = .portrait
        }
        server?.stop()
    }

    // MARK: Pinned

    func testPinned() throws {
        launch()
        see("the release")
        try stop("pinned")
        app.buttons["Edit"].tap()
        try stop("pinned-edit")
        app.buttons["Done"].tap()
        pause(1)
        let first = element("Rig A")
        slide(first)
        try stop("pinned-keys")
        if app.buttons["Rename"].exists { app.buttons["Rename"].tap() }
        try stop("pinned-rename")
        if pad {
            if app.buttons["Cancel"].exists { app.buttons["Cancel"].tap() }
            element("Rig A").tap()
            see("Say cut or move")
            try stop("pinned-beside")
        }
    }

    func testPinnedWithNothingToShow() throws {
        server.pins = []
        launch(["-uitest-push-permission", "denied",
                "-uitest-push-tap", #"{"aps":{},"data":{"rig":"rig-a","pane":"eng9"}}"#])
        see("No pinned panes yet")
        pause(1)
        try stop("pinned-empty")
    }

    // MARK: films: what no still shows

    /// He reads higher up in a long reply while a reply, his own line from the
    /// Mac and the keyboard come in; then he goes down himself.
    func testFilm_ReadingWhileThingsComeIn() throws {
        launch()
        element("Rig A").tap()
        see("Say cut or move")
        conversation.swipeDown(velocity: .slow)
        let film = Film("film-reading")
        film.roll(1)
        func come(_ id: String, _ kind: String, _ text: String) {
            server.emit("transcript", #"{"rig":"rig-a","pane":"super","message":{"id":"\#(id)","kind":"\#(kind)","text":"\#(text)"}}"#)
        }
        come("f1", "agent", "The brackets came. All four are in bay two.")
        film.roll(2)
        come("f2", "nelson", "good, close it (typed on the Mac)")
        film.roll(2)
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        film.roll(2)
        if element("new below").exists { element("new below").tap() }
        film.roll(2)
        try film.save()
    }

    /// He reads in a pane with a half-typed message, leaves the app, and comes back.
    func testFilm_LeavingAndComingBack() throws {
        launch()
        app.buttons["Rigs"].tap()
        app.buttons["rig-a, 6 panes"].tap()
        pause(1)
        element("super · rig-a").tap()
        see("Say cut or move")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        field.typeText("move it to bay")
        conversation.swipeDown(velocity: .slow)
        let film = Film("film-back")
        film.roll(2)
        XCUIDevice.shared.press(.home)
        film.roll(2)
        app.activate()
        film.roll(4)
        try film.save()
    }

    /// Sending: one goes in, one does not and has its two keys.
    func testSending() throws {
        launch()
        element("Rig A").tap()
        see("Say cut or move")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        func say(_ text: String) {
            field.tap()
            field.typeText(text)
            app.buttons["Send"].tap()
            pause(2)
        }
        server.setSendVerdict(rig: "rig-a", pane: "super", SendResult(verdict: "refused", words: "super is not running"))
        say("move it to bay three")
        server.setSendVerdict(rig: "rig-a", pane: "super", SendResult(verdict: "not_delivered", words: "not submitted: your text is in super's box"))
        say("yes")
        try stop("send-failed")
        server.offline = true
        say("and label it")
        server.offline = false
        pause(22) // the feed's own retry, which then reads the conversation
        try stop("send-unknown")
    }

    // MARK: Rigs

    func testRigs() throws {
        // One rig whose status the service could not read: an empty list and its reason.
        let text = String(decoding: try JSONEncoder.service.encode(WalkFixtures.status), as: UTF8.self)
        server.setRawGET("status", text.replacingOccurrences(of: #"{"agents":[],"rig":"rig-d""#,
                                                             with: #"{"agents":[],"error":"initech status: context deadline exceeded","rig":"rig-d""#))
        launch()
        app.buttons["Rigs"].tap()
        see("rig-c, 9 panes")
        try stop("rigs")
        app.buttons["rig-a, 6 panes"].tap()
        pause(1)
        try stop("rigs-open")
        slide(element("eng1 · rig-a"))
        try stop("rigs-key")
        app.buttons["rig-d, could not be read"].tap()
        pause(1)
        try stop("rigs-unread")
    }

    // MARK: Waiting and Progress

    func testWaiting() throws {
        launch()
        app.buttons["Waiting"].tap()
        see("Release 2.4.0 tonight?")
        try stop("waiting")
        server.setRawGET("blockers", WalkFixtures.blockersQuiet)
        server.emit("blockers", "{}")
        see("Nothing waits on you")
        try stop("waiting-clear")
    }

    func testProgressWithNinetyEfforts() throws {
        launch()
        app.buttons["Progress"].tap()
        see("in flight")
        try stop("progress")
        list.swipeUp(velocity: .slow)
        pause(1)
        try stop("progress-mid")
        for _ in 0..<14 { list.swipeUp(velocity: .fast) }
        pause(1)
        try stop("progress-end")
        server.setRawGET("progress", "[]")
        app.buttons["Pinned"].tap()
        app.buttons["Progress"].tap()
        see("No effort is in flight")
        try stop("progress-empty")
    }

    // MARK: a pane

    func testPaneShapes() throws {
        launch()
        element("Rig A").tap()
        see("Say cut or move")
        try stop("pane-shapes")
        conversation.swipeDown(velocity: .slow)
        pause(1)
        try stop("pane-shapes-up")
        conversation.swipeDown(velocity: .fast)
        pause(1)
        try stop("pane-shapes-top")
    }

    func testPaneLong() throws {
        launch()
        element("Integration and release").tap()
        see("entry 120:")
        try stop("pane-long")
        let older = app.buttons["Show older messages"]
        for _ in 0..<20 where !older.isHittable { conversation.swipeDown(velocity: .fast) }
        pause(1)
        try stop("pane-older-before")
        older.tap()
        pause(3)
        try stop("pane-older-after")
        entry(121, to: 124)
        pause(2)
        try stop("pane-newbelow")
    }

    func testPaneWithATallReply() throws {
        launch()
        element("drawings").tap()
        see("Shelf 160")
        try stop("pane-tall")
        server.emit("transcript", #"{"rig":"rig-b","pane":"arch","message":{"id":"t3","at":null,"kind":"agent","text":"One more line, after the tall one.","footer":null,"tool":null}}"#)
        pause(3)
        try stop("pane-tall-next")
    }

    /// A pane at a dialog, with a long list strip, and then the keyboard up.
    func testPaneCrowded() throws {
        launch()
        element("the release").tap()
        see("Do you want to proceed?")
        try stop("pane-crowded")
        app.textViews["Message"].exists ? app.textViews["Message"].tap() : app.textFields["Message"].tap()
        pause(2)
        try stop("pane-crowded-keys")
    }

    func testPaneOddOnes() throws {
        server.refuseConversation(rig: "rig-z", pane: "super", code: 404, error: "no running rig rig-z")
        server.setSendVerdict(rig: "rig-b", pane: "arch", SendResult(verdict: "not_delivered", words: "not delivered to arch: its input box holds text you typed, and it is never typed over"))
        server.servePages(rig: "rig-a", pane: "super", ["": Data(#"{"messages": 7}"#.utf8)])
        launch()
        element("qa1").tap()
        see("unsent in its input box")
        try stop("pane-unsent")
        back()
        // A long text left in the box, with a list strip under it.
        var full = WalkFixtures.status
        for r in full.rigs.indices { for a in full.rigs[r].agents.indices where full.rigs[r].agents[a].role == "qa1" {
            full.rigs[r].agents[a].draft = (1...9).map { "line \($0) of a long text left in the box, which nobody has sent yet" }.joined(separator: "\n")
            full.rigs[r].agents[a].strip = ["#1 Keep the old label printer? Recommended: no.", "#2 Order two spare brackets with the next van? Recommended: yes, they are on every site."]
        } }
        server.status = full
        launch()
        element("qa1").tap()
        see("unsent in its input box")
        try stop("pane-bands")
        back()
        element("the old workshop").tap()
        see("Could not read")
        try stop("pane-gone")
        back()
        element("Rig A").tap()
        see("Could not read")
        try stop("pane-unreadable")
        back()
        element("drawings").tap()
        see("Shelf 160")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        field.typeText("put shelf 12 back")
        app.buttons["Send"].tap()
        pause(2)
        try stop("pane-notsent")
        back()
        app.buttons["Rigs"].tap()
        app.buttons["rig-c, 9 panes"].tap()
        pause(1)
        element("eng1 · rig-c").tap()
        see("Nothing in this pane's conversation yet")
        try stop("pane-empty")
    }

    // MARK: the connection

    func testASlowMac() throws {
        server.answerDelay = 50
        launch()
        pause(5)
        try stop("slow-pinned")
        for (key, name) in [("Rigs", "slow-rigs"), ("Waiting", "slow-waiting"), ("Progress", "slow-progress")] {
            app.buttons[key].tap()
            pause(4)
            try stop(name)
        }
    }

    func testAMacThatIsGoneAndComesBack() throws {
        server.offline = true
        launch()
        see("The Mac did not answer")
        try stop("gone-pinned")
        for (key, name) in [("Rigs", "gone-rigs"), ("Waiting", "gone-waiting"), ("Progress", "gone-progress")] {
            app.buttons[key].tap()
            pause(2)
            try stop(name)
        }
        server.offline = false
        app.buttons["Pinned"].tap()
        pause(25) // the feed's own retry, which waits up to sixteen seconds by now
        try stop("back-pinned")
    }

    func testAPaneWhoseMacGoes() throws {
        launch()
        element("Rig A").tap()
        see("Say cut or move")
        server.offline = true
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        field.typeText("move it to bay three")
        app.buttons["Send"].tap()
        pause(3)
        try stop("gone-pane")
    }

    func testAnswersTheAppCannotRead() throws {
        server.setRawGET("status", #"{"rigs": 7}"#)
        server.setRawGET("blockers", #"[{"rig": 1}]"#)
        server.setRawGET("progress", #"{"efforts": []}"#)
        launch()
        see("The Mac did not answer")
        try stop("unread-pinned")
        app.buttons["Waiting"].tap()
        see("could not be read")
        try stop("unread-waiting")
        app.buttons["Progress"].tap()
        see("could not be read")
        try stop("unread-progress")
    }

    func testARefusedToken() throws {
        launch(pairing: server.pairingURL.replacingOccurrences(of: "token=fixture", with: "token=another"), waitForHome: false)
        _ = app.alerts.firstMatch.waitForExistence(timeout: 15)
        try stop("refused-token")
    }

    // MARK: leaving and coming back

    /// He opens a pane from Rigs, types half a message, goes home and comes back.
    func testBackFromTheHomeScreen() throws {
        launch()
        app.buttons["Rigs"].tap()
        app.buttons["rig-a, 6 panes"].tap()
        pause(1)
        element("super · rig-a").tap()
        see("Say cut or move")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        field.typeText("move it to bay")
        try stop("leaving")
        XCUIDevice.shared.press(.home)
        pause(2)
        app.activate()
        pause(4)
        try stop("returning")
    }

    /// A push for a waiting question, tapped while a pane is open.
    func testABeadPushOverAnOpenPane() throws {
        launch(permission: false)
        let allow = springboard.buttons["Allow"]
        if allow.waitForExistence(timeout: 15) {
            try stop("ask-notifications")
            allow.tap()
        }
        element("Rig A").tap()
        see("Say cut or move")
        try deliver(#"{"Simulator Target Bundle":"co.nmelo.initech","aps":{"alert":{"title":"initech: rig-a","body":"rga-d00r"},"sound":"default"},"data":{"rig":"rig-a","bead":"rga-d00r","reason":"nelson"}}"#)
        let banner = springboard.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "initech: rig-a")).firstMatch
        if banner.waitForExistence(timeout: 15) {
            try stop("push-banner")
            banner.tap()
        }
        pause(3)
        try stop("push-opened")
    }

    // MARK: the lock and pairing, as they are

    func testLockAndPairing() throws {
        launch(["-initech-debug-screen", "lock"], waitForHome: false)
        _ = app.buttons["Unlock"].waitForExistence(timeout: 15)
        try stop("lock")
        unpaired()
        try stop("pairing")
        let field = app.textFields.firstMatch
        if field.exists {
            field.tap()
            field.typeText("not a pairing line\n")
            pause(1)
            try stop("pairing-wrong")
        }
    }

    // MARK: the largest text

    func testTheLargestText() throws {
        launch(biggest)
        pause(1)
        try stop("big-pinned")
        for (key, name) in [("Rigs", "big-rigs"), ("Waiting", "big-waiting"), ("Progress", "big-progress")] {
            if app.buttons[key].isHittable { app.buttons[key].tap() }
            pause(2)
            try stop(name)
        }
    }

    func testTheLargestTextInAPane() throws {
        launch(biggest)
        element("Rig A").tap()
        pause(3)
        try stop("big-pane")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        if field.isHittable { field.tap() }
        pause(2)
        try stop("big-pane-keys")
        launch(biggest + ["-initech-debug-show", "rename"])
        pause(2)
        try stop("big-rename")
        launch(biggest + ["-initech-debug-screen", "lock"], waitForHome: false)
        pause(2)
        try stop("big-lock")
        unpaired(biggest)
        try stop("big-pairing")
    }

    /// The largest of the ordinary text sizes: a step many people set.
    func testLargeText() throws {
        launch(["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryXXXL"])
        pause(1)
        try stop("large-pinned")
        app.buttons["Rigs"].tap()
        app.buttons["rig-a, 6 panes"].tap()
        pause(1)
        try stop("large-rigs")
        app.buttons["Pinned"].tap()
        element("Integration and release").tap()
        pause(2)
        try stop("large-pane")
        // The step before, where the header still has its context blocks.
        launch(["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryXXL"])
        element("Integration and release").tap()
        pause(2)
        try stop("header-xxl")
    }

    // MARK: light mode, and an iPad on its side

    func testLightMode() throws {
        XCUIDevice.shared.appearance = .light
        launch()
        element("Rig A").tap()
        see("Say cut or move")
        try stop("light-pane")
        launch(["-initech-debug-screen", "lock"], waitForHome: false)
        pause(2)
        try stop("light-lock")
        unpaired()
        try stop("light-pairing")
    }

    /// The list folded away on iPad, upright and on its side.
    func testProbeEnd() throws {
        for v in 0...1 {
            let file = NSTemporaryDirectory() + "end-\(v).txt"
            XCUIDevice.shared.orientation = .portrait
            launch(["-trace", file, "-variant", "\(v)"])
            element("Rig A").tap()
            see("Say cut or move")
            pause(2)
            let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
            func read() -> [Substring] { ((try? String(contentsOfFile: file, encoding: .utf8)) ?? "no trace").split(separator: "\n") }
            func said(_ what: String) {
                let last = element("Nothing else changed")
                print("PROBE end v\(v) \(what) gap \(last.exists ? field.frame.minY - last.frame.maxY : -999) window \(app.windows.firstMatch.frame.size) key \(app.buttons["FoldKey"].frame.minX) pinned exists \(app.buttons["Pinned"].exists) hittable \(app.buttons["Pinned"].exists && app.buttons["Pinned"].isHittable) at \(app.buttons["Pinned"].exists ? app.buttons["Pinned"].frame : .zero)")
            }
            said("open")
            var seen = read().count
            for (name, act) in [("fold", { self.app.buttons["FoldKey"].tap() }), ("unfold", { self.app.buttons["FoldKey"].tap() }),
                                ("side", { XCUIDevice.shared.orientation = .landscapeLeft }), ("side-fold", { self.app.buttons["FoldKey"].tap() }),
                                ("side-unfold", { self.app.buttons["FoldKey"].tap() }), ("upright", { XCUIDevice.shared.orientation = .portrait })] as [(String, () -> Void)] {
                act()
                pause(3)
                said(name)
                let all = read()
                for l in all[min(seen, all.count)...].suffix(60) { print("PROBE end v\(v) \(name) | \(l)") }
                seen = all.count
            }
        }
    }

    func testFoldedList() throws {
        try XCTSkipIf(!pad, "iPad only")
        launch()
        element("Rig A").tap()
        see("Say cut or move")
        try stop("fold-open")
        app.buttons["FoldKey"].tap()
        pause(2)
        try stop("fold-away")
        XCUIDevice.shared.orientation = .landscapeLeft
        pause(2)
        try stop("fold-away-side")
        app.buttons["FoldKey"].tap()
        pause(2)
        try stop("fold-open-side")
    }

    func testAnIPadOnItsSide() throws {
        try XCTSkipIf(!pad, "the iPhone app is upright only")
        XCUIDevice.shared.orientation = .landscapeLeft
        launch()
        element("the release").tap()
        see("Do you want to proceed?")
        try stop("side-crowded")
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        field.tap()
        pause(2)
        try stop("side-crowded-keys")
        app.buttons["Progress"].tap()
        see("in flight")
        try stop("side-progress")
        app.buttons["Rigs"].tap()
        app.buttons["rig-c, 9 panes"].tap()
        pause(1)
        try stop("side-rigs")
        XCUIDevice.shared.orientation = .portrait
        pause(2)
        try stop("turned-rigs")
    }

    // MARK: helpers

    private var list: XCUIElement {
        app.collectionViews.firstMatch.exists ? app.collectionViews.firstMatch : app.scrollViews.firstMatch
    }

    /// conversation is the open pane's scroll: the last large one, since a list may sit beside it.
    private var conversation: XCUIElement {
        let all = app.scrollViews.allElementsBoundByIndex.filter { $0.frame.height > 200 }
        return all.max { $0.frame.height * $0.frame.width < $1.frame.height * $1.frame.width } ?? app.scrollViews.firstMatch
    }

    private func launch(_ more: [String] = [], pairing: String? = nil, permission: Bool = true, waitForHome: Bool = true) {
        app = XCUIApplication()
        app.launchArguments = ["-uitest-pairing", pairing ?? server.pairingURL]
        if permission && !more.contains("-uitest-push-permission") { app.launchArguments += ["-uitest-push-permission", "allowed"] }
        app.launchArguments += more
        app.launch()
        if waitForHome { XCTAssertTrue(app.buttons["Pinned"].waitForExistence(timeout: 30), "home did not open") }
    }

    /// unpaired opens the app with no pairing, on the pairing screen.
    private func unpaired(_ more: [String] = []) {
        app = XCUIApplication()
        app.launchArguments = more
        app.launch()
        _ = app.textFields.firstMatch.waitForExistence(timeout: 15)
        pause(1)
    }

    private func element(_ text: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", text)).firstMatch
    }

    /// see waits for a text to be on screen; one that never comes is said, and the walk goes on to its picture.
    private func see(_ text: String) {
        if !element(text).waitForExistence(timeout: 12) { print("walk: did not see \"\(text)\"") }
    }

    private func back() {
        if app.buttons["BackButton"].exists { app.buttons["BackButton"].tap() }
        pause(1)
    }

    /// slide moves a row left just far enough to show its keys.
    private func slide(_ row: XCUIElement) {
        guard row.waitForExistence(timeout: 10) else { return print("walk: no row to slide") }
        row.coordinate(withNormalizedOffset: CGVector(dx: 0.8, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: row.coordinate(withNormalizedOffset: CGVector(dx: 0.45, dy: 0.5)))
        pause(1)
    }

    private func entry(_ from: Int, to: Int) {
        for i in from...to {
            server.emit("transcript", #"{"rig":"\#(WalkFixtures.longRig)","pane":"\#(WalkFixtures.longPane)","message":{"id":"m\#(i)","at":null,"kind":"agent","text":"entry \#(i): came in while he was reading","footer":null,"tool":null}}"#)
        }
    }

    private func deliver(_ body: String) throws {
        guard let dir = ProcessInfo.processInfo.environment["PUSH_DIR"], !dir.isEmpty else { return }
        try Data(body.utf8).write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(UUID().uuidString).apns"))
    }

    /// pause lets the screen settle before a picture: nothing is decided by it.
    private func pause(_ seconds: TimeInterval) { RunLoop.current.run(until: Date().addingTimeInterval(seconds)) }

    /// stop hands the screen to the Mac's script for its picture (see ScreenshotTests).
    private func stop(_ name: String) throws {
        guard let dir = ProcessInfo.processInfo.environment["SHOT_DIR"], !dir.isEmpty else { return }
        let fm = FileManager.default
        fm.createFile(atPath: "\(dir)/\(name).ready", contents: nil)
        let deadline = Date().addingTimeInterval(60)
        while !fm.fileExists(atPath: "\(dir)/\(name).done") {
            if Date() > deadline { XCTFail("no screenshot taken of \(name) in 60 s"); return }
            Thread.sleep(forTimeInterval: 0.2)
        }
    }
}

/// Film is a short recording made of screenshots, saved as one moving PNG
/// where the run collects its pictures.
final class Film {
    private let name: String
    private var frames: [(image: CGImage, at: Date)] = []

    init(_ name: String) { self.name = name }

    /// roll records for so many seconds, as fast as the simulator gives pictures.
    func roll(_ seconds: TimeInterval) {
        let end = Date().addingTimeInterval(seconds)
        repeat {
            let shot = XCUIScreen.main.screenshot().image
            let size = CGSize(width: 420, height: 420 * shot.size.height / shot.size.width)
            let format = UIGraphicsImageRendererFormat()
            format.scale = 1
            let small = UIGraphicsImageRenderer(size: size, format: format).image { _ in shot.draw(in: CGRect(origin: .zero, size: size)) }
            if let image = small.cgImage { frames.append((image, Date())) }
        } while Date() < end
    }

    func save() throws {
        let dir = try XCTUnwrap(ProcessInfo.processInfo.environment["SHOT_DIR"])
        let url = URL(fileURLWithPath: dir).appendingPathComponent("\(name).png")
        let out = try XCTUnwrap(CGImageDestinationCreateWithURL(url as CFURL, UTType.png.identifier as CFString, frames.count, nil))
        CGImageDestinationSetProperties(out, [kCGImagePropertyPNGDictionary: [kCGImagePropertyAPNGLoopCount: 1]] as CFDictionary)
        for (i, f) in frames.enumerated() {
            let next = i + 1 < frames.count ? frames[i + 1].at : f.at.addingTimeInterval(1)
            CGImageDestinationAddImage(out, f.image, [kCGImagePropertyPNGDictionary: [kCGImagePropertyAPNGDelayTime: next.timeIntervalSince(f.at)]] as CFDictionary)
        }
        XCTAssertTrue(CGImageDestinationFinalize(out), "the film \(name) was not written")
    }
}

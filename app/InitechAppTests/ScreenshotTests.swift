import XCTest
import SwiftUI
import UIKit
@testable import InitechApp
@testable import InitechCore

/// ScreenshotTests renders the Blockers and Progress views with fixture data
/// in a window of the test host (inside the simulator, never on the Mac's
/// screen) and writes each as a PNG to SHOT_DIR when the run sets it
/// (xcodebuild passes TEST_RUNNER_SHOT_DIR through as SHOT_DIR).
@MainActor
final class ScreenshotTests: XCTestCase {
    func testBlockersAndProgressRender() async throws {
        let rigs = try JSONDecoder.service.decode([RigBlockers].self, from: Data(shotBlockersJSON.utf8))
        let blockers = BlockersModel(source: FakeBlockers(rigs))
        let reports = try JSONDecoder.service.decode([ProgressReport].self, from: Data(progressJSON.utf8))
        let progress = ProgressModel(source: FakeProgress(reports))

        let b = try await shot("blockers", NavigationStack { BlockersView(blockers: blockers) { _, _ in } })
        XCTAssertTrue(blockers.loaded, "the view read its model")
        XCTAssertEqual(blockers.sections.map(\.rig), ["initech", "rig-b"])
        let p = try await shot("progress", NavigationStack { EffortProgressView(progress: progress) })
        XCTAssertEqual(progress.cards.count, 1)
        XCTAssertFalse(b.isEmpty || p.isEmpty)
    }

    /// The real Panes screen over the fixture API: panes.png shows the Blockers
    /// and Progress entries a reader reaches both views from. No test presses them.
    func testPanesScreenRenders() async throws {
        let server = try FixtureServer()
        try await server.start()
        defer { server.stop() }
        server.status = StatusReply(rigs: [Fx.rig("initech", [Fx.agent("super", state: "running", beads: ["ini-r0q"], context: 65)])])
        server.pins = [Pin(rig: "initech", pane: "super", name: "initech super", order: 0)]
        let home = HomeModel(service: HTTPService(pairing: server.pairing, retryDelay: .milliseconds(50)))
        defer { home.stopFeed() }
        let png = try await shot("panes", MainView(home: home, push: PushRegistrar(asking: FakeAsking(.allowed), memory: MemoryTokens()) { _ in }, inbox: PushInbox()) {})
        XCTAssertEqual(home.rows.map(\.name), ["initech super"], "the screen read the fixture")
        XCTAssertFalse(png.isEmpty)
    }

    /// An iPad gives the app a narrow window in Split View, where the list and
    /// the pane stack as on a phone. No test can drag the divider, so the whole
    /// app is hosted in a window of that width: with the list, then a pane.
    func testANarrowIPadWindowRenders() async throws {
        try XCTSkipIf(UIDevice.current.userInterfaceIdiom != .pad, "only an iPad gives the app a narrow window")
        let server = try FixtureServer()
        try await server.start()
        defer { server.stop() }
        server.status = StatusReply(rigs: [Fx.rig("initech", [Fx.agent("super", state: "running", beads: ["ini-r0q"], context: 65)])])
        server.pins = [Pin(rig: "initech", pane: "super", name: "initech super", order: 0)]
        server.setTranscript(rig: "initech", pane: "super", [Message(id: "1", at: nil, kind: .agent, text: "The narrow window shows one screen at a time.", footer: nil, tool: nil)], pageSize: 50)
        let home = HomeModel(service: HTTPService(pairing: server.pairing, retryDelay: .milliseconds(50)))
        defer { home.stopFeed() }
        func app() -> MainView {
            MainView(home: home, push: PushRegistrar(asking: FakeAsking(.allowed), memory: MemoryTokens()) { _ in }, inbox: PushInbox()) {}
        }
        let list = try await shot("narrow-pinned", app(), narrow: true)
        home.open(PaneRef(rig: "initech", pane: "super"))
        let pane = try await shot("narrow-pane", app(), narrow: true)
        XCTAssertFalse(list.isEmpty || pane.isEmpty)
    }

    /// shot hosts the view full screen, or as wide as a third of an iPad, lets
    /// it load, and returns its PNG.
    func shot<V: View>(_ name: String, _ view: V, narrow: Bool = false) async throws -> Data {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        if narrow {
            window.frame.size.width = 375
            window.traitOverrides.horizontalSizeClass = .compact
        }
        window.rootViewController = UIHostingController(rootView: view)
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        try await Task.sleep(for: .milliseconds(800)) // the view's .task reload and a layout pass
        let image = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
        }
        let png = try XCTUnwrap(image.pngData())
        if let dir = ProcessInfo.processInfo.environment["SHOT_DIR"], !dir.isEmpty {
            try png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
        }
        return png
    }
}

/// shotBlockersJSON is one of each row kind: a waiting item with and without
/// a recommendation, two stuck panes, and a quiet rig.
let shotBlockersJSON = """
[{"rig":"initech","waiting":[{"pane":"super","text":"Your go for the v2.50 patch release","recommendation":"ship it: two fixes, both QA passed"},\
{"pane":"super","text":"Keep the old pairing link working for a week?","recommendation":""}],\
"stuck":[{"pane":"eng4","reason":"permission prompt open"},{"pane":"eng2","reason":"ini-a1 quiet 1h40m, its owner idle"}],"quiet":false},\
{"rig":"rig-b","waiting":[],"stuck":[],"quiet":true}]
"""

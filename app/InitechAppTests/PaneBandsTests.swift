import SwiftUI
import UIKit
import XCTest
@testable import InitechApp
@testable import InitechCore

/// The bands under a conversation: what the pane's own screen shows, and the
/// text left unsent in its input box.
@MainActor
final class PaneBandsTests: XCTestCase {
    /// hosted lays a view out in a window and returns its first scroll view.
    private func hosted(_ view: some View) async throws -> (UIWindow, UIScrollView) {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: VStack { Spacer(); view })
        window.makeKeyAndVisible()
        func find(_ v: UIView) -> UIScrollView? { (v as? UIScrollView) ?? v.subviews.lazy.compactMap(find).first }
        try await waitForMain { find(window).map { $0.contentSize.height > 0 } ?? false }
        return (window, try XCTUnwrap(find(window)))
    }

    private static let dialog = ["Bash command", ""] + (1...40).map { "  step \($0)" } + ["Do you want to proceed?", "❯ 1. Yes", "  2. No"]

    /// The answers of a dialog stand on its last lines: they are what shows.
    func testADialogTallerThanItsBand_ShowsItsLastLines() async throws {
        let (window, scroll) = try await hosted(ScreenLines(title: "on its screen now", lines: Self.dialog))
        defer { window.isHidden = true }
        XCTAssertGreaterThan(scroll.contentSize.height, scroll.bounds.height + 50, "control: the dialog is taller than the band")
        try await waitForMain { scroll.contentOffset.y + scroll.bounds.height >= scroll.contentSize.height - 1 }
    }

    /// The same in the app itself: a pane opened over the list, whose dialog is
    /// taller and wider than its band.
    func testAnOpenPanesDialog_ShowsItsAnswers() async throws {
        let server = try FixtureServer()
        try await server.start()
        defer { server.stop() }
        let ref = PaneRef(rig: "rig-a", pane: "eng1")
        let lines = ["Bash command", "", "  make release VERSION=2.4.0 && scripts/publish.sh --channel stable --notes notes/2.4.0.md", "  Publish the release", "",
                     "This command requires approval", "", "Do you want to proceed?", "❯ 1. Yes",
                     "  2. Yes, and don't ask again for make release commands in /work/rig-a", "  3. No, and tell Claude what to do differently (esc)"]
        server.status = StatusReply(rigs: [Fx.rig("rig-a", [Fx.agent("eng1", state: "waiting", beads: nil, context: 5, banner: "dialog", screen: lines)])])
        server.pins = [Pin(rig: "rig-a", pane: "eng1", name: "eng1", order: 0)]
        server.setTranscript(rig: "rig-a", pane: "eng1", [Fx.msg("m1", .agent, "hi")], pageSize: 50)
        let home = HomeModel(service: HTTPService(pairing: server.pairing))
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: MainView(home: home, push: PushRegistrar(asking: FakeAsking(.denied), memory: MemoryTokens()) { _ in }, inbox: PushInbox()) {})
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        try await waitForMain { home.row(for: ref) != nil }
        home.open(ref)
        func all(_ v: UIView) -> [UIScrollView] { ((v as? UIScrollView).map { [$0] } ?? []) + v.subviews.flatMap(all) }
        // The band is the one scroll view that is low, and taller inside than out.
        func band() -> UIScrollView? { all(window).first { $0.bounds.height > 20 && $0.bounds.height <= 151 && $0.contentSize.height > $0.bounds.height + 10 } }
        try await waitForMain { band() != nil }
        try await waitForMain { band().map { $0.contentOffset.y + $0.bounds.height >= $0.contentSize.height - 1 } ?? false }
    }
}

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

    private static let dialog = ["Bash command", ""] + (1...20).map { "  step \($0)" } + ["Do you want to proceed?", "❯ 1. Yes", "  2. No"]

    /// The answers of a dialog stand on its last lines: they are what shows.
    func testADialogTallerThanItsBand_ShowsItsLastLines() async throws {
        let (window, scroll) = try await hosted(ScreenLines(title: "on its screen now", lines: Self.dialog, most: 120))
        defer { window.isHidden = true }
        XCTAssertGreaterThan(scroll.contentSize.height, scroll.bounds.height + 50, "control: the dialog is taller than the band")
        try await waitForMain { scroll.contentOffset.y + scroll.bounds.height >= scroll.contentSize.height - 1 }
    }

    /// An unsent text is read from its start.
    func testAnUnsentTextTallerThanItsBand_ShowsItsFirstLines() async throws {
        let (window, scroll) = try await hosted(ScreenLines(title: "unsent in its input box", lines: Self.dialog, most: 120, from: .topLeading))
        defer { window.isHidden = true }
        XCTAssertEqual(scroll.contentOffset.y, 0, accuracy: 1)
    }

    /// The service sends the unsent text whole; the screen's last lines hold only its end.
    func testAnUnsentText_IsTheServicesWholeText_NotTheEndCutFromTheScreen() async {
        let ref = PaneRef(rig: "rig-a", pane: "qa1")
        let mac = StubMac()
        var qa = Fx.agent("qa1", state: "pending", beads: nil, context: 5)
        qa.draft = "first line\nsecond line"
        qa.screen = ["second line"]
        mac.held = [Pin(rig: "rig-a", pane: "qa1", name: "qa1", order: 0)]
        mac.rigsNow = [Fx.rig("rig-a", [qa])]
        let home = HomeModel(service: mac)
        await home.reload()
        let view = PaneView(model: PaneModel(service: mac, ref: ref), home: home)
        XCTAssertEqual(view.unsent, ["first line", "second line"])
        await home.apply(.paneState(rig: "rig-a", pane: "qa1", from: "pending", to: "idle", banner: "none"))
        XCTAssertNil(view.unsent, "the text was sent, and the band still shows it")
    }
}

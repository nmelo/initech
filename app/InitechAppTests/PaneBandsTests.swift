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

    /// The line under a pane's name at every text size the header allows, on the
    /// narrowest iPhone and wider: the characters counted for it really fit, so
    /// the state and the engine are never cut by the screen.
    func testTheHeadersLine_FitsWhatWasCountedForIt() throws {
        let word = EngineWord(engine: "codex", model: "gpt-6.3-astra-long-model-name-of-the-year")
        for size in [DynamicTypeSize.large, .xxLarge, .xxxLarge] {
            let category: UIContentSizeCategory = size == .large ? .large : size == .xxLarge ? .extraExtraLarge : .extraExtraExtraLarge
            let points = UIFont.preferredFont(forTextStyle: .caption2, compatibleWith: UITraitCollection(preferredContentSizeCategory: category)).pointSize
            let font = UIFont.monospacedSystemFont(ofSize: points, weight: .regular)
            let column = UIFontMetrics(forTextStyle: .caption2).scaledValue(for: 6.9, compatibleWith: UITraitCollection(preferredContentSizeCategory: category))
            for width in [205.0, 260, 330, 560] {
                let line = HeaderLine.fit(state: "working", place: "integration-and-release-engineer-two@warehouse", word: word, columns: Int(width / column))
                let needs = (line as NSString).size(withAttributes: [.font: font]).width
                XCTAssertTrue(line.hasPrefix("working") && line.contains(" · codex"), line)
                XCTAssertLessThanOrEqual(needs, width, "\(size), \(width) wide: \(line)")
            }
        }
    }

    /// An unsent text is read from its start.
    func testAnUnsentTextTallerThanItsBand_ShowsItsFirstLines() async throws {
        let (window, scroll) = try await hosted(ScreenLines(title: "unsent in its input box", lines: Self.dialog, most: 120, from: .topLeading))
        defer { window.isHidden = true }
        XCTAssertEqual(scroll.contentOffset.y, 0, accuracy: 1)
    }

    /// The list strip on the narrowest iPhone, the widest, and an iPad's pane,
    /// at ordinary and the largest text, with one line, two, and ten of 300
    /// characters, with room and with the keyboard up: it keeps to the width,
    /// takes no more than its share of the height, and what does not fit is
    /// there by scrolling inside it.
    func testTheListStrip_FitsAtEverySize_AndCutsNothing() async throws {
        let long = String(repeating: "Renew the signing certificate? Recommend yes. ", count: 7).prefix(300)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        func find(_ v: UIView) -> UIScrollView? { (v as? UIScrollView) ?? v.subviews.lazy.compactMap(find).first }
        for width in [320.0, 375, 440, 834] {
            for text in [DynamicTypeSize.large, .accessibility5] {
                for count in [1, 2, 10] {
                    for height in [700.0, 330] {
                        let what = "\(width) wide, \(height) high, \(count) lines, \(text)"
                        let most = PaneRoom(height: height).strip
                        let host = UIHostingController(rootView: VStack(spacing: 0) {
                            Spacer(minLength: 0)
                            StripView(items: (1...count).map { "#\($0) \(long)" }, most: most)
                        }.frame(width: width, height: height).dynamicTypeSize(text))
                        let window = UIWindow(windowScene: scene)
                        window.frame = CGRect(x: 0, y: 0, width: width, height: height)
                        window.rootViewController = host
                        window.isHidden = false
                        window.layoutIfNeeded()
                        try await waitForMain { find(host.view).map { $0.contentSize.height > 0 } ?? false }
                        let strip = try XCTUnwrap(find(host.view), what)
                        XCTAssertLessThanOrEqual(strip.contentSize.width, strip.bounds.width + 0.5, "wider than the screen: \(what)")
                        XCTAssertLessThanOrEqual(strip.bounds.height, most + 0.5, "more than its share: \(what)")
                        XCTAssertGreaterThanOrEqual(height - strip.bounds.height, height * 0.5, "no room left for the conversation: \(what)")
                        // Nothing is cut: the content is at least as tall as its characters need at this width.
                        let font = UIFont.monospacedSystemFont(ofSize: UIFont.preferredFont(forTextStyle: .footnote, compatibleWith: UITraitCollection(preferredContentSizeCategory: text == .large ? .large : .accessibilityExtraExtraExtraLarge)).pointSize, weight: .regular)
                        let perLine = (width - 32) / ("0" as NSString).size(withAttributes: [.font: font]).width
                        let need = (300 / perLine).rounded(.down) * font.lineHeight * Double(count)
                        XCTAssertGreaterThanOrEqual(strip.contentSize.height, need * 0.95, "text is cut: \(what)")
                        if strip.contentSize.height > strip.bounds.height + 1 { XCTAssertTrue(strip.isScrollEnabled, "it does not scroll: \(what)") }
                        window.isHidden = true
                    }
                }
            }
        }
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

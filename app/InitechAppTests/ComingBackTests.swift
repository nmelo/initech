import SwiftUI
import UIKit
import XCTest
@testable import InitechApp
@testable import InitechCore

/// The pane taken off the screen by the lock and put back by the unlock, in a
/// window: what is kept as it goes, and where it stands when it is back.
@MainActor
final class ComingBackTests: XCTestCase {
    private let ref = PaneRef(rig: "rig-a", pane: "eng1")

    private func conversation(in window: UIWindow) -> UIScrollView? {
        func all(_ v: UIView) -> [UIScrollView] { ((v as? UIScrollView).map { [$0] } ?? []) + v.subviews.flatMap(all) }
        return all(window).filter { $0.bounds.height > 200 && $0.contentSize.height > 1500 }.max { $0.contentSize.height < $1.contentSize.height }
    }

    /// shown puts the app in a window, as the unlock does.
    private func shown(_ home: HomeModel, _ inbox: PushInbox, _ place: Place) throws -> (UIWindow, UIHostingController<AnyView>) {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        let host = UIHostingController(rootView: AnyView(MainView(
            home: home, push: PushRegistrar(asking: FakeAsking(.denied), memory: MemoryTokens()) { _ in }, inbox: inbox, place: place) {}
            .environment(\.scenePhase, .active)))
        window.rootViewController = host
        window.makeKeyAndVisible()
        return (window, host)
    }

    /// The first look after the unlock could not read his rig: he stays in the
    /// pane he was in, and nothing says it stopped. Read and gone, it does.
    func testAKeptPane_StaysOpen_WhenItsRigCouldNotBeRead() async throws {
        for unread in [true, false] {
            let mac = StubMac(), place = Place(), inbox = PushInbox()
            var rig = Fx.rig("rig-a", [])
            rig.error = unread ? "initech status: context deadline exceeded" : nil
            mac.rigsNow = [rig]
            mac.pages = [Conversation(session: "s", messages: [Fx.msg("m1", .agent, "hi")], startReached: true, before: 0)]
            place.opened(ref)
            let home = HomeModel(service: mac)
            let (window, _) = try shown(home, inbox, place)
            defer { window.isHidden = true }
            try await waitForMain { mac.feeds > 0 && (unread || inbox.notice != nil) }
            for _ in 0..<50 { await Task.yield() }
            XCTAssertEqual(home.selection, unread ? ref : nil)
            XCTAssertEqual(inbox.notice, unread ? nil : "eng1 is no longer running in rig-a.")
        }
    }

    /// The line about a pane that stopped is about the last push; it leaves once he opens another pane.
    func testTheLineAboutAStoppedPane_LeavesWhenHeOpensOne() async throws {
        let mac = StubMac(), inbox = PushInbox()
        mac.rigsNow = [Fx.rig("rig-a", [Fx.agent("eng1", state: "idle", beads: nil, context: 5)])]
        mac.pages = [Conversation(session: "s", messages: [Fx.msg("m1", .agent, "hi")], startReached: true, before: 0)]
        inbox.tap(.pane(PaneRef(rig: "rig-a", pane: "eng9")))
        let home = HomeModel(service: mac)
        let (window, _) = try shown(home, inbox, Place())
        defer { window.isHidden = true }
        try await waitForMain { inbox.notice == "eng9 is no longer running in rig-a." }
        home.open(ref)
        try await waitForMain { inbox.notice == nil }
    }

    /// The app locks while the first read is still out: the view is gone, so it
    /// opens no feed behind the lock and leaves a tapped push for the next one.
    func testALockDuringTheFirstRead_OpensNoFeed_AndKeepsATappedPush() async throws {
        let mac = StubMac(), inbox = PushInbox()
        mac.rigsNow = [Fx.rig("rig-a", [Fx.agent("eng1", state: "idle", beads: nil, context: 5)])]
        mac.holdStatus = true
        inbox.tap(.pane(ref))
        let (window, host) = try shown(HomeModel(service: mac), inbox, Place())
        defer { window.isHidden = true }
        try await waitForMain { mac.statusReads == 1 }
        host.rootView = AnyView(Color.black) // the lock
        for _ in 0..<50 { await Task.yield() }
        window.layoutIfNeeded()
        mac.letGo()
        for _ in 0..<500 { await Task.yield() }
        XCTAssertEqual(mac.feeds, 0, "a feed runs behind the lock")
        XCTAssertEqual(inbox.tapped, .pane(ref), "the locked app used up the push he tapped")
    }

    /// Room is how wide the line under test is, changed from outside as the layout does.
    private final class Room: ObservableObject { @Published var width: CGFloat = 130 }
    private struct Line: View {
        @ObservedObject var room: Room
        @State var draft = "move it to bay"
        var body: some View { VStack { Spacer(); InputBar(draft: $draft) { _ in } }.frame(width: room.width) }
    }

    /// The pane is a narrow strip for a moment as it comes back, and the line
    /// with his half-typed message in it is measured there. Wide again, one line
    /// of text stands in one line, not in the four it needed.
    func testAHalfTypedMessage_StandsInOneLine_OnceThereIsRoomForIt() async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        let room = Room()
        window.rootViewController = UIHostingController(rootView: Line(room: room))
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        func all(_ v: UIView) -> [UIView] { [v] + v.subviews.flatMap(all) }
        func height() -> CGFloat {
            all(window).first { ($0 as? UITextView)?.text == "move it to bay" || ($0 as? UITextField)?.text == "move it to bay" }?.bounds.height ?? 0
        }
        func settled() async throws -> CGFloat {
            var last: CGFloat = 0, same = 0
            try await waitForMain {
                same = height() > 0 && height() == last ? same + 1 : 0
                last = height()
                return same > 20
            }
            return last
        }
        let narrow = try await settled()
        XCTAssertGreaterThan(narrow, 40, "control: the narrow line is not taller than one line")
        room.width = 390
        let wide = try await settled()
        XCTAssertLessThan(wide, 40, "one line of text stands in a field \(wide) points tall")
    }

    func testTheLockTakesThePaneAway_AndTheUnlockPutsItBackWhereHeRead() async throws {
        let server = try FixtureServer()
        try await server.start()
        defer { server.stop() }
        server.status = StatusReply(rigs: [Fx.rig("rig-a", [Fx.agent("eng1", state: "idle", beads: nil, context: 5)])])
        server.pins = [Pin(rig: "rig-a", pane: "eng1", name: "eng1", order: 0)]
        server.setTranscript(rig: "rig-a", pane: "eng1", (1...120).map { Fx.msg("m\($0)", .agent, "entry \($0) of the transcript\nwith a second line\nand a third") }, pageSize: 50)
        let place = Place()
        place.opened(ref) // the app opens the pane it was in
        func app() -> AnyView {
            AnyView(MainView(home: HomeModel(service: HTTPService(pairing: server.pairing)),
                             push: PushRegistrar(asking: FakeAsking(.denied), memory: MemoryTokens()) { _ in }, inbox: PushInbox(), place: place) {}
                .environment(\.scenePhase, .active))
        }
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        let host = UIHostingController(rootView: app())
        window.rootViewController = host
        window.makeKeyAndVisible()
        defer { window.isHidden = true }

        func below(_ v: UIScrollView) -> CGFloat { v.contentSize.height - v.contentOffset.y - v.bounds.height }
        // The pane opens at its end; only from there can he scroll up.
        try await waitForMain { self.conversation(in: window).map { below($0) < 40 && $0.contentOffset.y > 700 } ?? false }
        for _ in 0..<5 { await Task.yield() }
        let first = try XCTUnwrap(conversation(in: window))
        first.setContentOffset(CGPoint(x: 0, y: first.contentOffset.y - 700), animated: false)
        // The place is written as the view lays itself out: taken once it has stopped changing.
        var last: Reading?, same = 0
        try await waitForMain {
            same = place.reading != nil && place.reading == last ? same + 1 : 0
            last = place.reading
            return same > 10
        }
        let read = try XCTUnwrap(place.reading)

        host.rootView = AnyView(Color.black) // the lock
        try await waitForMain { self.conversation(in: window) == nil }
        XCTAssertEqual(place.reading, read, "the place was lost as the pane went off the screen")

        host.rootView = app() // the unlock
        try await waitForMain { self.conversation(in: window) != nil }
        // The place is written again once the view stands: until then it is the kept one.
        let back = try XCTUnwrap(conversation(in: window))
        try await waitForMain { below(back) > 400 }
        try await waitForMain { place.reading.map { $0.id == read.id && abs($0.y - read.y) < 2 } ?? false }
    }
}

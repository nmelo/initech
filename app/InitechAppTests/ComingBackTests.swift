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

    /// A half-typed message comes back in a line of its own height. Filled before
    /// the screen has its width, the field measured itself for a narrow one and
    /// stood four lines tall over one line of text.
    func testAHalfTypedMessage_ComesBackOnOneLine() async throws {
        let server = try FixtureServer()
        try await server.start()
        defer { server.stop() }
        server.status = StatusReply(rigs: [Fx.rig("rig-a", [Fx.agent("eng1", state: "idle", beads: nil, context: 5)])])
        server.setTranscript(rig: "rig-a", pane: "eng1", [Fx.msg("m1", .agent, "hi")], pageSize: 50)
        let place = Place()
        place.opened(ref)
        place.keep("move it to bay", for: ref)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: MainView(
            home: HomeModel(service: HTTPService(pairing: server.pairing)),
            push: PushRegistrar(asking: FakeAsking(.denied), memory: MemoryTokens()) { _ in }, inbox: PushInbox(), place: place) {}
            .environment(\.scenePhase, .active))
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        func all(_ v: UIView) -> [UIView] { [v] + v.subviews.flatMap(all) }
        func field() -> UIView? {
            all(window).first { ($0 as? UITextView)?.text == "move it to bay" || ($0 as? UITextField)?.text == "move it to bay" }
        }
        try await waitForMain { field() != nil }
        // Its height once it has stopped changing.
        var last: CGFloat = 0, same = 0
        try await waitForMain {
            let now = field()?.bounds.height ?? 0
            same = now > 0 && now == last ? same + 1 : 0
            last = now
            return same > 20
        }
        XCTAssertLessThan(last, 40, "one line of text stands in a field \(last) points tall")
        XCTAssertEqual(place.draft(for: ref), "move it to bay", "putting it back lost it")
    }

    func testTheLockTakesThePaneAway_AndTheUnlockPutsItBackWhereHeRead() async throws {
        let server = try FixtureServer()
        try await server.start()
        defer { server.stop() }
        server.status = StatusReply(rigs: [Fx.rig("rig-a", [Fx.agent("eng1", state: "idle", beads: nil, context: 5)])])
        server.pins = [Pin(rig: "rig-a", pane: "eng1", name: "eng1", order: 0)]
        server.setTranscript(rig: "rig-a", pane: "eng1", (1...120).map { Fx.msg("m\($0)", .agent, "entry \($0) of the transcript") }, pageSize: 50)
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

import XCTest
@testable import InitechApp
@testable import InitechCore

/// Where he is in the app: kept beside the lock, in memory only, so coming
/// back after Face ID is coming back to the same place.
@MainActor
final class PlaceTests: XCTestCase {
    private let one = PaneRef(rig: "rig-a", pane: "eng1"), two = PaneRef(rig: "rig-b", pane: "eng1")
    private let paired = Pairing(host: "h", port: 1, token: "t", fingerprint: "fp")

    func testTwoPanes_KeepTwoTexts_AndNeitherShowsInTheOther() {
        let place = Place()
        place.keep("half a mess", for: one)
        place.keep("another", for: two)
        XCTAssertEqual(place.draft(for: one), "half a mess")
        XCTAssertEqual(place.draft(for: two), "another")
        XCTAssertEqual(place.draft(for: PaneRef(rig: "rig-a", pane: "eng2")), "")
        place.keep("", for: one) // sent, or rubbed out
        XCTAssertEqual(place.draft(for: one), "")
        XCTAssertEqual(place.draft(for: two), "another")
    }

    /// The lock takes MainView off the screen; the place outlives it.
    func testAfterALock_ThePlaceAndTheTextAreStillThere() {
        let place = Place()
        place.belong(to: paired)
        place.tab = .rigs
        place.opened(one)
        place.reading = "m42"
        place.keep("move it to bay", for: one)
        place.belong(to: paired) // unlocked again
        XCTAssertEqual(place.tab, .rigs)
        XCTAssertEqual(place.pane, one)
        XCTAssertEqual(place.reading, "m42")
        XCTAssertEqual(place.draft(for: one), "move it to bay")
    }

    func testUnpairing_OrAnotherMac_WipesAllOfIt() {
        for change in [{ (p: Place) in p.wipe() }, { p in p.belong(to: Pairing(host: "other", port: 2, token: "u", fingerprint: "fq")) }] {
            let place = Place()
            place.belong(to: paired)
            place.tab = .progress
            place.opened(one); place.reading = "m1"; place.keep("text", for: one)
            change(place)
            XCTAssertEqual(place.tab, .pinned)
            XCTAssertNil(place.pane); XCTAssertNil(place.reading)
            XCTAssertEqual(place.draft(for: one), "")
        }
    }

    func testAnotherPane_IsOpenedAtItsEnd() {
        let place = Place()
        place.opened(one); place.reading = "m42"
        place.opened(one)
        XCTAssertEqual(place.reading, "m42", "the same pane, opened again by the unlock")
        place.opened(two)
        XCTAssertNil(place.reading)
    }

    // MARK: a tapped push

    func testATappedPush_WinsOverThePlace_AndTheTextStays() {
        let place = Place()
        place.tab = .rigs; place.opened(one); place.keep("half", for: one)
        XCTAssertNil(place.go(to: .pane(two), running: { _ in true }, stacked: true))
        XCTAssertEqual(place.pane, two)
        XCTAssertEqual(place.tab, .pinned)
        XCTAssertEqual(place.draft(for: one), "half")
    }

    func testABeadPush_ShowsTheWaitingList_WhichOnIPhoneThePaneWouldCover() {
        let place = Place()
        place.opened(one)
        XCTAssertNil(place.go(to: .bead(rig: "rig-a", bead: "rga-1"), running: { _ in true }, stacked: true))
        XCTAssertEqual(place.tab, .waiting)
        XCTAssertNil(place.pane, "the open pane still covers the list")
        XCTAssertEqual(place.focus?.bead, "rga-1")
        place.opened(one)
        let first = place.focus
        _ = place.go(to: .bead(rig: "rig-a", bead: "rga-1"), running: { _ in true }, stacked: false)
        XCTAssertEqual(place.pane, one, "on iPad the pane sits beside the list and stays")
        XCTAssertNotEqual(place.focus, first, "a second tap on the same bead must scroll again")
    }

    func testAPushForAPaneThatIsGone_GoesHomeWithOneLine() {
        let place = Place()
        place.tab = .progress; place.opened(one)
        XCTAssertEqual(place.go(to: .pane(two), running: { _ in false }, stacked: true), "eng1 is no longer running in rig-b.")
        XCTAssertNil(place.pane)
        XCTAssertEqual(place.tab, .pinned)
        XCTAssertNil(place.go(to: .home, running: { _ in true }, stacked: true))
    }

    // MARK: what is on screen, for the banner rule

    func testWhatIsOnScreen_StackedAndBeside() {
        XCTAssertEqual(OnScreen.now(tab: .waiting, pane: one, stacked: true), [.pane(one)], "the pane covers the list")
        XCTAssertEqual(OnScreen.now(tab: .waiting, pane: one, stacked: false), [.waitingList, .pane(one)])
        XCTAssertEqual(OnScreen.now(tab: .waiting, pane: nil, stacked: true), [.waitingList])
        XCTAssertEqual(OnScreen.now(tab: .rigs, pane: nil, stacked: true), [.other])
        let inbox = PushInbox()
        inbox.onScreen = OnScreen.now(tab: .waiting, pane: one, stacked: false)
        XCTAssertFalse(inbox.present(.pane(one)))
        XCTAssertFalse(inbox.present(.bead(rig: "rig-a", bead: "x")))
        XCTAssertTrue(inbox.present(.pane(two)))
    }
}

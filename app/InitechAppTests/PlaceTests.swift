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

    /// Hiding is for that text, in that pane, on this device.
    func testAHiddenText_StaysHidden_AndAnotherTextShows() {
        let place = Place()
        place.hide(["looks good"], in: one)
        XCTAssertTrue(place.hides(["looks good"], in: one))
        XCTAssertFalse(place.hides(["looks good", "land it"], in: one))
        XCTAssertFalse(place.hides(["looks good"], in: two))
    }

    /// Past the lock only his own unsent text is kept; what the Mac has is read again from it.
    func testTheLock_KeepsWhatDidNotGoIn_AndNotWhatTheMacHas() {
        let box = Outbox(), at = Date(timeIntervalSince1970: 0)
        let states: [SentText.State] = [.notIn("not running"), .answered(SendResult(verdict: "held", words: "it waits")), .going, .unknown]
        for (i, s) in states.enumerated() { box.set(s, box.add("text \(i)", to: one, after: "m1", at: at).id, in: one) }
        box.locked()
        XCTAssertEqual(box.texts[one]?.map(\.text), ["text 0", "text 2", "text 3"])
        XCTAssertEqual(box.texts[one]?.map(\.state), [.notIn("not running"), .going, .lost], "a send on its way ends with its own answer; a lost one is judged again after the unlock")
    }

    /// The lock takes MainView off the screen; the place outlives it.
    func testAfterALock_ThePlaceAndTheTextAreStillThere() {
        let place = Place()
        place.belong(to: paired)
        place.tab = .rigs
        place.opened(one)
        place.reading = Reading(id: "m42", y: -12)
        place.keep("move it to bay", for: one)
        place.belong(to: paired) // unlocked again
        XCTAssertEqual(place.tab, .rigs)
        XCTAssertEqual(place.pane, one)
        XCTAssertEqual(place.reading, Reading(id: "m42", y: -12))
        XCTAssertEqual(place.draft(for: one), "move it to bay")
    }

    func testUnpairing_OrAnotherMac_WipesAllOfIt() {
        for change in [{ (p: Place) in p.wipe() }, { p in p.belong(to: Pairing(host: "other", port: 2, token: "u", fingerprint: "fq")) }] {
            let place = Place()
            place.belong(to: paired)
            place.tab = .progress
            place.opened(one); place.reading = Reading(id: "m1", y: 0); place.keep("text", for: one)
            _ = place.outbox.add("did not go in", to: one, after: nil, at: Date(timeIntervalSince1970: 0))
            place.hide(["left there"], in: one)
            change(place)
            XCTAssertEqual(place.tab, .pinned)
            XCTAssertNil(place.pane); XCTAssertNil(place.reading)
            XCTAssertEqual(place.draft(for: one), "")
            XCTAssertTrue(place.outbox.texts.isEmpty)
            XCTAssertFalse(place.hides(["left there"], in: one))
        }
    }

    func testAnotherPane_IsOpenedAtItsEnd() {
        let place = Place()
        place.opened(one); place.reading = Reading(id: "m42", y: -12)
        place.opened(one)
        XCTAssertEqual(place.reading, Reading(id: "m42", y: -12), "the same pane, opened again by the unlock")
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

import SwiftUI
import XCTest
@testable import InitechApp
@testable import InitechCore

/// The list beside the pane on iPad, folded away and back.
@MainActor
final class ListFoldTests: XCTestCase {
    func testFolded_OnlyWhileAPaneIsOpen() {
        let all: [(String, NavigationSplitViewVisibility)] = [("automatic", .automatic), ("all", .all), ("doubleColumn", .doubleColumn), ("detailOnly", .detailOnly)]
        for (n, x) in all { for (m, y) in all where n < m { print("PROBE columns \(n) == \(m) \(x == y)") } }
        XCTAssertEqual(ListFold.columns(folded: true, paneOpen: true), .detailOnly)
        XCTAssertEqual(ListFold.columns(folded: true, paneOpen: false), .all, "no pane and no list: no way back")
        XCTAssertEqual(ListFold.columns(folded: false, paneOpen: true), .all)
    }

    /// The system moves the columns too, by a swipe. What it says without a pane open is not his choice.
    func testTheSystemsOwnSwipe_IsHisChoice_OnlyWithAPaneOpen() {
        XCTAssertTrue(ListFold.folded(by: .detailOnly, was: false, paneOpen: true))
        XCTAssertFalse(ListFold.folded(by: .all, was: true, paneOpen: true))
        XCTAssertTrue(ListFold.folded(by: .all, was: true, paneOpen: false), "the list came because no pane is open: his choice stands")
        XCTAssertFalse(ListFold.folded(by: .detailOnly, was: false, paneOpen: false))
        XCTAssertTrue(ListFold.folded(by: .automatic, was: true, paneOpen: true), "the system has no opinion")
    }

    /// Folded, the Waiting list is not on the screen: a question's push shows its
    /// banner, and tapped it brings the list back.
    func testAFoldedList_IsNotOnTheScreen() {
        let pane = PaneRef(rig: "rig-a", pane: "eng1")
        XCTAssertEqual(OnScreen.now(tab: .waiting, pane: pane, stacked: ListFold.covers(folded: true, stacked: false)), [.pane(pane)])
        XCTAssertEqual(OnScreen.now(tab: .waiting, pane: pane, stacked: ListFold.covers(folded: false, stacked: false)), [.waitingList, .pane(pane)])
        XCTAssertFalse(ListFold.folded(after: .bead(rig: "rig-a", bead: "x"), was: true))
        XCTAssertTrue(ListFold.folded(after: .pane(pane), was: true), "a push for a pane leaves his choice")
    }
}

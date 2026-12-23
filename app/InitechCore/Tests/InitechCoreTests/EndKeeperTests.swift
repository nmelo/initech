import XCTest
@testable import InitechCore

final class EndKeeperTests: XCTestCase {
    private typealias Shape = EndKeeper.Shape
    private let end = Shape(room: 600, content: 2000, offset: 1400)

    func testAtTheEnd_WhateverGrowsOrTakesRoom_LeavesHimAtTheEnd() {
        for new in [Shape(room: 600, content: 2300, offset: 1400), Shape(room: 300, content: 2000, offset: 1400)] {
            var keeper = EndKeeper()
            XCTAssertTrue(keeper.changed(from: end, to: new))
            XCTAssertTrue(keeper.atEnd)
        }
    }

    func testScrolledUp_NothingMovesHim() {
        var keeper = EndKeeper()
        let up = Shape(room: 600, content: 2000, offset: 1300)
        XCTAssertFalse(keeper.changed(from: end, to: up))
        XCTAssertFalse(keeper.atEnd)
        for new in [Shape(room: 600, content: 2900, offset: 1300), Shape(room: 280, content: 2000, offset: 1300)] {
            XCTAssertFalse(keeper.changed(from: up, to: new), "something moved him while he reads")
            XCTAssertFalse(keeper.atEnd)
        }
    }

    /// A finger moves the view less than a point a frame: the view must not pull against it.
    func testASlowScrollUp_IsNotPulledBack() {
        var keeper = EndKeeper()
        var old = end
        for step in 1...300 {
            let new = Shape(room: 600, content: 2000, offset: 1400 - Double(step) * 0.3)
            XCTAssertFalse(keeper.changed(from: old, to: new), "pulled back at step \(step)")
            old = new
        }
        XCTAssertFalse(keeper.atEnd)
    }

    func testBackAtTheEnd_ItFollowsAgain() {
        var keeper = EndKeeper()
        let up = Shape(room: 600, content: 2000, offset: 1000)
        _ = keeper.changed(from: end, to: up)
        XCTAssertFalse(keeper.changed(from: up, to: Shape(room: 600, content: 2000, offset: 1390)))
        XCTAssertTrue(keeper.atEnd)
        XCTAssertTrue(keeper.changed(from: end, to: Shape(room: 600, content: 2100, offset: 1400)))
    }

    func testOnItsWayToTheEnd_AnotherEntryDoesNotStopIt() {
        var keeper = EndKeeper()
        keeper.leaves()
        keeper.goes()
        let halfway = Shape(room: 600, content: 2000, offset: 800)
        XCTAssertFalse(keeper.changed(from: Shape(room: 600, content: 2000, offset: 500), to: halfway))
        XCTAssertTrue(keeper.changed(from: halfway, to: Shape(room: 600, content: 2200, offset: 800)))
    }
}

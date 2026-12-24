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

    /// The keyboard comes up under the two bands: for a moment the conversation
    /// has next to no room, and the end of it is then far down. As the room
    /// comes back the view must go up with it, not stand past the end on nothing.
    func testRoomThatComesBack_NeverLeavesHimPastTheEnd() {
        var keeper = EndKeeper()
        let squeezed = Shape(room: 4, content: 2000, offset: 1996)
        _ = keeper.changed(from: end, to: squeezed)
        XCTAssertTrue(keeper.changed(from: squeezed, to: Shape(room: 110, content: 2000, offset: 1996)), "he looks at an empty screen")
        XCTAssertTrue(keeper.atEnd)
        // Pulled past the end by a finger it springs back by itself, and must not be fought.
        XCTAssertFalse(keeper.changed(from: end, to: Shape(room: 600, content: 2000, offset: 1460)))
    }

    /// He took a tall reply back on the Mac, and it stood above the last line: the
    /// content is shorter, and the view must not stand past its end on nothing.
    func testEntriesThatGo_NeverLeaveHimPastTheEnd() {
        var keeper = EndKeeper()
        XCTAssertTrue(keeper.changed(from: end, to: Shape(room: 600, content: 1323, offset: 1400), gone: true), "he looks at an empty screen")
        XCTAssertTrue(keeper.atEnd)
        // The same when he read a little higher up and what stood under him goes.
        keeper = EndKeeper()
        let up = Shape(room: 600, content: 2000, offset: 1100)
        _ = keeper.changed(from: end, to: up)
        XCTAssertFalse(keeper.atEnd, "control: he reads")
        XCTAssertTrue(keeper.changed(from: up, to: Shape(room: 600, content: 1500, offset: 1100), gone: true), "he looks at an empty screen")
        // They go far from the end while he reads: nothing moves him.
        keeper = EndKeeper()
        let far = Shape(room: 600, content: 5000, offset: 1000)
        _ = keeper.changed(from: Shape(room: 600, content: 5000, offset: 4400), to: far)
        XCTAssertFalse(keeper.changed(from: far, to: Shape(room: 600, content: 4300, offset: 1000), gone: true), "something moved him while he reads")
        XCTAssertFalse(keeper.atEnd)
    }

    /// The list guesses the height of what it has not drawn, and each way to the
    /// end makes it guess anew: a shorter guess must never ask for the next one.
    func testAShorterGuessOfTheList_AsksForNothing() {
        var keeper = EndKeeper()
        for shorter in [1999.0, 1900, 1323] {
            XCTAssertFalse(keeper.changed(from: end, to: Shape(room: 600, content: shorter, offset: 1400)), "a circle that never rests: \(shorter)")
        }
    }

    /// As measured on an iPad on its side when the keyboard came up: the room went
    /// to nothing and came back, and the view stood 272 points short of the end.
    func testRoomThatWasGoneForAMoment_BringsHimBackToTheEnd() {
        var keeper = EndKeeper()
        let shapes = [Shape(room: 363, content: 1649, offset: 1286), Shape(room: 0, content: 1649, offset: 1286), Shape(room: 91, content: 1649, offset: 1286)]
        XCTAssertFalse(keeper.changed(from: shapes[0], to: shapes[1]))
        XCTAssertTrue(keeper.changed(from: shapes[1], to: shapes[2]), "the end is not on screen, and nothing takes him there")
        // Reading higher up, he is left alone.
        keeper.leaves()
        XCTAssertFalse(keeper.changed(from: shapes[1], to: shapes[2]))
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

    /// The lock takes the pane off the screen: its scroll view shrinks to
    /// nothing on the way out, and he is still where he was reading.
    func testAViewThatGoesOffTheScreen_IsNotTheEnd() {
        for gone in [Shape(room: 0, content: 0, offset: 0), Shape(room: 0, content: 2000, offset: 900), Shape(room: 600, content: 0, offset: 0)] {
            var keeper = EndKeeper()
            let up = Shape(room: 600, content: 2000, offset: 900)
            _ = keeper.changed(from: end, to: up)
            XCTAssertFalse(keeper.changed(from: up, to: gone))
            XCTAssertFalse(keeper.atEnd, "\(gone) was taken for the end")
        }
    }

    // MARK: putting a row back where it stood

    /// stands is a screen that lays a row where it is asked, under a header the
    /// row's own place is not measured from, and not before it is drawn.
    private func stands(header: Double, wanted: Double, height: Double, drawnAfter: Int) -> (y: Double, steps: Int) {
        var put = RowPut(wanted: wanted), y = 4000.0, asked = 0.0
        for step in 1...RowPut.steps {
            let seen = step > drawnAfter ? asked + header : nil
            if let seen { y = seen }
            switch put.next(seen: seen, height: height, room: 600) {
            case .done: return (y, step)
            case .again: asked = 0
            case .anchor(let a): asked = a * (600 - height)
            }
        }
        return (asked + header, RowPut.steps)
    }

    func testARowIsPutBackExactlyWhereItStood() {
        for header in [0.0, 97] { for wanted in [-212.0, 44, 300] { for height in [36.0, 1400] { for late in [0, 1, 4] {
            let got = stands(header: header, wanted: wanted, height: height, drawnAfter: late)
            XCTAssertEqual(got.y, wanted, accuracy: 1, "header \(header), height \(height), drawn after \(late)")
        } } } }
    }

    /// The pane gets another width and the text wraps anew. A row whose top shows
    /// goes back to where it stood; in one that began above the screen he reads at
    /// a share of it, and stays at that share.
    func testOnANewWidth_HeKeepsHisShareOfALongReply() {
        func place(_ y: Double, was: Double, now: Double) -> Double {
            var put = RowPut(wanted: y, height: was), seen = 0.0
            for _ in 0..<RowPut.steps {
                switch put.next(seen: seen, height: now, room: 600) {
                case .done: return seen
                case .again: seen = 0
                case .anchor(let a): seen = a * (600 - now)
                }
            }
            return seen
        }
        XCTAssertEqual(place(44, was: 300, now: 180), 44, accuracy: 1)
        XCTAssertEqual(place(-1000, was: 2000, now: 1200), -600, accuracy: 1, "half of the reply was above him")
        XCTAssertEqual(place(-600, was: 1200, now: 2000), -1000, accuracy: 1, "and back")
        XCTAssertEqual(place(-1000, was: 2000, now: 2000), -1000, accuracy: 1)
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

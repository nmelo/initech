import XCTest
@testable import InitechApp
@testable import InitechCore

/// What is held while the pane gets another width: the list folded, the iPad turned.
@MainActor
final class RowFramesTests: XCTestCase {
    /// The iPad turned while he reads inside a reply: the screen has another
    /// height too, and the way back to his place must count with that one.
    func testAfterATurn_HeIsPutBackByTheNewHeightOfTheScreen() {
        for (before, after) in [(680.0, 1040.0), (1040, 680)] { for height in [400.0, 600, 800, 1000] {
            let frames = RowFrames()
            _ = frames.takes(width: 1000, holds: true, reading: nil)
            _ = frames.screen(room: before)
            frames.height = height
            XCTAssertTrue(frames.takes(width: 700, holds: true, reading: Reading(id: "m", y: -120)))
            XCTAssertFalse(frames.screen(room: after), "what moves now is not his reading")
            var put = RowPut(wanted: -120, height: height), y = 0.0
            looks: for _ in 0..<RowPut.steps {
                switch put.next(seen: y, height: height, room: Double(frames.room)) {
                case .done: break looks
                case .again: y = 0
                case .anchor(let share): y = share * (after - height)
                }
            }
            XCTAssertEqual(y, -120, accuracy: 1, "\(before) to \(after), a row of \(height)")
        } }
    }

    /// Something above what he reads goes (or comes): he is put back where he
    /// stood. What changes below him moves nothing, so nothing is done.
    func testWhatChangesAboveHim_PutsHimBack_WhatChangesBelowDoesNot() {
        let before = ["a", "taken", "reply", "here", "z"], here = Reading(id: "here", y: -40)
        for (now, put) in [(["a", "here", "z"], true), (["b", "a", "taken", "reply", "here", "z"], true),
                           (["a", "taken", "reply", "here"], false), (["a", "taken", "reply", "here", "z", "new"], false),
                           (["a", "z"], false)] {
            let frames = RowFrames()
            XCTAssertNil(frames.rearranged(from: before, to: now), "nothing was to be held")
            frames.stays = here
            XCTAssertEqual(frames.rearranged(from: before, to: now), put ? here : nil, "\(now)")
            XCTAssertNil(frames.stays, "held once")
        }
    }

    /// Entries that go are noted, and the note is good for one change: the first that makes the content shorter.
    func testEntriesThatGo_CountForOneChange() {
        let frames = RowFrames()
        func shape(_ content: Double) -> EndKeeper.Shape { EndKeeper.Shape(room: 600, content: content, offset: 1400) }
        XCTAssertFalse(frames.takesGone(from: shape(2000), to: shape(1900)), "nothing went")
        frames.entriesGo()
        XCTAssertFalse(frames.takesGone(from: shape(2000), to: shape(2100)), "longer: not that change")
        XCTAssertTrue(frames.takesGone(from: shape(2100), to: shape(1500)))
        XCTAssertFalse(frames.takesGone(from: shape(1500), to: shape(1400)), "the note is used up")
    }

    func testAWidthIsHeldOnce_AndNeverForTheSameWidth() {
        let frames = RowFrames(), here = Reading(id: "m", y: 10)
        XCTAssertFalse(frames.takes(width: 600, holds: true, reading: here), "the first width is no change")
        XCTAssertFalse(frames.takes(width: 600, holds: true, reading: here), "scrolling at the same width holds nothing")
        XCTAssertTrue(frames.takes(width: 1000, holds: true, reading: here))
        XCTAssertTrue(frames.takes(width: 900, holds: true, reading: Reading(id: "x", y: 0)))
        XCTAssertEqual(frames.was?.place, here, "the place from before the first of them")
        frames.rests()
        XCTAssertTrue(frames.screen(room: 500))
        XCTAssertFalse(frames.takes(width: 700, holds: false, reading: here), "a pane still opening")
        XCTAssertFalse(frames.holding)
    }
}

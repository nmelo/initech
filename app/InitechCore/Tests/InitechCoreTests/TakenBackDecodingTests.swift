import XCTest
@testable import InitechCore

/// The feed's taken_back event, as agreed with the service.
final class TakenBackDecodingTests: XCTestCase {
    func testTakenBack_Decodes_AndBadDataIsDropped() {
        XCTAssertEqual(FeedEvent.decode(type: "taken_back", data: #"{"rig":"r","pane":"p","ids":["a","a/1"]}"#),
                       .takenBack(rig: "r", pane: "p", ids: ["a", "a/1"]))
        XCTAssertNil(FeedEvent.decode(type: "taken_back", data: #"{"rig":"r","pane":"p"}"#), "no ids")
        XCTAssertNil(FeedEvent.decode(type: "taken_back", data: "nonsense"))
    }
}

import XCTest
@testable import InitechCore

final class SmallRulesTests: XCTestCase {
    // MARK: a rig whose status could not be read

    func testARigThatCouldNotBeRead_KeepsThePanesLastSeen() throws {
        let agents = [AgentStatus(role: "super", state: "idle", alive: true, beads: nil, contextPercent: 5, banner: "none", screen: nil)]
        let before = [RigStatus(rig: "a", root: "/a", readAt: nil, agents: agents)]
        let now = try JSONDecoder.service.decode(StatusReply.self, from: Data(#"{"rigs":[{"rig":"a","root":"/a","agents":[],"error":"timed out"},{"rig":"b","root":"/b","agents":[],"error":"timed out"},{"rig":"c","root":"/c","agents":[]}]}"#.utf8))
        let kept = now.keeping(before)
        XCTAssertEqual(kept[0].agents, agents, "a failed read emptied the rig")
        XCTAssertEqual(kept[1].agents, [], "a rig never read has nothing to keep")
        XCTAssertTrue(kept[1].unread)
        XCTAssertFalse(kept[2].unread, "a rig read as empty is empty")
        XCTAssertEqual(StatusReply(rigs: [RigStatus(rig: "a", root: "/a", readAt: nil, agents: [])]).keeping(before)[0].agents, [], "an answered read is the truth")
    }

    // MARK: the room for the bands above the message line

    func testTheBands_LeaveTheConversationRoom() {
        for height in [410.0, 479, 600, 781, 1100] { // an iPad on its side and an iPhone with the keyboard up, then without
            let r = PaneRoom(height: height)
            XCTAssertGreaterThanOrEqual(height - r.strip - r.screen - 30 - 56 - 52, 80, "\(height): no room for the conversation")
        }
        XCTAssertEqual(PaneRoom(height: 1100), PaneRoom(height: 900), "with room enough the bands are as tall as they ever get")
        XCTAssertGreaterThanOrEqual(PaneRoom(height: 0).strip, 44, "a band is never too thin to read")
    }

    // MARK: scrolling to what a push named, once

    func testAFocusScrollsOnce_AndAgainOnlyForANewTap() {
        var once = ScrollOnce<Int>()
        XCTAssertNil(once.target(for: nil, row: "x", rig: "y"))
        XCTAssertNil(once.target(for: 1, row: nil, rig: nil), "nothing is listed yet")
        XCTAssertEqual(once.target(for: 1, row: nil, rig: "rig"), "rig", "the row is not listed yet: its rig")
        XCTAssertNil(once.target(for: 1, row: nil, rig: "rig"), "a change of the list scrolled again")
        XCTAssertEqual(once.target(for: 1, row: "row", rig: "rig"), "row", "the row came: once to it")
        XCTAssertNil(once.target(for: 1, row: "row", rig: "rig"))
        XCTAssertEqual(once.target(for: 2, row: "row", rig: "rig"), "row", "a second tap scrolls again")
    }

    // MARK: reads that pile up

    @MainActor func testReadsAskedForWhileOneRuns_BecomeOneMore() async {
        let gate = Coalesced()
        var runs = 0
        var release: CheckedContinuation<Void, Never>?
        let first = Task { await gate.run { runs += 1; if runs == 1 { await withCheckedContinuation { release = $0 } } } }
        while release == nil { await Task.yield() }
        for _ in 0..<5 { await gate.run { XCTFail("a second read ran beside the first") } }
        release?.resume()
        await first.value
        XCTAssertEqual(runs, 2, "five asks while one ran are one more read, not five and not none")
    }

    // MARK: his place when an older page comes in

    func testTheRowThatHoldsAMessage_ThoughItsRunGrewUpward() {
        func tool(_ id: String) -> Message { Message(id: id, at: nil, kind: .tool, text: "", footer: nil, tool: .init(name: "Bash", summary: "", detail: nil)) }
        let rows = ConversationRow.group([tool("t1"), tool("t2"), Message(id: "m", at: nil, kind: .agent, text: "x", footer: nil, tool: nil)])
        XCTAssertEqual(ConversationRow.id(holding: "t2", in: rows), "t1", "t2 was the first row; the older page joined it to t1's run")
        XCTAssertEqual(ConversationRow.id(holding: "m", in: rows), "m")
        XCTAssertNil(ConversationRow.id(holding: "nobody", in: rows))
    }
}

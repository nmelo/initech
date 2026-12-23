import XCTest
@testable import InitechCore

/// An edit is applied to the pins the Mac holds now, never to what this device last saw.
final class PinEditTests: XCTestCase {
    private func pin(_ rig: String, _ pane: String, _ order: Int, _ name: String? = nil) -> Pin { Pin(rig: rig, pane: pane, name: name ?? pane, order: order) }

    func testEachEdit_KeepsAPinAnotherDeviceAdded() {
        let onTheMac = [pin("a", "one", 0), pin("a", "two", 1), pin("b", "added elsewhere", 2)]
        XCTAssertEqual(PinEdit.pin(rig: "a", pane: "new").applied(to: onTheMac).map(\.pane), ["one", "two", "added elsewhere", "new"])
        XCTAssertEqual(PinEdit.unpin(rig: "a", pane: "one").applied(to: onTheMac).map(\.pane), ["two", "added elsewhere"])
        XCTAssertEqual(PinEdit.rename(rig: "a", pane: "two", name: "Two").applied(to: onTheMac).map(\.name), ["one", "Two", "added elsewhere"])
        let shown = [pin("a", "two", 0), pin("a", "one", 1)]
        XCTAssertEqual(PinEdit.order(shown).applied(to: onTheMac).map(\.pane), ["two", "one", "added elsewhere"])
    }

    func testOrder_DoesNotBringBackAPinRemovedElsewhere_AndNumbersFromZero() {
        let got = PinEdit.order([pin("a", "gone", 0), pin("a", "one", 1)]).applied(to: [pin("a", "one", 7), pin("a", "two", 9)])
        XCTAssertEqual(got.map(\.pane), ["one", "two"])
        XCTAssertEqual(got.map(\.order), [0, 1])
    }

    func testPinningAPinnedPane_ChangesNothing() {
        let held = [pin("a", "one", 0, "One")]
        XCTAssertEqual(PinEdit.pin(rig: "a", pane: "one").applied(to: held), held)
        XCTAssertEqual(PinEdit.unpin(rig: "a", pane: "nobody").applied(to: []), [])
    }
}

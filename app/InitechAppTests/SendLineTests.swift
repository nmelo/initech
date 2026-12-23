import SwiftUI
import UIKit
import XCTest
@testable import InitechApp
@testable import InitechCore

/// The message line on the screen after Send. Dictation keeps its own text in
/// the field: the app's value is empty (Send is grey) and the old words stand
/// there still. So these tests look at the field itself, not at the value.
@MainActor
final class SendLineTests: XCTestCase {
    private final class Held: ObservableObject { @Published var draft = "" }
    private struct Line: View {
        @ObservedObject var held: Held
        let box: SendBox
        let send: (String) -> Void
        var body: some View { VStack { Spacer(); InputBar(draft: $held.draft, box: box, send: send) } }
    }

    private let old = "The message was sent, but the old message did stay"
    private let held = Held(), box = SendBox()
    private var sent: [String] = []
    private var window: UIWindow!

    private func open() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: Line(held: held, box: box) { self.sent.append($0) })
        window.makeKeyAndVisible()
    }
    override func tearDown() async throws { await MainActor.run { window?.isHidden = true } }

    private func all(_ v: UIView) -> [UIView] { [v] + v.subviews.flatMap(all) }
    private var field: UIView? { all(window).first { $0 is UITextView || $0 is UITextField } }
    private func text(_ v: UIView?) -> String { (v as? UITextView)?.text ?? (v as? UITextField)?.text ?? "" }
    /// keeps is the field holding on to a text without telling the app, as dictation does.
    private func keeps(_ v: UIView, _ t: String) {
        (v as? UITextView)?.text = t
        (v as? UITextField)?.text = t
    }
    private func settle() async { for _ in 0..<30 { try? await Task.sleep(for: .milliseconds(10)) } } // the screen's own turn: a view is redrawn in real time
    private func press() {
        box.press(Binding(get: { self.held.draft }, set: { self.held.draft = $0 })) { self.sent.append($0) }
    }

    private func typed() async throws -> UIView {
        try open()
        held.draft = old
        try await waitForMain { self.text(self.field) == self.old }
        return try XCTUnwrap(field)
    }

    /// As he met it on his phone: sent once, the value empty, the old words still on the screen.
    func testAfterSend_TheFieldOnTheScreenIsEmpty_ThoughItKeptItsOwnText() async throws {
        let first = try await typed()
        press()
        await settle()
        keeps(first, old) // the app is told nothing: its value stays empty
        await settle()
        XCTAssertEqual(text(first), old, "control: the field does not hold on to the text")
        XCTAssertEqual(sent, [old])
        XCTAssertEqual(held.draft, "")
        XCTAssertEqual(text(field), "", "the old message stays in the line")
    }

    /// Whatever dictation still writes, and however late, it writes into a field that is gone.
    func testWhatIsWrittenLate_ReachesNeitherTheScreenNorTheApp() async throws {
        let first = try await typed()
        press()
        await settle()
        for late in [old, old + ".", "the message was sent but the old message did stay"] {
            (first as? UITextView)?.insertText(late)
            (first as? UITextField)?.insertText(late)
            await settle()
            XCTAssertEqual(held.draft, "", late)
            XCTAssertEqual(text(field), "", late)
        }
    }

    /// The keyboard stays, and what he types next is his.
    func testTheKeyboardStays_AndHisNextTextIsKept() async throws {
        let first = try await typed()
        first.becomeFirstResponder()
        await settle()
        XCTAssertTrue(first.isFirstResponder, "control: the keyboard was up")
        press()
        await settle()
        let now = try XCTUnwrap(field)
        XCTAssertTrue(now.isFirstResponder, "the keyboard went away with Send")
        (now as? UITextView)?.insertText("and one more")
        (now as? UITextField)?.insertText("and one more")
        await settle()
        XCTAssertEqual(held.draft, "and one more")
        XCTAssertEqual(text(field), "and one more")
        press()
        XCTAssertEqual(sent, [old, "and one more"])
    }
}

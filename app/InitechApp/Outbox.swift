import Foundation
import InitechCore

/// Outbox holds the messages he sent from this device until the conversation
/// carries them, each under its own pane. It lives in Place, so a message that
/// did not go in, or whose answer was lost, is still there after the lock. It
/// is memory only, and nothing in it is ever sent by itself.
@MainActor
final class Outbox {
    private(set) var texts: [PaneRef: [SentText]] = [:]
    /// changed tells an open pane that one of its texts changed, also when the
    /// answer came to a send begun before the lock.
    var changed: [PaneRef: () -> Void] = [:]
    private var count = 0

    func add(_ text: String, to ref: PaneRef, after: String?, at: Date) -> SentText {
        count += 1
        let sent = SentText(id: "local-\(count)", text: text, at: at, after: after)
        texts[ref, default: []].append(sent)
        return sent
    }

    func set(_ state: SentText.State, _ id: String, in ref: PaneRef) {
        guard let i = texts[ref]?.firstIndex(where: { $0.id == id }) else { return }
        texts[ref]?[i].state = state
        changed[ref]?()
    }

    func remove(_ id: String, from ref: PaneRef) {
        texts[ref]?.removeAll { $0.id == id }
        changed[ref]?()
    }

    /// carried moves the place every other text of the pane counts from past the
    /// entry one of them became, so one entry never stands for two texts.
    func carried(_ id: String, by entry: String, in ref: PaneRef) {
        texts[ref]?.removeAll { $0.id == id }
        for i in (texts[ref] ?? []).indices { texts[ref]?[i].after = entry }
        changed[ref]?()
    }

    /// left is told of entries that go from the conversation. A text that counts
    /// from one of them counts from the nearest before it that is left: else an
    /// older entry with the same words would stand for it.
    func left(_ gone: Set<String>, of held: [String], in ref: PaneRef) {
        let still = Set(held.filter { !$0.hasPrefix("local-") }).subtracting(gone)
        for i in (texts[ref] ?? []).indices {
            guard let after = texts[ref]?[i].after, gone.contains(after) else { continue }
            texts[ref]?[i].after = FollowState.nearest(before: after, in: held, left: still)
        }
    }

    /// locked keeps only what is still his own unsent text. What is not known is
    /// judged again from a fresh read of the conversation; a send still on its
    /// way ends with its own answer and stays as it is.
    func locked() {
        for ref in texts.keys {
            texts[ref] = texts[ref]?.filter(\.waits).map { var t = $0; if t.state == .unknown { t.state = .lost }; return t }
        }
    }

    func wipe() { texts = [:] }
}

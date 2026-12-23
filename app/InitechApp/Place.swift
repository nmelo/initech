import Foundation
import InitechCore

/// ListTab is a screen of the list side's bottom bar; its name is what the
/// prompt header shows.
enum ListTab: String, Equatable {
    case pinned, rigs, waiting, progress
}

/// Reading is where he reads in a pane: the first message on screen, and how
/// far its top is from the screen's (above it when negative).
struct Reading: Equatable {
    var id: String
    var y: Double
}

/// Place is where he is in the app: the screen of the bar, the open pane, where
/// he was reading in it, and each half-typed or unsent message under its own pane. The
/// lock takes everything off the screen every time he leaves; this lives beside
/// it, so unlocking brings him back to where he was. It holds no conversation
/// and no list: those are read again after the unlock.
///
/// Memory of the running app only: never on disk, in defaults, in state
/// restoration or in a log. It belongs to one pairing and is wiped with it.
@MainActor
final class Place: ObservableObject {
    @Published var tab: ListTab = .pinned
    @Published private(set) var pane: PaneRef?
    /// focus is the rig and bead of the last tapped bead push, for Waiting to scroll to.
    @Published private(set) var focus: BlockerFocus?
    /// reading is where he reads in the open pane; nil at its end. Not published: it changes as he scrolls and draws nothing.
    var reading: Reading?
    private var drafts: [PaneRef: String] = [:]
    /// outbox holds what he sent that the conversation does not carry yet.
    let outbox = Outbox()
    /// hidden marks the unsent text he hid in a pane's band: a number made from it, never the text.
    private var hidden: [PaneRef: Int] = [:]
    private var owner: Pairing?

    /// opened is the open pane changing, or closing (nil). Another pane opens at its end.
    func opened(_ ref: PaneRef?) {
        if ref != pane { reading = nil }
        if ref != pane { pane = ref }
    }

    func draft(for ref: PaneRef) -> String { drafts[ref] ?? "" }

    /// keep holds a pane's half-typed message; an empty one is forgotten.
    func keep(_ text: String, for ref: PaneRef) { drafts[ref] = text.isEmpty ? nil : text }

    /// hide hides this unsent text of the pane, here only; another text in that box shows again.
    func hide(_ lines: [String], in ref: PaneRef) { hidden[ref] = lines.hashValue }
    func hides(_ lines: [String], in ref: PaneRef) -> Bool { hidden[ref] == lines.hashValue }

    /// belong says which pairing is open; another one than before wipes the place.
    func belong(to pairing: Pairing) {
        if let owner, owner != pairing { wipe() }
        owner = pairing
    }

    func wipe() {
        tab = .pinned
        pane = nil
        focus = nil
        reading = nil
        drafts = [:]
        hidden = [:]
        outbox.wipe()
        owner = nil
    }

    /// go takes him where a tapped push says: the pane, or home with a line
    /// when the pane is not running; Waiting at the bead's row; home for a push
    /// with no data. stacked is a pane over the list (iPhone), where the list
    /// shows only once the pane is closed. It returns the line to show, if any.
    func go(to route: PushRoute, running: (PaneRef) -> Bool, stacked: Bool) -> String? {
        switch route {
        case .home:
            tab = .pinned
            opened(nil)
        case .pane(let ref):
            tab = .pinned
            guard running(ref) else {
                opened(nil)
                return Self.notRunning(ref)
            }
            opened(ref)
        case let .bead(rig, bead):
            focus = BlockerFocus(rig: rig, bead: bead, tap: (focus?.tap ?? 0) + 1)
            tab = .waiting
            if stacked { opened(nil) }
        }
        return nil
    }

    static func notRunning(_ ref: PaneRef) -> String { "\(ref.pane) is no longer running in \(ref.rig)." }
}

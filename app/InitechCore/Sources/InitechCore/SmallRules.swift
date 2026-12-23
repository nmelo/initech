import Foundation

extension StatusReply {
    /// keeping is the rigs to show, given the ones shown before. A rig whose
    /// status the service could not read comes with a reason and no panes; it
    /// keeps the panes last seen, since an unread rig is not an empty one.
    public func keeping(_ before: [RigStatus]) -> [RigStatus] {
        rigs.map { rig in
            guard rig.unread, let last = before.first(where: { $0.rig == rig.rig }) else { return rig }
            var rig = rig
            rig.agents = last.agents
            return rig
        }
    }
}

/// PaneRoom is how tall the two bands above a pane's message line may be, for
/// the height the pane has: its list strip, and its terminal's last lines.
/// With the keyboard up they give way, so the conversation always shows.
public struct PaneRoom: Equatable, Sendable {
    public let strip, screen: Double

    public init(height: Double) {
        strip = min(190, max(44, height * 0.22))
        screen = min(150, max(44, height * 0.18))
    }
}

/// ScrollOnce brings a list to what a tapped push named, once: every later
/// change of the list leaves it where he has it. Until the row itself is
/// listed the list goes to its rig, once, and then to the row when it comes.
public struct ScrollOnce<Focus: Equatable> {
    private var toRow: Focus?
    private var toRig: Focus?

    public init() {}

    /// target is what to scroll to now, or nil to stay.
    public mutating func target(for focus: Focus?, row: String?, rig: String?) -> String? {
        guard let focus, focus != toRow else { return nil }
        if let row {
            toRow = focus
            return row
        }
        guard let rig, focus != toRig else { return nil }
        toRig = focus
        return rig
    }
}

/// Coalesced runs a read that many events ask for: asks that come while it
/// runs become one more read after it, so a busy rig on a slow connection
/// never builds a queue of reads that are old before they start.
@MainActor
public final class Coalesced {
    private var running = false
    private var again = false

    public init() {}

    public func run(_ read: () async -> Void) async {
        guard !running else {
            again = true
            return
        }
        running = true
        defer { running = false }
        repeat {
            again = false
            await read()
        } while again
    }
}

extension ConversationRow {
    /// id(holding:) is the row that shows a message: the message's own, or the
    /// run of tool calls it is part of.
    public static func id(holding message: String, in rows: [ConversationRow]) -> String? {
        rows.first { row in
            if case .tools(let run) = row.kind { return run.contains { $0.id == message } }
            return row.id == message
        }?.id
    }
}

import Foundation
import InitechCore

/// RigBlockers is one rig's row of GET /v1/blockers: what waits on Nelson
/// and which panes are stuck. quiet is true when the rig has neither.
struct RigBlockers: Codable, Equatable, Sendable {
    var rig: String
    var waiting: [WaitingItem]
    var stuck: [StuckPane]
    var quiet: Bool
}

/// WaitingItem is one item waiting on Nelson. recommendation is "" when there
/// is none. bead is the bead waiting on him, when the item is one; pane is
/// then its assignee ("" when it has none) and text its title.
struct WaitingItem: Codable, Equatable, Hashable, Sendable {
    var pane: String
    var text: String
    var recommendation: String
    var bead: String?
}

/// StuckPane is a pane that cannot act, with the reason in plain words.
struct StuckPane: Codable, Equatable, Hashable, Sendable {
    var pane: String
    var reason: String
}

/// BlockersSource is the part of the service the blockers view reads.
protocol BlockersSource: Sendable {
    func blockers() async throws -> [RigBlockers]
}

extension HTTPService: BlockersSource {
    func blockers() async throws -> [RigBlockers] { try await get("/v1/blockers") }
}

/// BlockerRow is one rendered row of the blockers list.
struct BlockerRow: Identifiable, Equatable, Sendable {
    enum Kind: Equatable, Sendable { case waiting, stuck, quiet }
    var kind: Kind
    var rig: String
    /// pane is the pane a tap opens; nil for a quiet row and for a waiting
    /// bead nobody is assigned.
    var pane: String?
    var title: String
    /// detail is the recommendation of a waiting item, or the reason of a
    /// stuck pane; nil when there is none.
    var detail: String?
    /// bead is the waiting bead's id, when the row is one.
    var bead: String? = nil

    var id: String { "\(rig)/\(kind)/\(bead ?? "")/\(pane ?? "")/\(title)" }
}

/// BlockerSection is one rig in the blockers list.
struct BlockerSection: Identifiable, Equatable, Sendable {
    var rig: String
    var rows: [BlockerRow]
    var id: String { rig }
}

/// BlockersModel holds the blockers list, reloaded from the service on every
/// feed event that can change it.
@MainActor
final class BlockersModel: ObservableObject {
    @Published private(set) var sections: [BlockerSection] = []
    /// loaded is false until the first reload answers.
    @Published private(set) var loaded = false
    @Published private(set) var problem: String?

    private let source: BlockersSource

    init(source: BlockersSource) { self.source = source }

    /// firstReadSince is when the first read began, while none has answered (ReachLine).
    @Published private(set) var firstReadSince: Date?
    private let asks = Coalesced()

    func reload() async {
        if !loaded && firstReadSince == nil { firstReadSince = Date() }
        defer { firstReadSince = nil }
        do {
            sections = Self.sections(try await source.blockers())
            problem = nil
        } catch is CancellationError {
            return // not a failure, and not a read: the list stays as it was
        } catch {
            problem = "This list could not be read: \(plainWords(error))"
            Log.shown(error, screen: "blockers")
        }
        loaded = true
    }

    /// apply reloads on the events that can change blockers: a pane state, a
    /// waiting item, a stuck pane, the service's blockers event, a reset, a
    /// connection that is back after a read failed, or a reply in a super pane. Only the blockers event and that reply come when
    /// a later footer drops a line; waiting_item announces new items only.
    /// Other transcript lines do not reload.
    func apply(_ e: FeedEvent) async {
        switch e {
        case .paneState, .waitingItem, .stuck, .blockers, .reset:
            await asks.run { [self] in await reload() }
        case let .transcript(_, pane, message):
            if pane == "super", message.kind == .agent { await asks.run { [self] in await reload() } }
        case .takenBack: break // what waits on him changes with the blockers event
        case .back:
            if problem != nil || !loaded { await asks.run { [self] in await reload() } }
        }
    }

    /// sections renders rigs: waiting items first, then stuck panes; a quiet
    /// rig is one quiet row.
    nonisolated static func sections(_ rigs: [RigBlockers]) -> [BlockerSection] {
        rigs.map { r in
            var rows: [BlockerRow] = r.waiting.map {
                BlockerRow(kind: .waiting, rig: r.rig, pane: $0.pane.isEmpty ? nil : $0.pane, title: $0.text,
                           detail: $0.recommendation.isEmpty ? nil : $0.recommendation,
                           bead: $0.bead.flatMap { $0.isEmpty ? nil : $0 })
            }
            rows += r.stuck.map {
                BlockerRow(kind: .stuck, rig: r.rig, pane: $0.pane, title: $0.pane, detail: $0.reason)
            }
            if rows.isEmpty {
                rows = [BlockerRow(kind: .quiet, rig: r.rig, pane: nil, title: "Nothing waiting, nothing stuck", detail: nil)]
            }
            return BlockerSection(rig: r.rig, rows: rows)
        }
    }
}

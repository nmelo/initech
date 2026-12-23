import InitechCore
import SwiftUI

/// FeedListener is a model that HomeModel hands every feed event to, before
/// it applies the event to the home list.
@MainActor
protocol FeedListener: AnyObject {
    func apply(_ e: FeedEvent) async
}

extension BlockersModel: FeedListener {}
extension ProgressModel: FeedListener {}

/// Unserved answers for a service that does not serve the blockers or the
/// progress endpoint, so the view shows why it is empty instead of nothing.
struct Unserved: BlockersSource, ProgressSource {
    struct Missing: PlainlySaid {
        var said: String { "this service does not serve it" }
    }
    func blockers() async throws -> [RigBlockers] { throw Missing() }
    func progress() async throws -> [ProgressReport] { throw Missing() }
}

extension HomeModel {
    /// blockersSource is the service as the blockers list reads it.
    var blockersSource: BlockersSource { service as? BlockersSource ?? Unserved() }
    /// progressSource is the service as the progress view reads it.
    var progressSource: ProgressSource { service as? ProgressSource ?? Unserved() }

    /// openBlocker opens the pane a blocker row names.
    func openBlocker(rig: String, pane: String) { open(PaneRef(rig: rig, pane: pane)) }
}

/// BlockersScreen is the Waiting screen of the bottom bar. While it shows, its
/// list (home's waitingModel) takes the feed from home; a tap opens the pane.
/// focus is a tapped bead push's rig and bead; arrived counts pushes that came
/// while the app was open, each a reason to read the list again.
struct BlockersScreen: View {
    let home: HomeModel
    var focus: BlockerFocus? = nil
    var arrived = 0
    private var model: BlockersModel { home.waitingModel }

    var body: some View {
        BlockersView(blockers: model, focus: focus) { rig, pane in
            home.openBlocker(rig: rig, pane: pane)
        }
        .onChange(of: arrived) { Task { await model.reload() } }
        .onChange(of: focus) { Task { await model.reload() } }
        .onAppear { home.listeners["blockers"] = model }
        .onDisappear { home.listeners["blockers"] = nil }
    }
}

/// ProgressScreen is the Progress screen of the bottom bar; while it shows it
/// takes the feed from home. It watches home too: which rows lead to a pane
/// changes with the rigs' status, which can come after the progress.
struct ProgressScreen: View {
    @ObservedObject var home: HomeModel
    private var model: ProgressModel { home.progressModel }

    var body: some View {
        EffortProgressView(progress: model, canOpen: { home.row(for: $0) != nil }, open: { home.open($0) })
            .onAppear { home.listeners["progress"] = model }
            .onDisappear { home.listeners["progress"] = nil }
    }
}

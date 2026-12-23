import Foundation
import InitechCore

/// PaneRef names one pane across rigs.
struct PaneRef: Hashable, Sendable {
    var rig: String
    var pane: String
}

/// PaneRow is one line of the home list or the Rigs view.
struct PaneRow: Identifiable, Equatable, Sendable {
    var ref: PaneRef
    /// name is the name he gave the pane; the pane's own name when unpinned.
    var name: String
    var state: String?
    var banner: String?
    var contextPercent: Int?
    var bead: String?
    var screen: [String]?
    /// strip is the pane's list strip: what its agent says waits on him.
    var strip: [String] = []
    /// draft is the text left unsent in the pane's input box, whole, when the service sends it.
    var draft: String?
    /// textTold says the service tells the strip and the unsent text the moment they change.
    var textTold = false
    /// engine is what its agent runs and on which model, nil when not known.
    var engine: EngineWord?
    /// gone is true when the rig is not running or no longer has this pane; a rig that could not be read says neither.
    var gone: Bool

    var id: PaneRef { ref }

    /// Band is what shows under the pane's conversation of its own screen.
    enum Band: Equatable { case none, screen([String]), unsent([String]) }

    /// band is a dialog's screen first; then the text unsent in the pane's box.
    /// Where the service tells that text it is shown as it stands, and an empty
    /// box shows nothing, whatever the state says: the state is polled and comes
    /// later. From an older service it shows while the pane is pending, whole or,
    /// with none sent, cut from the screen; where the cut is not certain, the screen.
    var band: Band {
        let question = state == "waiting" || !(banner ?? "none").isEmpty && banner ?? "none" != "none"
        if !question, let draft, textTold || state == "pending" && !draft.isEmpty {
            return draft.isEmpty ? .none : .unsent(draft.components(separatedBy: "\n"))
        }
        guard atDialog, let screen, !screen.isEmpty else { return .none }
        if question { return .screen(screen) }
        return ScreenTail.unsent(screen).map { .unsent($0) } ?? .screen(screen)
    }

    /// stateLabel is the state in the words the row shows.
    var stateLabel: String {
        if gone { return "gone" }
        if let banner, banner != "none", !banner.isEmpty { return banner }
        switch state {
        case "running": return "working"
        case "waiting": return "waiting at a prompt"
        case "pending": return "pending input"
        case nil: return "unknown"
        case let s?: return s
        }
    }

    /// atDialog is true when initech reports a dialog or banner for the pane:
    /// the pane view then shows its last screen lines above the key strip.
    var atDialog: Bool {
        if let banner, banner != "none", !banner.isEmpty { return true }
        return state == "waiting" || state == "pending"
    }
}

/// HomeModel holds the pinned list and the status of every running rig, and
/// keeps both current from the change feed.
@MainActor
final class HomeModel: ObservableObject {
    @Published private(set) var pins: [Pin] = []
    @Published private(set) var rigs: [RigStatus] = []
    @Published private(set) var problem: String?
    /// needsPairing says the Mac refused this phone's token or certificate.
    @Published private(set) var needsPairing = false
    /// waiting holds each pane's newest item from the blockers list, set at
    /// once by a waiting_item event and read again when the list changes.
    @Published private(set) var waiting: [PaneRef: String] = [:]
    /// blockerCount is how many rows Blockers has to show: everything waiting on
    /// him and every stuck pane, in every rig. The bottom bar carries it.
    @Published private(set) var blockerCount = 0
    /// selection is the open pane: the sidebar's choice on iPad, the pushed
    /// pane on iPhone. Any view holding the model opens a pane with open(_:).
    @Published var selection: PaneRef?

    let service: Service
    /// listeners get every feed event before the home list does: the
    /// Blockers and Progress views while they are open.
    var listeners: [String: any FeedListener] = [:]
    private var feedTask: Task<Void, Never>?

    /// wait is the wait before a late read (readAgainLate); a test gives its own.
    private let wait: @Sendable (Duration) async throws -> Void

    init(service: Service, wait: @escaping @Sendable (Duration) async throws -> Void = { try await Task.sleep(for: $0) }) {
        self.service = service
        self.wait = wait
    }

    /// showsNoPinsLine says the list loaded and holds nothing; a list that
    /// failed to load says nothing about what is pinned.
    var showsNoPinsLine: Bool { pinsLoaded && pins.isEmpty }
    /// rigsLoaded says some status read has answered: until then nothing can be
    /// said about which rigs run.
    @Published private(set) var rigsLoaded = false
    private var pinsLoaded = false
    /// firstReadSince is when the list's first read began, while it has no
    /// answer yet: the list says it is still trying once that has gone on (ReachLine).
    @Published private(set) var firstReadSince: Date?

    /// rows is the home list: his pins in his order, each joined to its status.
    var rows: [PaneRow] {
        pins.sorted { $0.order < $1.order }.map { pin in
            let ref = PaneRef(rig: pin.rig, pane: pin.pane)
            guard let a = agent(ref) else {
                return PaneRow(ref: ref, name: pin.name, gone: !unread(ref.rig))
            }
            return row(ref, name: pin.name, a)
        }
    }

    /// rigRows is the Rigs view: every running rig with the panes he has not pinned.
    var rigRows: [(rig: String, panes: [PaneRow])] {
        let pinned = Set(pins.map { PaneRef(rig: $0.rig, pane: $0.pane) })
        return rigs.map { r in
            (r.rig, r.agents.compactMap { a in
                let ref = PaneRef(rig: r.rig, pane: a.role)
                return pinned.contains(ref) ? nil : row(ref, name: a.role, a)
            })
        }
    }

    /// RigPanes is one rig on the Rigs screen: all its panes, and whether each is pinned.
    typealias RigPanes = (rig: String, panes: [(row: PaneRow, pinned: Bool)])

    /// rigPanes is the Rigs screen: every running rig with all of its panes.
    var rigPanes: [RigPanes] {
        let pinned = Set(pins.map { PaneRef(rig: $0.rig, pane: $0.pane) })
        return rigs.map { r in
            (r.rig, r.agents.map { a in
                let ref = PaneRef(rig: r.rig, pane: a.role)
                return (row(ref, name: a.role, a), pinned.contains(ref))
            })
        }
    }

    /// unread says the service could not read this rig at its last try.
    func unread(_ rig: String) -> Bool { rigs.first { $0.rig == rig }?.unread ?? false }

    /// paneCount is how many panes a rig has, nil when it could not be read and none were seen before.
    func paneCount(_ rig: String) -> Int? {
        guard let r = rigs.first(where: { $0.rig == rig }), !(r.unread && r.agents.isEmpty) else { return nil }
        return r.agents.count
    }

    /// mayRun is false only when a read said the pane is not there. A rig that
    /// could not be read, or a status that never came, says nothing of its panes.
    func mayRun(_ ref: PaneRef) -> Bool { !rigsLoaded || hasPane(ref) || unread(ref.rig) }

    /// open shows a pane, pinned or not.
    func open(_ ref: PaneRef) { selection = ref }

    /// listChose takes the pane list's write to the selection. Stacked, a nil
    /// is the way back to the list and closes the pane. Beside the pane, the
    /// list offers no way to close it: a nil there is the list clearing its own
    /// selection around Edit and Done, on either side of the change of mode, and
    /// the pane stays.
    func listChose(_ ref: PaneRef?, besideThePane: Bool) {
        if ref == nil && besideThePane { return }
        selection = ref
    }

    func row(for ref: PaneRef) -> PaneRow? {
        if let pin = pins.first(where: { $0.rig == ref.rig && $0.pane == ref.pane }) {
            return rows.first { $0.ref == ref } ?? PaneRow(ref: ref, name: pin.name, gone: !unread(ref.rig))
        }
        return agent(ref).map { row(ref, name: ref.pane, $0) }
    }

    private func agent(_ ref: PaneRef) -> AgentStatus? {
        rigs.first { $0.rig == ref.rig }?.agents.first { $0.role == ref.pane && $0.alive }
    }

    private func row(_ ref: PaneRef, name: String, _ a: AgentStatus) -> PaneRow {
        PaneRow(ref: ref, name: name, state: a.state, banner: a.banner, contextPercent: a.contextPercent,
                bead: a.beads?.first, screen: a.screen, strip: a.strip ?? [], draft: a.draft, textTold: textsCome, engine: a.engineWord, gone: false)
    }

    // MARK: loading

    /// reload reads the pins, the status of every running rig and what waits.
    func reload() async {
        if !pinsLoaded && firstReadSince == nil { firstReadSince = Date() }
        statusReads += 1
        defer { endStatusRead() }
        do {
            async let p = service.pins()
            async let s = service.status()
            let (pins, status) = try await (p, s)
            self.pins = pins
            take(status)
            pinsLoaded = true
            problem = nil
        } catch {
            note(error)
        }
        firstReadSince = nil
        await refreshWaiting()
    }

    /// waitingModel and progressModel are the two screens' lists. They live as
    /// long as home does, so a screen opened again shows what it had while it reads.
    lazy var waitingModel = BlockersModel(source: blockersSource)
    lazy var progressModel = ProgressModel(source: progressSource)

    /// refreshWaiting takes what waits from the blockers list. A read that
    /// fails says nothing about an item leaving, so the rows stay as they are;
    /// the Blockers view reports the failure.
    private func refreshWaiting() async {
        guard let lists = try? await blockersSource.blockers() else { return }
        var next: [PaneRef: String] = [:]
        for rig in lists {
            for item in rig.waiting { next[PaneRef(rig: rig.rig, pane: item.pane)] = item.text }
        }
        waiting = next
        blockerCount = lists.reduce(0) { $0 + $1.waiting.count + $1.stuck.count }
    }

    /// startFeed applies feed events until stop; a reset reloads everything.
    /// What an event says shows at once; what it asks to be read is read beside
    /// the feed, so a slow read never holds back the events behind it.
    func startFeed() {
        guard feedTask == nil else { return }
        let stream = service.feed()
        feedTask = Task { [weak self] in
            for await e in stream { self?.hear(e) }
        }
    }

    private func hear(_ e: FeedEvent) {
        for l in listeners.values { Task { await l.apply(e) } }
        let next = fold(e)
        if next != .nothing { Task { await read(next) } }
    }

    func stopFeed() {
        feedTask?.cancel()
        feedTask = nil
        late?.cancel()
        resting?.cancel()
        (resting, owed) = (nil, nil)
    }

    /// apply folds one feed event into the model and waits for what it asks to be read.
    func apply(_ e: FeedEvent) async {
        for l in listeners.values { await l.apply(e) }
        await read(fold(e))
    }

    /// Next is what an event asks to be read again.
    private enum Next: Equatable { case nothing, status, rig(String), openPane(PaneRef), waiting, everything }

    /// fold shows what an event says and returns what it asks to be read.
    private func fold(_ e: FeedEvent) -> Next {
        switch e {
        case let .paneState(rig, pane, _, to, banner):
            if statusReads > 0 { heard.append((rig, pane, to, banner)) }
            // A pane or rig the list has not seen yet is in status; so are the
            // screen lines of a pane at a dialog, which the event does not carry.
            guard let agent = show(rig, pane, to, banner) else { return .status }
            if agent.atDialog { return .status }
            // The open pane's context, engine and model come with status alone:
            // its change of state is the sign to look, where its text is told.
            let ref = PaneRef(rig: rig, pane: pane)
            return textsCome && selection == ref ? .openPane(ref) : .nothing
        case let .waitingItem(rig, pane, text):
            waiting[PaneRef(rig: rig, pane: pane)] = text
            return .nothing
        case .stuck:
            return .status
        case let .paneText(rig, pane, strip, draft):
            textsCome = true
            told[PaneRef(rig: rig, pane: pane)] = (strip, draft)
            // A pane or rig the list has not seen yet is in status.
            return show(rig, pane, strip: strip, draft: draft) ? .nothing : .status
        case .blockers:
            return .waiting
        case let .transcript(rig, pane, _):
            // The open pane's own model takes the entry. Its agent sets its list
            // strip, and empties its input box, as it works. An older service has
            // no event for either: there an entry of the open pane is the sign to look.
            return !textsCome && selection == PaneRef(rig: rig, pane: pane) ? .rig(rig) : .nothing
        case .reset:
            forgetTold()
            return .everything
        case .back:
            forgetTold()
            return problem != nil || !pinsLoaded ? .everything : .nothing
        }
    }

    /// read reads what an event asked for; asks that come while a read runs
    /// become one more read after it.
    private func read(_ next: Next) async {
        switch next {
        case .nothing: break
        case .status: await statusAsks.run { [self] in await refreshStatus() }
        case .rig(let rig):
            readAgainLate(rig)
            await rigAsks.run { [self] in await refreshRig(rig) }
        case .openPane(let ref): await readOpenPane(ref)
        case .waiting: await waitingAsks.run { [self] in await refreshWaiting() }
        case .everything: await reloadAsks.run { [self] in await reload() }
        }
    }
    private let statusAsks = Coalesced(), rigAsks = Coalesced(), waitingAsks = Coalesced(), reloadAsks = Coalesced()

    /// readOpenPane reads the open pane's rig for its context, engine and model
    /// as its state changes: at once, then at most once in ten seconds, the last
    /// time after the last change. A state that flaps costs the Mac no more.
    private func readOpenPane(_ ref: PaneRef) async {
        guard resting == nil else { owed = ref; return }
        resting = Task { [weak self, wait] in
            do { try await wait(.seconds(10)) } catch { return }
            await self?.rested()
        }
        await rigAsks.run { [self] in await refreshRig(ref.rig) }
    }

    private func rested() async {
        let ref = owed
        (resting, owed) = (nil, nil)
        if let ref, ref == selection { await readOpenPane(ref) }
    }
    /// resting is the ten seconds after such a read; owed the pane that changed meanwhile.
    private var resting: Task<Void, Never>?
    private var owed: PaneRef?

    /// readAgainLate reads the rig once more when the pane has been quiet for
    /// longer than the service keeps a status (five seconds): the read an entry
    /// asked for may have been answered with the one from before it.
    private func readAgainLate(_ rig: String) {
        late?.cancel()
        late = Task { [weak self, wait] in
            do { try await wait(.seconds(6)) } catch { return }
            await self?.refreshRig(rig)
        }
    }
    private var late: Task<Void, Never>?

    /// refreshRig reads one rig's status. A read that fails says nothing here:
    /// the feed's own return reads again.
    private func refreshRig(_ rig: String) async {
        statusReads += 1
        defer { endStatusRead() }
        guard let now = try? await service.status(rig: rig), rigs.contains(where: { $0.rig == rig }) else { return }
        take(StatusReply(rigs: rigs.map { $0.rig == rig ? now : $0 }))
    }

    /// statusReads is how many status reads are out; heard is the pane states
    /// the feed told meanwhile. They are newer than the answer on its way, so
    /// they are shown again over it.
    private var statusReads = 0
    private var heard: [(rig: String, pane: String, state: String?, banner: String?)] = []
    /// told is each pane's strip and unsent text as this connection last told
    /// them. A status answer can be five seconds old, so they stand over it.
    private var told: [PaneRef: (strip: [String]?, draft: String?)] = [:]
    /// textsCome says this service tells a pane's strip and unsent text by itself (pane_text).
    @Published private var textsCome = false

    private func endStatusRead() {
        statusReads -= 1
        if statusReads == 0 { heard = [] }
    }

    private func refreshStatus() async {
        statusReads += 1
        defer { endStatusRead() }
        do { take(try await service.status()) } catch { note(error) }
    }

    private func take(_ status: StatusReply) {
        rigs = status.keeping(rigs)
        rigsLoaded = true
        for h in heard { _ = show(h.rig, h.pane, h.state, h.banner) }
        for (ref, t) in told { _ = show(ref.rig, ref.pane, strip: t.strip, draft: t.draft) }
    }

    /// forgetTold is for a connection made anew: the service may be another one now, an older one too.
    private func forgetTold() { (textsCome, told) = (false, [:]) }

    /// show(strip:draft:) puts both on the pane's row; false when no such pane is listed.
    private func show(_ rig: String, _ pane: String, strip: [String]?, draft: String?) -> Bool {
        guard let ri = rigs.firstIndex(where: { $0.rig == rig }),
              let ai = rigs[ri].agents.firstIndex(where: { $0.role == pane }) else { return false }
        (rigs[ri].agents[ai].strip, rigs[ri].agents[ai].draft) = (strip, draft)
        return true
    }

    /// show puts a state on its pane's row; nil when no such pane is listed.
    @discardableResult
    private func show(_ rig: String, _ pane: String, _ state: String?, _ banner: String?) -> AgentStatus? {
        guard let ri = rigs.firstIndex(where: { $0.rig == rig }),
              let ai = rigs[ri].agents.firstIndex(where: { $0.role == pane }) else { return nil }
        rigs[ri].agents[ai].state = state
        rigs[ri].agents[ai].banner = banner
        if !rigs[ri].agents[ai].atDialog {
            rigs[ri].agents[ai].screen = nil
            if !textsCome { rigs[ri].agents[ai].draft = nil }
        }
        return rigs[ri].agents[ai]
    }

    // MARK: editing the pinned list (stored on the Mac)

    func pin(_ ref: PaneRef) async { await edit(.pin(rig: ref.rig, pane: ref.pane)) }

    func unpin(_ ref: PaneRef) async { await edit(.unpin(rig: ref.rig, pane: ref.pane)) }

    func rename(_ ref: PaneRef, to name: String) async {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        await edit(.rename(rig: ref.rig, pane: ref.pane, name: trimmed))
    }

    /// move reorders like List's onMove, over the rows as shown. The new order
    /// shows at once, where he let go of the row, and goes back if it is not stored.
    func move(from: IndexSet, to: Int) async {
        let before = pins
        var next = pins.sorted { $0.order < $1.order }
        next.move(fromOffsets: from, toOffset: to)
        let order = PinEdit.order(next)
        let shown = order.applied(to: pins)
        pins = shown
        if await !edit(order), pins == shown { pins = before }
    }

    /// edit changes the list the Mac holds: it is read, changed and stored, one
    /// edit after another. The whole list is what is stored, so an edit of the
    /// list this device last read would erase a pin made since on another one,
    /// and an edit of a list never read would erase them all. Two devices that
    /// store in the same moment can still pass each other: only the service
    /// could refuse the second. The screen changes once the Mac has it, so what
    /// he sees is what is stored. False when it was not stored.
    @discardableResult
    private func edit(_ change: PinEdit) async -> Bool {
        let earlier = lastEdit
        let this = Task { [self] in
            _ = await earlier?.value
            do {
                return try await store(change)
            } catch {
                note(error)
                return false
            }
        }
        lastEdit = this
        return await this.value
    }
    private var lastEdit: Task<Bool, Never>?

    /// tries is how often one change is made again on a list that another device changed meanwhile.
    private static let tries = 3

    /// store makes one change on the list the Mac holds and stores it against
    /// the version it was read at. When another device stored in between, the
    /// Mac refuses it (412): the list is read again and the change made again on
    /// that one. False, with the Mac's list on screen and the words said, when
    /// it changed every time.
    private func store(_ change: PinEdit) async throws -> Bool {
        for _ in 0..<Self.tries {
            let list = try await service.pinList()
            let next = change.applied(to: list.pins)
            do {
                if change.changes(list.pins) { try await service.savePins(next, ifVersion: list.version) }
            } catch ServiceError.status(412, _) {
                continue
            }
            pins = next
            pinsLoaded = true
            problem = nil
            return true
        }
        pins = try await service.pins()
        pinsLoaded = true
        problem = "The pins kept changing on another device. Your change was not stored."
        return false
    }

    /// note shows a failure, and logs it; a cancel (the task that asked was
    /// cancelled) is not one and shows nothing.
    private func note(_ error: Error) {
        if error is CancellationError { return }
        Log.shown(error, screen: "home")
        switch error as? ServiceError {
        case .unauthorized?:
            needsPairing = true
            problem = "The Mac refused this device's token. Pair again."
        case .certificateRefused?:
            needsPairing = true
            problem = "The Mac's certificate is not the one this device paired with. Pair again."
        default:
            problem = macLine(error)
        }
    }
}

extension AgentStatus {
    var atDialog: Bool {
        if let banner, banner != "none", !banner.isEmpty { return true }
        return state == "waiting" || state == "pending"
    }
}

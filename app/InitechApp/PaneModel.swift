import Foundation
import InitechCore

/// PaneModel is one open pane: its conversation, paged back on demand, kept
/// current from the feed, and what he sends into it with the send path's verdict.
@MainActor
final class PaneModel: ObservableObject {
    @Published private(set) var messages: [Message] = []
    @Published private(set) var startReached = false
    @Published private(set) var loaded = false
    @Published private(set) var problem: String?
    /// firstReadSince is when the first read began, while none has answered (ReachLine).
    @Published private(set) var firstReadSince: Date?
    /// verdicts holds the send verdict for each message he sent from here.
    @Published private(set) var verdicts: [String: SendResult] = [:]
    /// outbox holds what he sent from here until the conversation carries it.
    private let outbox: Outbox
    private let now: () -> Date
    /// carried is which entry each sent message became, for an answer that comes after it.
    private var carried: [String: String] = [:]

    let service: Service
    let ref: PaneRef
    private var before: Int64?
    /// feedTask lives as long as the model: a view's disappear is not the
    /// pane closing (a pane opened again disappears and stays on screen while
    /// the push runs), so the feed stops when the model goes, in deinit.
    nonisolated(unsafe) private var feedTask: Task<Void, Never>?
    /// rereading and rereadingOlder say a cancelled read is being read once
    /// more, so a second cancel in a row stops there instead of looping.
    private var rereading = false
    private var rereadingOlder = false
    /// reads counts the pages asked for; takenBack is, for each entry the Mac
    /// said was taken back, the newest of them by then: a page asked for before
    /// that may still carry it, a later one is the truth.
    private var reads = 0
    private var takenBack: [String: Int] = [:]
    /// taken is the newest read whose page is shown: an answer to an older one is dropped.
    private var taken = 0
    /// leaving is told just before entries go, so that the view can keep his place.
    var leaving: (() -> Void)?
    static let pageSize = 50
    /// gapPages is how many pages are read to join a new page to what is held.
    static let gapPages = 20

    init(service: Service, ref: PaneRef, outbox: Outbox = Outbox(), now: @escaping () -> Date = Date.init) {
        self.service = service
        self.ref = ref
        self.outbox = outbox
        self.now = now
        // What did not go in before a lock is still his, below what is read.
        messages = (outbox.texts[ref] ?? []).filter(\.waits).map(Self.shown)
        outbox.changed[ref] = { [weak self] in self?.outboxChanged() }
    }

    /// sent is what is known of a message he sent from here, nil for any other entry.
    func sent(_ id: String) -> SentText? { outbox.texts[ref]?.first { $0.id == id } }

    /// outboxChanged draws again, without the rows of messages the outbox no
    /// longer holds: another model of this pane, whose send outlived it behind a
    /// lock or a way back, may have seen the entry first and taken them out.
    private func outboxChanged() {
        objectWillChange.send()
        let held = Set((outbox.texts[ref] ?? []).map(\.id))
        if messages.contains(where: { $0.id.hasPrefix("local-") && !held.contains($0.id) }) {
            messages.removeAll { $0.id.hasPrefix("local-") && !held.contains($0.id) }
        }
    }

    /// verdict is what the Mac answered for a message, also when the answer came
    /// to another model of this pane, whose send he left on its way.
    func verdict(of id: String) -> SendResult? {
        if case .answered(let r)? = sent(id)?.state { return verdicts[id] ?? r }
        return verdicts[id]
    }

    private static func shown(_ t: SentText) -> Message {
        Message(id: t.id, at: nil, kind: .nelson, text: t.text, footer: nil, tool: nil)
    }

    deinit { feedTask?.cancel() }

    /// open starts the feed, then reads the newest page: in that order, so an
    /// entry written between the two is not missed. The read runs in a task of
    /// its own: the view's task is cancelled when a pane opened a second time
    /// passes through the push, and a cancelled read left the pane empty.
    func open() async {
        startFeed()
        await Task { await self.load() }.value
    }

    /// load reads the newest page of the transcript and merges it with what is
    /// held. When the page overlaps what is held, the older entries before it
    /// stay and so does the paging back, so a reader keeps their place; what
    /// is held and not on the page (a feed entry newer than the page, a message
    /// he just sent) stays after it. With no overlap more than a page was missed:
    /// the pages between are read too, so what he is reading stays under him.
    /// Only a conversation that no longer holds it replaces it.
    ///
    /// What was held before the page was asked for, and is not on it where the
    /// page has the place, was taken back meanwhile: it goes (gone). The time of an
    /// entry says nothing here, and it need not stand between two others: after a
    /// break in the connection it is the last one held.
    func load() async { await load(afterReset: false) }

    /// load(afterReset:) is load; with no overlap after a feed reset, or once a
    /// page was read, what is held is stale, so only what he sent and the
    /// transcript has not shown yet stays after the page.
    private func load(afterReset: Bool) async {
        if !loaded && firstReadSince == nil { firstReadSince = Date() }
        defer { firstReadSince = nil }
        reads += 1
        let read = reads, asked = Set(messages.map(\.id))
        do {
            var page = try await service.conversation(rig: ref.rig, pane: ref.pane, before: nil, limit: Self.pageSize)
            // What was held at the asking, not what the feed has brought since: that is on
            // the newest page already and says nothing of the pages between.
            let held = asked.filter { !$0.hasPrefix("local-") }
            var pages = 1
            while loaded, !held.isEmpty, !page.startReached, pages < Self.gapPages, !page.messages.contains(where: { held.contains($0.id) }) {
                let older = try await service.conversation(rig: ref.rig, pane: ref.pane, before: page.before, limit: Self.pageSize)
                page = Conversation(session: page.session, messages: older.messages + page.messages, startReached: older.startReached, before: older.before)
                pages += 1
            }
            guard read > taken else { return } // a page asked for later is shown already
            taken = read
            page.messages.removeAll { left($0.id, since: read) }
            let (gone, whole) = gone(from: page, asked: asked, replaced: afterReset || loaded && !page.messages.isEmpty)
            drop(gone)
            settleSent(on: page.messages)
            let onPage = Set(page.messages.map(\.id))
            if whole {
                // Something went from before the place where the two first meet, and the
                // page has that place: it is taken whole, with its own way back. What still
                // stands before that place is older than the page and comes with paging back.
                let i = messages.firstIndex { onPage.contains($0.id) } ?? messages.endIndex
                messages = page.messages + messages[..<i].filter { $0.id.hasPrefix("local-") } + messages[i...].filter { !onPage.contains($0.id) }
                (before, startReached) = (page.before, page.startReached)
            } else if let i = messages.firstIndex(where: { onPage.contains($0.id) }), let j = page.messages.firstIndex(where: { $0.id == messages[i].id }) {
                // The page joins where the two first meet; a page that starts before what
                // is held is taken from there on, its older entries come with paging back.
                messages = Array(messages[..<i]) + page.messages[j...] + messages[i...].filter { !onPage.contains($0.id) }
            } else {
                // Nothing in common with a page that holds something: it is another
                // conversation, and what was held of the old one goes. Before the first
                // page, what is held came from the feed and is newer than the page.
                let replaced = afterReset || loaded && !page.messages.isEmpty
                let kept = replaced ? messages.filter { $0.id.hasPrefix("local-") } : messages
                // An empty page beside something held (no transcript found for a moment) says
                // nothing of where the older messages are.
                if !page.messages.isEmpty || kept.allSatisfy({ $0.id.hasPrefix("local-") }) { (before, startReached) = (page.before, page.startReached) }
                messages = page.messages + kept.filter { !onPage.contains($0.id) }
            }
            loaded = true
            problem = nil
        } catch is CancellationError {
            // Not a failure: the task that asked was cancelled. Nothing shows;
            // while this task is live the page is read once more.
            guard !rereading, !Task.isCancelled, read > taken else { return }
            rereading = true
            defer { rereading = false }
            await load()
        } catch {
            guard read > taken else { return }
            show("Could not read the conversation: \(plainWords(error))", error)
        }
    }

    /// gone is what was held as a page was asked for and is not on it, though it
    /// has the place. From where the two first meet the page has every place;
    /// before that only when it begins earlier itself, or at the conversation's
    /// start: what is held is one unbroken run, so a true older entry would be on
    /// it (whole says something goes from there). Never what he sent from here.
    private func gone(from page: Conversation, asked: Set<String>, replaced: Bool) -> (Set<String>, whole: Bool) {
        let onPage = Set(page.messages.map(\.id))
        func gone(_ held: ArraySlice<Message>) -> Set<String> {
            Set(held.map(\.id).filter { !$0.hasPrefix("local-") && asked.contains($0) && !onPage.contains($0) })
        }
        guard let i = messages.firstIndex(where: { onPage.contains($0.id) }) else { return (replaced ? gone(messages[...]) : [], false) }
        let first = page.messages.first?.id == messages[i].id
        let before = !first || page.startReached ? gone(messages[..<i]) : []
        return (before.union(gone(messages[i...])), !before.isEmpty)
    }

    /// drop takes entries off the screen that are no longer in the conversation.
    private func drop(_ ids: Set<String>) {
        guard messages.contains(where: { ids.contains($0.id) }) else { return }
        leaving?()
        outbox.left(ids, of: messages.map(\.id), in: ref)
        messages.removeAll { ids.contains($0.id) }
    }

    /// loadOlder prepends the next older page; nothing once the start is reached.
    func loadOlder() async {
        guard loaded, !startReached else { return }
        reads += 1
        let read = reads
        do {
            let page = try await service.conversation(rig: ref.rig, pane: ref.pane, before: before, limit: Self.pageSize)
            // Read again meanwhile: where the older page begins may be gone, so it is asked for anew.
            if taken > read { return await loadOlder() }
            let known = Set(messages.map(\.id))
            messages = page.messages.filter { !known.contains($0.id) && !left($0.id, since: read) } + messages
            before = page.before
            startReached = page.startReached
            problem = nil
        } catch is CancellationError {
            guard !rereadingOlder, !Task.isCancelled else { return } // the button stays; a tap reads again
            rereadingOlder = true
            defer { rereadingOlder = false }
            await loadOlder()
        } catch {
            show("Could not read older messages: \(plainWords(error))", error)
        }
    }

    /// left says the Mac took this entry back after page number read was asked for.
    private func left(_ id: String, since read: Int) -> Bool { takenBack[id].map { $0 >= read } ?? false }

    /// reach pages back until the message is held, for his return to where he
    /// was reading; false when it is not in the last `pages` pages.
    func reach(_ id: String, pages: Int = 20) async -> Bool {
        // A message he sent from here is on no page: it is held, or it is gone.
        for _ in 0..<(id.hasPrefix("local-") ? 0 : pages) where !messages.contains(where: { $0.id == id }) {
            guard loaded, !startReached, problem == nil else { break }
            await loadOlder()
        }
        return messages.contains { $0.id == id }
    }

    /// show puts a failure on the pane and its domain and code in the device log.
    private func show(_ line: String, _ error: Error) {
        problem = line
        Log.shown(error, screen: "pane")
    }

    /// send types text into the pane through the service and puts the verdict on
    /// the message. When no answer comes it may have arrived, so the conversation
    /// is read again and says so (settleSent).
    func send(_ text: String) async {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let newest = messages.last { !$0.id.hasPrefix("local-") }?.id
        let sent = outbox.add(trimmed, to: ref, after: newest, at: now())
        messages.append(Self.shown(sent))
        do {
            let answer = try await service.send(rig: ref.rig, pane: ref.pane, text: trimmed)
            answered(sent.id, SentText.judged(answer), answer)
        } catch {
            Log.shown(error, screen: "pane")
            let state = SentText.judged(error)
            answered(sent.id, state, nil)
            if state == .lost { await load() }
        }
    }

    /// answered puts an answer on the message, or on the entry it became meanwhile.
    private func answered(_ id: String, _ state: SentText.State, _ answer: SendResult?) {
        if let entry = carried[id] {
            if let answer, answer.outcome != .notDelivered { verdicts[entry] = answer }
            return
        }
        outbox.set(state, id, in: ref)
        if case .answered(let r) = state { verdicts[id] = r }
    }

    /// remove takes a message that did not go in, or is not known to have, off the screen.
    func remove(_ id: String) {
        guard sent(id)?.again != nil else { return }
        outbox.remove(id, from: ref)
        messages.removeAll { $0.id == id }
    }

    /// sendAgain sends such a message once more, as a new one at the end. Only his tap does.
    func sendAgain(_ id: String) async {
        guard let text = sent(id), text.again != nil else { return }
        remove(id)
        await send(text.text)
    }

    func startFeed() {
        guard feedTask == nil else { return }
        let stream = service.feed()
        feedTask = Task { [weak self] in
            for await e in stream { self?.apply(e) }
        }
    }

    func stopFeed() {
        feedTask?.cancel()
        feedTask = nil
    }

    /// apply appends this pane's new transcript entries. His own message coming
    /// back from the transcript replaces the copy shown when he sent it, and
    /// keeps its verdict. A reset means entries were missed past the replay
    /// window: the newest page is read again and merged in (see load), so the
    /// reader keeps their place. So it is after every break in the connection:
    /// what was taken back meanwhile may have left no event. What the Mac says
    /// was taken back goes, and only that; what he sent from here never does.
    func apply(_ e: FeedEvent) {
        if case .reset = e {
            Task { await load(afterReset: true) }
            return
        }
        if case .back = e {
            Task { await load() }
            return
        }
        if case let .takenBack(rig, pane, ids) = e {
            guard rig == ref.rig, pane == ref.pane else { return }
            let gone = Set(ids.filter { !$0.hasPrefix("local-") })
            for id in gone { takenBack[id] = reads }
            drop(gone)
            return
        }
        guard case let .transcript(rig, pane, m) = e, rig == ref.rig, pane == ref.pane,
              !messages.contains(where: { $0.id == m.id }) else { return }
        if let text = (outbox.texts[ref] ?? []).first(where: { $0.isCarried(by: m) }) { dropSentCopy(text, became: m) }
        messages.append(m)
    }

    /// settleSent judges what he sent from here against a page just read: what
    /// the page carries arrived; a lost answer it does not carry is not known.
    private func settleSent(on page: [Message]) {
        for id in (outbox.texts[ref] ?? []).map(\.id) {
            guard let text = sent(id) else { continue }
            if let m = text.carrier(in: page) {
                dropSentCopy(text, became: m)
            } else if text.state == .lost {
                outbox.set(.unknown, id, in: ref)
            }
        }
    }

    /// dropSentCopy removes the copy shown when he sent this message, once the
    /// transcript carries it; the verdict moves to the transcript's entry. A
    /// message whose answer was lost is in the conversation, so it was delivered.
    private func dropSentCopy(_ text: SentText, became m: Message) {
        let verdict = verdicts.removeValue(forKey: text.id)
        switch text.state {
        case .answered(let r): verdicts[m.id] = verdict ?? r
        case .lost, .unknown, .unsure: verdicts[m.id] = SendResult(verdict: "delivered", words: "")
        case .going, .notIn: break
        }
        carried[text.id] = m.id
        outbox.carried(text.id, by: m.id, in: ref)
        messages.removeAll { $0.id == text.id }
    }
}

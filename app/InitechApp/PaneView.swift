import InitechCore
import SwiftUI

/// FoldKey folds the list beside the pane away and brings it back: the
/// system's own sign for it, in the pane's header, since the system's bar is hidden.
struct FoldKey: View {
    @Binding var folded: Bool

    var body: some View {
        Button { withAnimation { folded.toggle() } } label: {
            Image(systemName: "sidebar.left").font(.body).foregroundStyle(Theme.red)
                .padding(.vertical, 6).padding(.trailing, 12).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(folded ? "Show the list" : "Hide the list")
        .accessibilityIdentifier("FoldKey")
    }
}

/// PaneView is one pane as a conversation, in the terminal look: replies as
/// text, a run of tool calls as one line that opens, his messages as prompt
/// lines, the footer at the bottom of each reply, and the input line below.
struct PaneView: View {
    @StateObject var model: PaneModel
    @ObservedObject var home: HomeModel
    /// place keeps this pane's half-typed message and where he reads in it, past the lock.
    var place = Place()
    /// back names the screen the way back returns to: the bar's screen he opened the pane from.
    var back = "pinned"
    /// folded is the list beside this pane, away or not; nil where the pane covers it.
    var folded: Binding<Bool>?
    @State private var draft = ""
    @State private var follow = FollowState()
    @State private var loadingOlder = false
    /// keeper keeps him at the end, or, once he has scrolled up, where he reads.
    @State private var keeper = EndKeeper()
    /// going says the view is on its way to the end, which nothing else then hurries.
    @State private var going = false
    /// sending says the next message of his is one he just sent from here: only
    /// that one takes him to the end.
    @State private var sending = false
    /// frames is where the rows stand on screen.
    @State private var frames = RowFrames()
    /// build numbers the list of the conversation: another number is a new list (hold).
    @State private var build = 0
    /// shown is the tool runs and calls he has opened. Kept here, not in the row, so
    /// that a new list shows them open too.
    @State private var shown: Set<String> = []
    /// returning is where he was reading when the app locked, until the view is back there.
    @State private var returning: Reading?
    /// held is where the first message stood when he asked for older ones: it
    /// stays there when they come in above.
    @State private var held: Reading?
    /// hiddenMark is the unsent text he has just hidden (Place.hide), to draw again without it.
    @State private var hiddenMark: Int?
    @Environment(\.dynamicTypeSize) private var size
    @Environment(\.scenePhase) private var phase
    /// end is the id of the conversation's true end.
    static let end = "pane-end"
    /// compact is the pane stacked over the list, where it needs a way back.
    @Environment(\.horizontalSizeClass) private var sizeClass

    var row: PaneRow? { home.row(for: model.ref) }
    /// screenTail is the pane's last screen lines while it sits at something.
    var screenTail: [String]? {
        #if DEBUG
        if let sample = UITestHooks.screenLines { return sample }
        #endif
        guard let row, row.atDialog else { return nil }
        return row.screen
    }
    /// sampleScreen is true when those lines are the debug sample, not the pane's own.
    var sampleScreen: Bool {
        #if DEBUG
        return UITestHooks.screenLines != nil
        #else
        return false
        #endif
    }
    /// strip is the pane's list strip, as its agent set it.
    var strip: [String] {
        #if DEBUG
        if let sample = UITestHooks.strip { return sample }
        #endif
        return row?.strip ?? []
    }
    /// sampleStrip is true when the strip shown is the debug sample, not the pane's own.
    var sampleStrip: Bool {
        #if DEBUG
        return UITestHooks.strip != nil
        #else
        return false
        #endif
    }
    /// unsent is the text left in the pane's input box: whole when the service
    /// sends it, else cut out of the screen's last lines, or nil when the box
    /// cannot be found for certain.
    var unsent: [String]? {
        guard let row, row.state == "pending", !sampleScreen || screenTail != nil else { return nil }
        if !sampleScreen, let draft = row.draft, !draft.isEmpty { return draft.components(separatedBy: "\n") }
        return screenTail.flatMap(ScreenTail.unsent)
    }
    /// rows is the conversation as shown: each run of tool calls joined into one row.
    var rows: [ConversationRow] { ConversationRow.group(model.messages) }

    var body: some View {
        // The bands under the conversation take their share of the height in the
        // same step as it changes. Given it a step later, they took all of it as
        // the keyboard came up on an iPad on its side, and the conversation,
        // left with nothing for a moment, came back empty.
        GeometryReader { space in
        VStack(spacing: 0) {
            ScrollViewReader { proxy in
                ScrollView {
                  VStack(spacing: 0) {
                    LazyVStack(alignment: .leading, spacing: 14) {
                        // Older entries load on a tap, never by scrolling: a lazy
                        // stack builds its first rows whatever is on screen, so
                        // scroll-triggered paging chained pages in by itself.
                        if model.loaded && !model.startReached {
                            Button {
                                loadingOlder = true
                                frames.stays = nil // the older page has its own way to keep his place
                                held = rows.first.flatMap { r in frames.of[r.id].flatMap { f in model.messages.first.map { Reading(id: $0.id, y: f.minY) } } }
                                Task {
                                    await model.loadOlder()
                                    loadingOlder = false
                                    if model.problem != nil { held = nil } // nothing came in above
                                }
                            } label: {
                                if loadingOlder { ProgressView() } else { Text("▲ show older messages") }
                            }
                            .accessibilityLabel("Show older messages")
                            .font(Theme.mono(.footnote))
                            .disabled(loadingOlder)
                            .frame(maxWidth: .infinity)
                        }
                        if !model.loaded { StillTrying(since: model.firstReadSince) }
                        if model.loaded && model.messages.isEmpty {
                            Text("Nothing in this pane's conversation yet.")
                                .font(Theme.mono(.footnote)).foregroundStyle(Theme.dim).frame(maxWidth: .infinity)
                        }
                        // A run of tool calls is one row, so the rows, not the messages,
                        // are what is listed, followed and counted below.
                        ForEach(rows) { row in
                            Group {
                                switch row.kind {
                                case .message(let m):
                                    MessageView(message: m, verdict: model.verdict(of: m.id), sent: model.sent(m.id),
                                                again: { sending = true; Task { await model.sendAgain(m.id) } },
                                                remove: { model.remove(m.id) })
                                case .tools(let run): ToolRunView(tools: run, shown: $shown)
                                }
                            }
                            .id(row.id)
                            .onGeometryChange(for: CGRect.self) { $0.frame(in: .scrollView) } action: { now in
                                hold(space.size.width, proxy)
                                frames.of[row.id] = now
                                keepPlace()
                            }
                            // The rows of a list that was built anew go after the new ones
                            // came, by the same ids: only this list's own may clear a place.
                            .onDisappear { [number = build] in if number == build { frames.of[row.id] = nil } }
                        }
                    }
                    .scrollTargetLayout()
                    .padding()
                    // The true end of the conversation, below the last row and its
                    // padding: what "the bottom" scrolls to. Scrolling to the last row
                    // itself stopped at its lower edge, 17 points short (measured), and
                    // left that much to scroll.
                    Color.clear.frame(height: 1).id(Self.end)
                  }
                }
                .id(build)
                // A pane opens on its newest entry. No scroll position is held
                // by id: a held id went stale when an older page came in, and the
                // next entry then moved the view to it. Without one, an entry
                // added below never moves the view.
                .defaultScrollAnchor(.bottom, for: .initialOffset)
                // At the end he stays at the end, whatever grows or takes room (an
                // entry, the keyboard, a band under the conversation): the last lines
                // are never left under it. Scrolled up, he reads, and nothing moves
                // him: see EndKeeper.
                .onScrollGeometryChange(for: EndKeeper.Shape.self) { g in
                    EndKeeper.Shape(room: g.containerSize.height, content: g.contentSize.height, offset: g.contentOffset.y + g.contentInsets.top)
                } action: { old, now in
                    hold(space.size.width, proxy)
                    guard frames.screen(room: now.room) else { return }
                    let pull = keeper.changed(from: old, to: now)
                    if pull, !going { proxy.scrollTo(Self.end, anchor: .bottom) }
                    if keeper.atEnd, let last = rows.last?.id { follow.sawBottom(last) } else { follow.leftBottom() }
                    keepPlace()
                }
                // The older page is in: the message he was on stays where it stood.
                .onChange(of: rows.first?.id) {
                    guard let was = held else { return }
                    held = nil
                    guard ConversationRow.id(holding: was.id, in: rows) != nil else { return } // taken back meanwhile
                    keeper.leaves()
                    Task { await put(was, proxy) }
                }
                .onChange(of: model.loaded) {
                    proxy.scrollTo(Self.end, anchor: .bottom)
                    if let last = rows.last?.id { follow.sawBottom(last) }
                    if returning != nil { Task { await goBack(proxy) } }
                }
                // A new entry follows him only at the end, or when it is the message
                // he just sent from here. His own words coming in any other way (the
                // pane's copy of them, a line he typed on the Mac) are an entry like
                // any other; scrolled up, the new-below line counts what came.
                .onChange(of: rows.map(\.id)) { before, ids in
                    follow.left(before, to: ids)
                    // What he took back on the Mac stood above what he reads here.
                    if let was = frames.rearranged(from: before, to: ids), held == nil, returning == nil {
                        keeper.leaves()
                        Task { await put(was, proxy) }
                    }
                    guard let last = ids.last, last != before.last else { return }
                    guard let old = before.last else {
                        proxy.scrollTo(Self.end, anchor: .bottom)
                        follow.sawBottom(last)
                        return
                    }
                    let own = sending && last.hasPrefix("local-")
                    if own { sending = false }
                    if follow.arrived(ids, previous: old, wasAtBottom: keeper.atEnd, own: own) == .follow { goToEnd(proxy) }
                }
                .overlay(alignment: .bottom) {
                    if let line = follow.markerText(rows.map(\.id)) {
                        Button(line) {
                            if let last = rows.last?.id {
                                goToEnd(proxy)
                                follow.sawBottom(last)
                            }
                        }
                        .font(Theme.mono(.footnote, .semibold))
                        .foregroundStyle(Theme.bg)
                        .padding(.horizontal, 12).padding(.vertical, 6)
                        .background(Theme.red, in: RoundedRectangle(cornerRadius: 6))
                        .padding(.bottom, 8)
                    }
                }
            }
            if let problem = model.problem {
                Text(problem).font(Theme.mono(.footnote)).foregroundStyle(Theme.red)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16).padding(.vertical, 6)
            }
            // A pane with text left unsent shows that text alone; when it is not
            // known for certain, and at a dialog or banner, the screen as it is.
            let room = PaneRoom(height: space.size.height)
            if let unsent, !unsent.isEmpty {
                if hiddenMark != unsent.hashValue, !place.hides(unsent, in: model.ref) {
                    ScreenLines(title: "unsent in its input box", lines: unsent, most: room.screen, from: .topLeading, sample: sampleScreen) {
                        place.hide(unsent, in: model.ref)
                        hiddenMark = unsent.hashValue
                    }
                }
            } else if let screen = screenTail, !screen.isEmpty {
                ScreenLines(title: "on its screen now", lines: screen, most: room.screen, sample: sampleScreen)
            }
            if !strip.isEmpty { StripView(items: strip, most: room.strip, sample: sampleStrip) }
            InputBar(draft: $draft) { text in
                sending = true
                Task { await model.send(text) }
            }
        }
        .frame(width: space.size.width, height: space.size.height)
        }
        .onAppear {
            draft = place.draft(for: model.ref)
            returning = place.reading
            // Not the view itself: it holds the model, and a closed pane would never go.
            model.leaving = { [frames, place] in frames.stays = frames.holding ? nil : place.reading }
        }
        .onChange(of: draft) { place.keep(draft, for: model.ref) }
        .background(Theme.bg.ignoresSafeArea())
        // The pane draws its own header, in the list's style, so the system's bar
        // and its round back button are hidden. The title stays for VoiceOver.
        .navigationTitle(row?.name ?? model.ref.pane)
        .toolbar(.hidden, for: .navigationBar)
        // Hiding the bar turns off the system's swipe back from the left edge; stacked, it is turned back on.
        .background { if sizeClass == .compact { BackSwipe().frame(width: 0, height: 0) } }
        .safeAreaInset(edge: .top, spacing: 0) { header }
        .task {
            await model.open()
        }
    }
}

extension PaneView {
    /// keepPlace remembers where he reads: the first message on screen and where
    /// it stands. At the end it remembers nothing: a pane opens at its end.
    func keepPlace() {
        // Once the app is not in front, what the view does as it goes is not his reading.
        guard phase == .active, returning == nil, held == nil, !frames.holding, model.loaded, place.pane == model.ref else { return }
        guard !keeper.atEnd else { place.reading = nil; return }
        guard let top = frames.of.filter({ $0.value.maxY > 0 }).min(by: { $0.value.minY < $1.value.minY }) else { return }
        place.reading = Reading(id: top.key, y: top.value.minY)
        frames.height = top.value.height
    }

    /// goBack brings the view to where he was reading when the app locked.
    func goBack(_ proxy: ScrollViewProxy) async {
        guard let was = returning else { return }
        if await model.reach(was.id) {
            keeper.leaves()
            await put(was, proxy)
        }
        returning = nil
        keepPlace()
    }

    /// put places the row holding a message where it stood. The first scroll
    /// builds the rows around it; only then are their real heights known, so it
    /// is measured and placed again until it stands there.
    func put(_ was: Reading, height: CGFloat? = nil, _ proxy: ScrollViewProxy) async {
        guard let id = ConversationRow.id(holding: was.id, in: rows) else { return }
        proxy.scrollTo(id, anchor: .top)
        var put = RowPut(wanted: was.y, height: height.map(Double.init))
        for _ in 0..<RowPut.steps {
            do { try await Task.sleep(for: .milliseconds(40)) } catch { return }
            let now = frames.of[id]
            switch put.next(seen: now.map { Double($0.minY) }, height: Double(now?.height ?? 0), room: Double(frames.room)) {
            case .done: return
            case .again: proxy.scrollTo(id, anchor: .top)
            case .anchor(let share): proxy.scrollTo(id, anchor: UnitPoint(x: 0.5, y: share))
            }
        }
    }

    /// hold keeps him where he reads as the pane gets another width: the list
    /// folded away or back, the iPad turned. The text wraps anew, so the place
    /// from before is taken at the first sign of it, whichever comes first, and
    /// he is put back once the width has come to rest.
    func hold(_ width: CGFloat, _ proxy: ScrollViewProxy) {
        guard frames.takes(width: width, holds: returning == nil && model.loaded, reading: keeper.atEnd ? nil : place.reading) else { return }
        frames.settle?.cancel()
        frames.settle = Task {
            do { try await Task.sleep(for: .milliseconds(150)) } catch { return }
            // The list guesses how tall the rows off the screen are, from the old
            // width, and keeps the guess: its end then lies past the last line, or
            // short of it. A new list has no old guess, and opens at its end.
            frames.of = [:]
            build += 1
            do { try await Task.sleep(for: .milliseconds(40)) } catch { return }
            if let was = frames.was {
                keeper.leaves()
                await put(was.place, height: was.height, proxy)
            } else {
                // At the end he stays at the end; looked at more than once, since the
                // list learns the heights of rows only as it draws them.
                for _ in 0..<3 where !Task.isCancelled {
                    keeper.goes()
                    proxy.scrollTo(Self.end, anchor: .bottom)
                    try? await Task.sleep(for: .milliseconds(40))
                }
            }
            if Task.isCancelled { return } // another width has come: that one goes on from the same place
            frames.rests()
            keepPlace()
        }
    }

    /// goToEnd takes him to the end, and there again once the way is done, for
    /// what came in meanwhile.
    func goToEnd(_ proxy: ScrollViewProxy) {
        keeper.goes()
        going = true
        withAnimation { proxy.scrollTo(Self.end, anchor: .bottom) } completion: {
            going = false
            if keeper.atEnd { proxy.scrollTo(Self.end, anchor: .bottom) }
        }
    }

    /// header is the pane's prompt line. Stacked over the list (iPhone) it
    /// starts with the way back, "‹ pinned" or "‹ rigs"; beside the list (iPad) the list is
    /// already there. Under it, the pane's state and where it runs; at the right,
    /// its context.
    var header: some View {
        HStack(alignment: .center, spacing: 0) {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 0) {
                    if sizeClass == .compact {
                        Button { home.selection = nil } label: {
                            Text("‹ \(back)").foregroundStyle(Theme.red).lineLimit(1).fixedSize()
                                .padding(.vertical, 8).contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Back")
                        .accessibilityIdentifier("BackButton")
                        Text(" ❯ ").foregroundStyle(Theme.dim)
                    } else {
                        if let folded { FoldKey(folded: folded) }
                        Text("❯ ").foregroundStyle(Theme.dim)
                    }
                    Text((row?.name ?? model.ref.pane).lowercased()).fontWeight(.bold).foregroundStyle(Theme.bright)
                        .lineLimit(1)
                    Rectangle().fill(Theme.red).frame(width: 9, height: 17).padding(.leading, 6)
                        .accessibilityHidden(true)
                }
                .font(Theme.mono(.subheadline))
                HeaderWords(state: row.map { $0.gone ? "not running" : $0.stateLabel }, place: "\(model.ref.pane)@\(model.ref.rig)", word: row?.engine)
            }
            Spacer(minLength: 10)
            if let pct = row?.contextPercent {
                // At large text the blocks give their room to the name; the number stays.
                if size < .xxxLarge { ContextBarView(percent: pct) }
                Text("\(pct)%").font(Theme.mono(.caption)).foregroundStyle(Theme.soft)
                    .frame(minWidth: 36, alignment: .trailing)
            }
        }
        .dynamicTypeSize(...Theme.largestInHeader)
        .padding(.horizontal, 20).padding(.vertical, 7)
        .frame(minHeight: Theme.headerHeight)
        .background(Theme.bg)
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.line).frame(height: 1) }
    }
}

/// HeaderWords is the line under the pane's name: its state, where it runs, and
/// its engine and model, cut to the width it has (HeaderLine).
struct HeaderWords: View {
    /// state is nil before the first status: then only where it runs shows.
    let state: String?
    let place: String
    var word: EngineWord?
    /// smallest is how far the line may shrink for that.
    static let smallest = 0.7
    @State private var width: CGFloat = 0
    /// column is one character of this type, at the text size the header allows.
    @ScaledMetric(relativeTo: .caption2) private var column: CGFloat = 6.9

    var line: String {
        state.map { HeaderLine.fit(state: $0, place: place, word: word, columns: width > 0 ? Int(width / column) : .max) } ?? place
    }

    var body: some View {
        Text(line).font(Theme.mono(.caption2)).foregroundStyle(Theme.dim).lineLimit(1)
            // A long state and the engine alone can be wider than a narrow iPhone gives:
            // then the line is drawn smaller, since the screen would cut the engine.
            // HeaderLine makes every other line fit, and one without an engine stays as it was.
            .minimumScaleFactor(word == nil ? 1 : Self.smallest)
            .frame(maxWidth: .infinity, alignment: .leading)
            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
            .accessibilityLabel([state.map { "\($0) · \(place)" } ?? place, word?.spoken].compactMap { $0 }.joined(separator: ", "))
    }
}

/// MessageView draws one message in its shape.
struct MessageView: View {
    let message: Message
    var verdict: SendResult?
    /// sent is what is known of a message he sent from here; again and remove act on it.
    var sent: SentText?
    var again: () -> Void = {}
    var remove: () -> Void = {}

    var body: some View {
        switch message.kind {
        case .nelson:
            // His message, as the line he typed at a prompt.
            VStack(alignment: .leading, spacing: 5) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text("❯").foregroundStyle(Theme.red).accessibilityHidden(true)
                    Text(message.text).foregroundStyle(Theme.bright)
                }
                .font(Theme.mono(.callout, .semibold))
                if let verdict { VerdictLabel(result: verdict).padding(.leading, 18) }
                if let sent, let words = sent.words {
                    let failed = sent.refused
                    Label(words, systemImage: failed ? "exclamationmark.triangle" : "questionmark.circle")
                        .font(Theme.mono(.caption)).foregroundStyle(failed ? Theme.red : Theme.orange)
                        .padding(.leading, 18)
                    if let label = sent.again {
                        HStack(spacing: 10) {
                            SmallKey(label: label.rawValue, tint: Theme.bright, act: again)
                            SmallKey(label: "remove", tint: Theme.soft, act: remove)
                        }
                        .padding(.leading, 18).padding(.top, 4)
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 12).padding(.vertical, 9)
            .background(Theme.bar, in: RoundedRectangle(cornerRadius: 8))
            .overlay(alignment: .leading) { Rectangle().fill(Theme.red).frame(width: 2) }
        case .tool:
            ToolRunView(tools: [message], shown: .constant([]))
        case .agent:
            VStack(alignment: .leading, spacing: 8) {
                BlocksView(text: message.text)
                if let footer = message.footer, !footer.isEmpty {
                    Rectangle().fill(Theme.line).frame(height: 1)
                    ForEach(Array(footer.enumerated()), id: \.offset) { _, line in
                        Text(MessageText.inline(line)).font(Theme.mono(.footnote)).foregroundStyle(Theme.soft)
                    }
                }
            }
        case .message:
            // A message another agent sent into the pane.
            VStack(alignment: .leading, spacing: 4) {
                if let from = message.from, !from.isEmpty {
                    Text("from \(from)").font(Theme.mono(.caption, .semibold)).foregroundStyle(Theme.blue)
                }
                BlocksView(text: message.text, color: Theme.soft)
            }
            .padding(.leading, 12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .overlay(alignment: .leading) { Rectangle().fill(Theme.blue.opacity(0.7)).frame(width: 2) }
        case .other:
            Text(message.text).textSelection(.enabled)
                .font(Theme.mono(.subheadline)).foregroundStyle(Theme.text).lineSpacing(3)
        case .system:
            Text(message.text).font(Theme.mono(.caption)).foregroundStyle(Theme.dim)
                .frame(maxWidth: .infinity)
        }
    }
}

/// ToolRunView is a run of tool calls as one quiet line, the way Claude Code
/// writes it: "Read 2 files, ran 5 shell commands", the counts in bold. A tap
/// opens it: one call shows what it ran and what came back; several show a
/// line each, and each of those opens in turn.
struct ToolRunView: View {
    let tools: [Message]
    /// shown holds what he opened: a run by its first call, and in a longer run
    /// each call whose result is showing.
    @Binding var shown: Set<String>
    private var run: String { "run " + (tools.first?.id ?? "") }

    private var names: [String] { tools.map { $0.tool?.name ?? "" } }

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            Button { shown.formSymmetricDifference([run]) } label: {
                ToolSummary.parts(names).reduce(Text("")) { line, part in
                    line + Text(part.text).fontWeight(part.number ? .bold : .regular)
                        .foregroundColor(part.number ? Theme.soft : Theme.dim)
                }
                .font(Theme.mono(.footnote))
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(tools.count == 1 ? "Tool run \(names[0])" : "Tool runs: \(ToolSummary.text(names))")
            if shown.contains(run) {
                ForEach(tools) { call in
                    if tools.count == 1 {
                        what(call)
                        result(call)
                    } else {
                        Button { shown.formSymmetricDifference([call.id]) } label: {
                            HStack(alignment: .firstTextBaseline, spacing: 7) {
                                Text(shown.contains(call.id) ? "▾" : "▸").foregroundStyle(Theme.dim)
                                what(call)
                            }
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Tool run \(call.tool?.name ?? "")")
                        if shown.contains(call.id) { result(call) }
                    }
                }
            }
        }
    }

    /// what is one call: the tool, then what it was asked.
    private func what(_ call: Message) -> some View {
        (Text(call.tool?.name ?? "tool").fontWeight(.semibold).foregroundColor(Theme.soft)
            + Text("  " + (call.tool?.summary ?? call.text)).foregroundColor(Theme.dim))
            .font(Theme.mono(.caption)).lineLimit(2)
            .frame(maxWidth: .infinity, alignment: .leading)
    }

    /// result is what came back from one call.
    private func result(_ call: Message) -> some View {
        Text(call.tool?.detail ?? call.text)
            .font(Theme.mono(.caption))
            .foregroundStyle(Theme.soft)
            .textSelection(.enabled)
            .padding(9)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.bar, in: RoundedRectangle(cornerRadius: 6))
    }
}

/// VerdictLabel says what the send path did with a message, in the send
/// path's own words (they already name the verdict: "deferred to ...", "not
/// delivered to ...: ..."); a delivered message just says so.
struct VerdictLabel: View {
    let result: SendResult

    var body: some View {
        Label(text, systemImage: icon)
            .font(Theme.mono(.caption))
            .foregroundStyle(color)
    }

    private var text: String {
        if result.outcome == .delivered { return "Delivered" }
        return result.words.isEmpty ? result.verdict : result.words
    }

    private var icon: String {
        switch result.outcome {
        case .delivered: "checkmark"
        case .held: "pause.circle"
        case .notDelivered: "exclamationmark.triangle"
        case .unsure: "questionmark.circle"
        }
    }

    private var color: Color {
        switch result.outcome {
        case .delivered: Theme.dim
        case .held, .unsure: Theme.orange
        case .notDelivered: Theme.red
        }
    }
}

/// StripView is the pane's list strip, as initech draws it at the bottom of a
/// pane on the Mac: a band with one line per item, each marked ▶, in the
/// agent's order. A long item wraps under its text; a long list scrolls.
struct StripView: View {
    let items: [String]
    /// most is how tall the band may be; a longer list scrolls inside it.
    var most = 190.0
    /// sample marks the items as made-up text from the debug option, so they are
    /// never read as what the pane's agent really set.
    var sample = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 7) {
                if sample {
                    Text("SAMPLE TEXT, NOT THIS PANE'S LIST").font(Theme.mono(.caption2, .bold)).foregroundStyle(Theme.red)
                }
                ForEach(Array(items.enumerated()), id: \.offset) { _, item in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text("▶").font(Theme.mono(.caption2)).foregroundStyle(Theme.orange)
                            .accessibilityHidden(true)
                        Text(item).font(Theme.mono(.footnote)).foregroundStyle(Theme.bright)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
            }
            .padding(.horizontal, 16).padding(.vertical, 10)
        }
        .scrollBounceBehavior(.basedOnSize)
        .frame(maxHeight: most)
        .fixedSize(horizontal: false, vertical: true)
        .background(Theme.strip)
        .overlay(alignment: .top) { Rectangle().fill(Theme.line).frame(height: 1) }
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Waiting on you")
        .accessibilityIdentifier("pane-strip")
    }
}

/// ScreenLines is the last lines of the pane's own terminal screen, shown
/// while the pane sits at something (a dialog, a banner, text left unsent in
/// its input box): a band above the message line, named so it explains
/// itself, with the lines as the terminal drew them. A long line scrolls
/// sideways and is never wrapped, so a dialog keeps its shape.
struct ScreenLines: View {
    /// title names what the lines are: "on its screen now", or "unsent in its input box".
    let title: String
    let lines: [String]
    /// most is how tall the lines may be, and from where they show first when
    /// they are taller: a screen its end, an unsent text its start.
    var most = 150.0
    var from = UnitPoint.bottomLeading
    /// sample marks the lines as made-up text from the debug option.
    var sample = false
    /// hide takes these lines off his screen, and only there; nil where they always show.
    var hide: (() -> Void)?

    var body: some View {
        let tidy = ScreenTail.tidy(lines)
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Text(title).font(Theme.mono(.caption2, .bold)).foregroundStyle(Theme.orange)
                    .fixedSize()
                if sample { Text("SAMPLE TEXT").font(Theme.mono(.caption2, .bold)).foregroundStyle(Theme.red) }
                Rectangle().fill(Theme.line).frame(height: 1)
            }
            .padding(.horizontal, 16).padding(.top, 10).padding(.bottom, 6)
            ScrollViewReader { proxy in
                ScrollView([.horizontal, .vertical]) {
                    Text(tidy.joined(separator: "\n"))
                        .font(Theme.mono(.caption)).foregroundStyle(Theme.text)
                        .lineSpacing(2)
                        .fixedSize()
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 16).padding(.bottom, 10)
                        .id("lines")
                }
                .scrollBounceBehavior(.basedOnSize, axes: [.horizontal, .vertical])
                .frame(maxHeight: most)
                .fixedSize(horizontal: false, vertical: true)
                // defaultScrollAnchor does not hold in a two-way scroll view: a
                // dialog showed its command and hid the answers under it.
                .onAppear { proxy.scrollTo("lines", anchor: from) }
                .onChange(of: tidy) { proxy.scrollTo("lines", anchor: from) }
                .onChange(of: most) { proxy.scrollTo("lines", anchor: from) }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.bar)
        .overlay(alignment: .leading) { Rectangle().fill(Theme.orange).frame(width: 3) }
        .overlay(alignment: .top) { Rectangle().fill(Theme.line).frame(height: 1) }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(title): \(tidy.joined(separator: ", "))")
        .accessibilityIdentifier("pane-screen")
        .overlay(alignment: .topTrailing) {
            if let hide {
                Button(action: hide) {
                    Text("hide").font(Theme.mono(.caption2, .bold)).foregroundStyle(Theme.soft)
                        .padding(.leading, 12).padding(.trailing, 16).padding(.vertical, 10)
                        .background(Theme.bar).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Hide the unsent text")
            }
        }
    }
}

/// SmallKey is a small bordered key under a message.
struct SmallKey: View {
    let label: String
    let tint: Color
    let act: () -> Void

    var body: some View {
        Button(action: act) {
            Text(label).font(Theme.mono(.footnote, .bold)).foregroundStyle(tint).lineLimit(1)
                .padding(.horizontal, 12).padding(.vertical, 8)
                .overlay { RoundedRectangle(cornerRadius: 6).stroke(Theme.line, lineWidth: 1) }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}

/// SendBox is what Send does to the message line. Its number names the field on
/// the screen: a new number is a new, empty field. Dictation keeps its text in
/// the field it writes to, whatever the app's value says, so after Send the
/// line gets another field, and what is still written goes to one that is gone.
@MainActor
final class SendBox: ObservableObject {
    @Published private(set) var fresh = 0
    /// line takes the sent text out if the keyboard writes it into the new field.
    var line = SentLine()
    private var watch: Task<Void, Never>?
    private var keyboard = false

    /// press sends the line's text and empties it; the keyboard stays if it was up.
    func press(_ draft: Binding<String>, typing: Bool = true, send: (String) -> Void) {
        let text = draft.wrappedValue
        line.sending(text)
        draft.wrappedValue = ""
        send(text)
        keyboard = typing
        fresh += 1
        watch?.cancel()
        watch = Task {
            do { try await Task.sleep(for: .seconds(4)) } catch { return }
            line.settled()
        }
    }

    /// renew gives a new field for the same text: one he is not typing in keeps
    /// the height it was first measured at, also when its width changes under it
    /// (the pane is a narrow strip for a moment as it comes back).
    func renew() { fresh += 1 }

    /// takeKeyboard says, once, that the new field takes the keyboard over.
    func takeKeyboard() -> Bool { defer { keyboard = false }; return keyboard }
}

/// InputBar is the box he types a message into.
struct InputBar: View {
    @Binding var draft: String
    /// box is what Send does to the line; a test gives its own to press it.
    @StateObject private var box: SendBox
    let send: (String) -> Void

    init(draft: Binding<String>, box: @autoclosure @escaping () -> SendBox = SendBox(), send: @escaping (String) -> Void) {
        _draft = draft
        _box = StateObject(wrappedValue: box())
        self.send = send
    }

    private var empty: Bool { draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
    /// focus is the number of the field that has the keyboard. By number, so that
    /// the keyboard goes over from one field to the next without leaving: a plain
    /// yes was still yes when the new field came, and nothing gave it the keyboard.
    @FocusState private var focus: Int?
    private var typing: Bool { focus != nil }
    @Environment(\.dynamicTypeSize) private var size

    var body: some View {
        HStack(alignment: .center, spacing: 9) {
            Text("❯").font(Theme.mono(.body, .bold)).foregroundStyle(Theme.red).accessibilityHidden(true)
            TextField("Message", text: $draft, prompt: Text("message").foregroundStyle(Theme.dim), axis: .vertical)
                // Six lines of the largest text would leave no conversation above the keyboard.
                .lineLimit(1...(size.isAccessibilitySize ? 2 : 6))
                .font(Theme.mono(.body))
                .foregroundStyle(Theme.bright)
                .tint(Theme.red)
                .focused($focus, equals: box.fresh)
                // The lowercase prompt is what the field showed as its name; it is "Message" to VoiceOver and the tests.
                .accessibilityLabel("Message")
                .accessibilityIdentifier("Message")
                .onAppear { if box.takeKeyboard() { focus = box.fresh } }
                .id(box.fresh)
                #if DEBUG
                // -initech-debug-focus: the keyboard comes up by itself, so that state can be looked at from the Mac.
                .onAppear { if UITestHooks.focus { DispatchQueue.main.async { focus = box.fresh } } }
                #endif
            Button {
                box.press($draft, typing: typing, send: send)
            } label: {
                Text("send").font(Theme.mono(.footnote, .bold)).lineLimit(1).fixedSize()
                    .dynamicTypeSize(...Theme.largestInHeader)
                    .foregroundStyle(empty ? Theme.dim : Theme.bg)
                    .padding(.horizontal, 10).padding(.vertical, 5)
                    .background(empty ? Theme.faint : Theme.red, in: RoundedRectangle(cornerRadius: 6))
            }
            .buttonStyle(.plain)
            .disabled(empty)
            .accessibilityLabel("Send")
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .frame(minHeight: Theme.barHeight)
        .background(Theme.bar.ignoresSafeArea(edges: .bottom))
        .overlay(alignment: .top) { Rectangle().fill(Theme.line).frame(height: 1) }
        .onChange(of: draft) { old, now in if let left = box.line.left(in: now, from: old) { draft = left } }
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { old, now in
            if old != now, !typing, !draft.isEmpty { box.renew() }
        }
    }
}

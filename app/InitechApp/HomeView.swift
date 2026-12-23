import InitechCore
import SwiftUI
import UIKit

/// MainView is the app once unlocked: the pinned panes beside the open one on
/// iPad (a sidebar), and a stack on iPhone; both from one NavigationSplitView.
struct MainView: View {
    @StateObject var home: HomeModel
    @ObservedObject var push: PushRegistrar
    @ObservedObject var inbox: PushInbox
    /// place is where he is: the screen of the bar, the open pane, his
    /// half-typed messages. It outlives this view, which the lock removes.
    @ObservedObject var place = Place()
    let forget: () -> Void
    /// opened is false until home's first reload, before which a tap that
    /// opened the app cannot tell a running pane from a gone one.
    @State private var opened = false
    /// Read here, outside the split view: regular is the list beside the pane.
    @Environment(\.horizontalSizeClass) private var sizeClass
    private var stacked: Bool { sizeClass == .compact }
    /// folded is his choice to have the list away beside an open pane, on this device.
    @AppStorage(ListFold.key) private var folded = false
    private var columns: Binding<NavigationSplitViewVisibility> {
        Binding(get: { ListFold.columns(folded: folded, paneOpen: home.selection != nil) },
                set: { if !stacked { folded = ListFold.folded(by: $0, was: folded, paneOpen: home.selection != nil) } })
    }

    var body: some View {
        // The list draws its own header and bottom bar, so its navigation bar is
        // hidden, and with it the system's button for the list. On iPad the list
        // sits beside the pane or is folded away (ListFold); the key for it is in
        // the pane's own header.
        // Stacked (iPhone), the pane covers the list whenever one is open, from
        // whichever screen of the bar it was opened; going back closes it.
        NavigationSplitView(columnVisibility: columns, preferredCompactColumn: Binding(
            get: { home.selection == nil ? .sidebar : .detail },
            set: { if $0 != .detail { home.selection = nil } })) {
            HomeList(home: home, push: push, inbox: inbox, tab: $place.tab,
                     blockersFocus: place.focus, besideThePane: sizeClass == .regular)
                .toolbar(.hidden, for: .navigationBar)
                .navigationSplitViewColumnWidth(Theme.sidebarWidth)
        } detail: {
            if let ref = home.selection {
                PaneView(model: PaneModel(service: home.service, ref: ref, outbox: place.outbox), home: home, place: place, back: place.tab.rawValue,
                         folded: stacked ? nil : $folded)
                    .id(ref)
            } else {
                ZStack {
                    Theme.bg.ignoresSafeArea()
                    Text("❯ pick a pane").font(Theme.mono(.body)).foregroundStyle(Theme.dim)
                        .accessibilityLabel("Pick a pane")
                }
            }
        }
        .navigationSplitViewStyle(.balanced)
        .tint(Theme.red)
        .preferredColorScheme(.dark)
        .task {
            // Back where he was, unless a push he tapped says where to go.
            if inbox.tapped == nil, let kept = place.pane { home.open(kept) }
            await home.reload()
            // Locked meanwhile: this view is gone, and with it the right to a feed or to a tapped push.
            guard !Task.isCancelled else { return }
            home.startFeed()
            opened = true
            if let route = inbox.tapped {
                await open(route)
            } else if let kept = home.selection, home.rigsLoaded, home.problem == nil, !home.mayRun(kept) {
                // Its half-typed message stays in place, for when the pane is back.
                home.selection = nil
                inbox.notice = Place.notRunning(kept)
            }
            #if DEBUG
            if let screen = UITestHooks.screen { open(debug: screen) }
            #endif
        }
        .onChange(of: inbox.tapped) { _, route in
            if opened, let route { Task { await open(route) } }
        }
        .onChange(of: inbox.arrived) { Task { await home.reload() } }
        .onChange(of: home.selection) { _, now in
            place.opened(now)
            if now != nil { inbox.notice = nil } // he moved on: the line about the last push has been read
        }
        .onChange(of: OnScreen.now(tab: place.tab, pane: home.selection, stacked: ListFold.covers(folded: folded, stacked: stacked)), initial: true) { _, now in inbox.onScreen = now }
        .onDisappear { home.stopFeed() }
        .alert("Pair again", isPresented: .constant(home.needsPairing)) {
            Button("Pair") { forget() }
        } message: {
            Text("\(home.problem ?? "") Run initech app-serve token on the Mac and scan the new code.")
        }
    }
}

extension MainView {
    /// open takes the app where a tapped push says (Place.go).
    func open(_ route: PushRoute) async {
        inbox.tapped = nil
        if case .pane(let ref) = route, !home.hasPane(ref) { await home.reload() }
        let notice = place.go(to: route, running: home.mayRun, stacked: stacked)
        folded = ListFold.folded(after: route, was: folded)
        home.selection = place.pane
        inbox.notice = notice
    }
}

#if DEBUG
extension MainView {
    /// open(debug:) takes a debug launch to the screen it named.
    func open(debug screen: DebugScreen) {
        switch screen {
        case .rigs: place.tab = .rigs
        case .blockers: place.tab = .waiting
        case .progress: place.tab = .progress
        case .lock: break // drawn by the app's root, over nothing
        case let .pane(rig, pane): home.open(PaneRef(rig: rig, pane: pane))
        case let .rigsPane(rig, pane):
            place.tab = .rigs
            home.open(PaneRef(rig: rig, pane: pane))
        }
    }
}
#endif

/// HomeList is the list side of the app, drawn as a terminal would: a prompt
/// line on top, then one of two screens chosen in the bar of numbered keys at
/// the bottom. Panes is his pinned panes in his order, one or two lines each;
/// rename and unpin by swipe, reorder in edit mode. Rigs is every running
/// rig's panes he has not pinned. Blockers and Progress open from the same bar.
struct HomeList: View {
    @ObservedObject var home: HomeModel
    @ObservedObject var push: PushRegistrar
    @ObservedObject var inbox: PushInbox
    @Binding var tab: ListTab
    /// blockersFocus is the rig and bead a tapped push named, for Blockers to show.
    var blockersFocus: BlockerFocus?
    let besideThePane: Bool
    @State private var renaming: PaneRow?
    @State private var newName = ""
    @State private var editMode: EditMode = .inactive
    /// openRow is the pinned row left slid open on its keys, if any.
    @State private var openRow: PaneRef?

    var body: some View {
        Group {
            switch tab {
            case .pinned: panesList
            case .rigs: rigsList
            case .waiting: BlockersScreen(home: home, focus: blockersFocus, arrived: inbox.arrived)
            case .progress: ProgressScreen(home: home)
            }
        }
        .background(Theme.bg.ignoresSafeArea())
        .safeAreaInset(edge: .top, spacing: 0) { header }
        .safeAreaInset(edge: .bottom, spacing: 0) { keys }
        // Renaming a pin is asked in the app's own look, over the list: the
        // system's alert takes no typeface and no colours.
        .overlay(alignment: .top) {
            if let row = renaming {
                ZStack(alignment: .top) {
                    Color.black.opacity(0.6).ignoresSafeArea().onTapGesture { renaming = nil }
                        .accessibilityHidden(true)
                    RenamePrompt(pane: "\(row.ref.pane)@\(row.ref.rig)", name: $newName) {
                        renaming = nil
                    } save: {
                        Task { await home.rename(row.ref, to: newName) }
                        renaming = nil
                    }
                    .padding(.top, 84)
                }
                .transition(.opacity)
            }
        }
        .animation(.easeOut(duration: 0.15), value: renaming?.ref)
    }

    /// reachLine says the list's first read is still waiting (StillTrying).
    @ViewBuilder private var reachLine: some View {
        if home.firstReadSince != nil {
            StillTrying(since: home.firstReadSince).padding(.horizontal, 20).padding(.vertical, 12)
        }
    }

    /// panesList is his pinned panes.
    private var panesList: some View {
        List(selection: Binding(get: { home.selection }, set: { home.listChose($0, besideThePane: besideThePane) })) {
            Group {
                if let problem = home.problem {
                    Text(problem).foregroundStyle(Theme.red).font(Theme.mono(.footnote))
                }
                if let line = push.line {
                    PushLineView(line: line)
                }
                if let notice = inbox.notice {
                    Text(notice).font(Theme.mono(.footnote)).foregroundStyle(Theme.soft)
                        .accessibilityIdentifier("push-notice")
                }
                if home.showsNoPinsLine {
                    Button("No pinned panes yet. Pin one from Rigs.") { tab = .rigs }
                        .font(Theme.mono(.footnote))
                }
                // The keys behind a row are the app's own (SwipeRow), not the system's
                // swipe actions, which are drawn in the system's look and take no typeface.
                ForEach(home.rows) { row in
                    SwipeRow(id: row.ref, open: $openRow, keys: [
                        SwipeKey(label: "rename", spoken: "Rename", strong: false) { newName = row.name; renaming = row },
                        SwipeKey(label: "unpin", spoken: "Unpin") { Task { await home.unpin(row.ref) } },
                    ], enabled: !editMode.isEditing) {
                        PaneRowView(row: row, waiting: home.waiting[row.ref])
                            .padding(.vertical, 9).padding(.horizontal, 20)
                            .openMark(besideThePane && home.selection == row.ref)
                    }
                    .tag(row.ref)
                    .listRowInsets(EdgeInsets())
                }
                .onMove { from, to in Task { await home.move(from: from, to: to) } }
                // The build this is, so an error on a device can be matched to its commit.
                Text(BuildInfo.current).font(Theme.mono(.caption2)).foregroundStyle(Theme.dim)
                    .frame(maxWidth: .infinity, alignment: .center)
                    .listRowSeparator(.hidden)
                    .accessibilityIdentifier("about.version")
            }
            .listRowBackground(Theme.bg)
            .listRowSeparatorTint(Theme.line)
            .listRowInsets(EdgeInsets(top: 9, leading: 20, bottom: 9, trailing: 20))
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .environment(\.editMode, $editMode)
        .refreshable { await home.reload() }
        // Scrolling, opening a pane or reordering closes a row left slid open.
        .onScrollPhaseChange { _, phase in if phase == .interacting { openRow = nil } }
        .onChange(of: home.selection) { openRow = nil }
        .onChange(of: editMode.isEditing) { openRow = nil }
        #if DEBUG
        // -initech-debug-show slide|rename: the first row slid open on its keys, or being renamed, to look at from the Mac.
        .onChange(of: home.rows.first?.ref, initial: true) { _, first in
            if UITestHooks.show == "slide" { openRow = first }
            if UITestHooks.show == "rename", let row = home.rows.first { newName = row.name; renaming = row }
        }
        #endif
        .safeAreaInset(edge: .top, spacing: 0) { reachLine }
    }

    /// rigsList is the Rigs screen (RigsAccordion). It is a screen of the bottom
    /// bar, like Panes, not a sheet over it.
    private var rigsList: some View {
        RigsAccordion(home: home, besideThePane: besideThePane)
            .safeAreaInset(edge: .top, spacing: 0) {
                VStack(spacing: 0) {
                    reachLine
                    if let problem = home.problem {
                        Text(problem).font(Theme.mono(.footnote)).foregroundStyle(Theme.red)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 20).padding(.vertical, 12)
                    }
                }
                .background(Theme.bg)
            }
    }

    /// header is the prompt line: where he is, and edit on Panes.
    private var header: some View {
        HStack(spacing: 0) {
            Text("initech").font(Theme.mono(.subheadline, .bold)).foregroundStyle(Theme.bright)
            Text(" ❯ \(tab.rawValue)").font(Theme.mono(.subheadline)).foregroundStyle(Theme.text)
            Rectangle().fill(Theme.red).frame(width: 9, height: 17).padding(.leading, 6)
                .accessibilityHidden(true)
            Spacer()
            if tab == .pinned {
                Button(editMode.isEditing ? "done" : "edit") {
                    withAnimation { editMode = editMode.isEditing ? .inactive : .active }
                }
                .accessibilityLabel(editMode.isEditing ? "Done" : "Edit")
            }
        }
        .font(Theme.mono(.subheadline))
        .buttonStyle(.plain)
        .foregroundStyle(Theme.red)
        .lineLimit(1)
        .dynamicTypeSize(...Theme.largestInHeader)
        .padding(.horizontal, 20).padding(.vertical, 7)
        .frame(minHeight: Theme.headerHeight)
        .background(Theme.bg)
        .overlay(alignment: .bottom) { Rectangle().fill(Theme.line).frame(height: 1) }
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isHeader)
    }

    /// key is one screen's key in the bottom bar, red while its screen shows.
    private func key(_ screen: ListTab, _ label: String, spoken: String, count: Int = 0) -> some View {
        Button { tab = screen; editMode = .inactive; inbox.notice = nil } label: {
            HStack(spacing: 5) {
                Text(label)
                if count > 0 {
                    Text("\(count)").fontWeight(.bold).foregroundStyle(Theme.bg)
                        .padding(.horizontal, 5).background(Theme.red, in: RoundedRectangle(cornerRadius: 4))
                }
            }
            .foregroundStyle(tab == screen ? Theme.red : Theme.soft)
            .fontWeight(tab == screen ? .semibold : .regular)
            .minimumScaleFactor(0.6)
        }
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(tab == screen ? .isSelected : [])
    }

    /// keys is the bottom bar: the screens, as numbered keys. It sits below the
    /// list, never over it.
    private var keys: some View {
        HStack(spacing: 0) {
            key(.pinned, "1 pinned", spoken: "Pinned")
            Spacer(minLength: 6)
            key(.rigs, "2 rigs", spoken: "Rigs")
            Spacer(minLength: 6)
            key(.waiting, "3 waiting", spoken: "Waiting", count: home.blockerCount)
            Spacer(minLength: 6)
            key(.progress, "4 progress", spoken: "Progress")
        }
        // Beside the pane the list is a narrow column: smaller type, so no key is cut short.
        .font(Theme.mono(besideThePane ? .caption2 : .footnote))
        .lineLimit(1)
        // Four keys share one line of the screen: they grow with his text size only as far as they fit.
        .dynamicTypeSize(...Theme.largestInBar)
        .buttonStyle(.plain)
        .foregroundStyle(Theme.soft)
        .padding(.horizontal, besideThePane ? 10 : 16)
        .frame(minHeight: Theme.barHeight)
        .background(Theme.bar.ignoresSafeArea(edges: .bottom))
        .overlay(alignment: .top) { Rectangle().fill(Theme.line).frame(height: 1) }
    }
}

/// RenamePrompt asks for a pin's new name in the app's look: a prompt line
/// naming the pane, the field with the keyboard already up, and two keys.
/// Return saves; a tap outside or "cancel" leaves the name as it was.
struct RenamePrompt: View {
    let pane: String
    @Binding var name: String
    let cancel: () -> Void
    let save: () -> Void
    @FocusState private var typing: Bool
    private var empty: Bool { name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 0) {
                Text("rename").font(Theme.mono(.subheadline, .bold)).foregroundStyle(Theme.bright)
                Text(" ❯ \(pane)").font(Theme.mono(.subheadline)).foregroundStyle(Theme.dim).lineLimit(1)
            }
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("Rename \(pane)")
            .accessibilityAddTraits(.isHeader)
            HStack(spacing: 10) {
                Text("❯").font(Theme.mono(.body, .bold)).foregroundStyle(Theme.red).accessibilityHidden(true)
                TextField("name", text: $name)
                    .font(Theme.mono(.body)).foregroundStyle(Theme.bright).tint(Theme.red)
                    .textInputAutocapitalization(.never).autocorrectionDisabled()
                    .submitLabel(.done)
                    .focused($typing)
                    .onSubmit { if !empty { save() } }
                    .accessibilityLabel("Name")
            }
            .padding(.horizontal, 12).frame(minHeight: 46)
            .background(Theme.bg, in: RoundedRectangle(cornerRadius: 6))
            .overlay { RoundedRectangle(cornerRadius: 6).stroke(Theme.line, lineWidth: 1) }
            HStack(spacing: 10) {
                Spacer()
                Button(action: cancel) {
                    Text("cancel").font(Theme.mono(.footnote, .bold)).foregroundStyle(Theme.soft)
                        .padding(.horizontal, 16).frame(minHeight: 40)
                        .overlay { RoundedRectangle(cornerRadius: 6).stroke(Theme.line, lineWidth: 1) }
                }
                .accessibilityLabel("Cancel")
                Button(action: save) {
                    Text("save").font(Theme.mono(.footnote, .bold)).foregroundStyle(empty ? Theme.dim : Theme.bg)
                        .padding(.horizontal, 20).frame(minHeight: 40)
                        .background(empty ? Theme.line : Theme.red, in: RoundedRectangle(cornerRadius: 6))
                }
                .disabled(empty)
                .accessibilityLabel("Save")
            }
            .buttonStyle(.plain)
        }
        .padding(16)
        .background(Theme.bar, in: RoundedRectangle(cornerRadius: 10))
        .overlay { RoundedRectangle(cornerRadius: 10).stroke(Theme.line, lineWidth: 1) }
        .padding(.horizontal, 14)
        // The prompt and its keys must stay above the keyboard.
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
        .onAppear { typing = true }
    }
}

/// PushLineView says why pushes are not coming, with Settings when he turned
/// them off.
struct PushLineView: View {
    let line: PushRegistrar.Line

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(line.words).font(Theme.mono(.footnote)).foregroundStyle(Theme.soft)
            if line == .off, let settings = URL(string: UIApplication.openSettingsURLString) {
                Button("Open Settings") { UIApplication.shared.open(settings) }.font(Theme.mono(.footnote))
            }
        }
        .accessibilityIdentifier("push-line")
    }
}

/// PaneRowView is one pane as two lines of a terminal: a state dot, his name,
/// and its context as a bar of blocks; then its state, bead and where it runs.
/// A pane that is not running is one dim line.
struct PaneRowView: View {
    let row: PaneRow
    var waiting: String?
    /// At the accessibility text sizes the meter goes under the name, which it would squeeze out.
    @Environment(\.dynamicTypeSize) private var size

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(alignment: .center, spacing: 9) {
                Text(row.gone ? "○" : "●").font(Theme.mono(.caption)).foregroundStyle(color)
                Text(row.name.lowercased())
                    .font(Theme.mono(.body, row.gone ? .regular : .semibold))
                    .foregroundStyle(row.gone ? Theme.dim : Theme.bright)
                    .lineLimit(1)
                Spacer(minLength: 8)
                if !size.isAccessibilitySize { trailing }
            }
            if size.isAccessibilitySize {
                HStack(spacing: 9) { trailing }.padding(.leading, 19)
            }
            if !row.gone {
                (Text(row.stateLabel).foregroundColor(color)
                    + Text(row.bead.map { " · \($0)" } ?? "")
                    + Text(" · \(row.ref.pane)@\(row.ref.rig)"))
                    .font(Theme.mono(.caption)).foregroundStyle(Theme.dim)
                    .lineLimit(1)
                    .padding(.leading, 19)
            }
            if let waiting {
                Text(waiting).font(Theme.mono(.caption)).foregroundStyle(Theme.orange).lineLimit(2)
                    .padding(.leading, 19)
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
    }

    /// trailing is what stands at the end of the row: its context, or that it is not running.
    @ViewBuilder private var trailing: some View {
        if row.gone {
            Text("not running").font(Theme.mono(.caption)).foregroundStyle(Theme.dim).lineLimit(1)
        } else if let pct = row.contextPercent {
            ContextBarView(percent: pct)
            Text("\(pct)%").font(Theme.mono(.caption)).foregroundStyle(Theme.soft).lineLimit(1)
                .frame(minWidth: 36, alignment: .trailing)
        }
    }

    /// spoken is the row read aloud, and what the UI tests find it by: the
    /// same words in the same order as before the terminal look.
    private var spoken: String {
        var parts = [row.name]
        if let pct = row.contextPercent { parts.append("\(pct)%") }
        parts.append(row.stateLabel)
        if let bead = row.bead { parts.append(bead) }
        parts.append("\(row.ref.pane) · \(row.ref.rig)")
        if let waiting { parts.append(waiting) }
        return parts.joined(separator: ", ")
    }

    private var color: Color {
        if row.gone { return Theme.dim }
        if row.atDialog { return Theme.orange }
        switch row.state {
        case "running", "background": return Theme.green
        case "idle": return Theme.blue
        default: return Theme.grey
        }
    }
}

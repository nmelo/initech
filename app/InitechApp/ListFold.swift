import InitechCore
import SwiftUI

/// ListFold is the list beside the pane on iPad, folded away so that the pane
/// has the whole width. His choice is a setting of this device and stays. It
/// holds only while a pane is open: with none, the list is the only way on.
enum ListFold {
    /// key is where the choice is stored: a yes or no, nothing of his rigs.
    static let key = "list-folded"

    static func columns(folded: Bool, paneOpen: Bool) -> NavigationSplitViewVisibility {
        folded && paneOpen ? .detailOnly : .all
    }

    /// folded(by:) is his choice after the system moved the columns, by its own swipe.
    /// Away is asked first: on an iPad the system's .automatic equals .detailOnly.
    static func folded(by columns: NavigationSplitViewVisibility, was: Bool, paneOpen: Bool) -> Bool {
        guard paneOpen else { return was }
        if columns == .detailOnly { return true }
        return columns == .automatic ? was : false
    }

    /// folded(after:) is his choice after a tapped push: a question is shown in the list, so the list comes back.
    static func folded(after route: PushRoute, was: Bool) -> Bool {
        if case .bead = route { return false }
        return was
    }

    /// covers says the open pane is all there is on the screen: over the list on iPhone, or beside a folded one.
    static func covers(folded: Bool, stacked: Bool) -> Bool { stacked || folded }
}

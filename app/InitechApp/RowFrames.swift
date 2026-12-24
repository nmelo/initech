import InitechCore
import SwiftUI

/// RowFrames is where the conversation's rows stand on screen, the screen's
/// room, and what is held while the pane gets another width. It is measured on
/// every scroll and draws nothing.
@MainActor
final class RowFrames {
    var of: [String: CGRect] = [:]
    /// height is how tall the row he reads in is.
    var height: CGFloat = 0
    private(set) var room: CGFloat = 0
    /// width is the pane's, the one source for it: two that differ by a point
    /// would never come to rest.
    private(set) var width: CGFloat = 0
    /// holding is the time from a new width until the text stands in it: what
    /// moves then is not his reading. was is where he read, nil at the end.
    private(set) var holding = false
    private(set) var was: (place: Reading, height: CGFloat)?
    var settle: Task<Void, Never>?

    /// stays is where he reads as entries are about to go from the conversation.
    var stays: Reading?

    /// went is noted as entries are about to go, until the content is shorter by them.
    private var went = false
    func entriesGo() { went = true }

    /// takesGone is true once for that note: for the first change in which the content is shorter.
    func takesGone(from old: EndKeeper.Shape, to new: EndKeeper.Shape) -> Bool {
        guard went, new.content < old.content else { return false }
        went = false
        return true
    }

    /// rearranged is the place to put him back to, when rows went or came above
    /// what he reads; nil when nothing above it changed, or it is gone itself.
    func rearranged(from before: [String], to ids: [String]) -> Reading? {
        defer { stays = nil }
        guard let stays, let was = before.firstIndex(of: stays.id), let now = ids.firstIndex(of: stays.id),
              before[..<was] != ids[..<now] else { return nil }
        return stays
    }

    /// screen takes the room; true when what moved says something of where he is.
    func screen(room: CGFloat) -> Bool {
        if room > 0 { self.room = room } // also while he is held: he is put back by the screen's height now
        return !holding
    }

    /// takes is true for a new width under which he is to be held. The first is no change.
    func takes(width: CGFloat, holds: Bool, reading: Reading?) -> Bool {
        guard width > 0, width != self.width else { return false }
        let first = self.width == 0
        self.width = width
        guard !first, holds else { return false }
        if !holding { (holding, was) = (true, reading.map { ($0, height) }) }
        return true
    }

    func rests() { (holding, was) = (false, nil) }
}

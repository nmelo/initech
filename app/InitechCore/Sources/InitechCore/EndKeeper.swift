import Foundation

/// EndKeeper knows whether he is at the end of the conversation, and keeps him
/// there. At the end, whatever grows or takes room (an entry, a longer reply,
/// the keyboard, a band) leaves him at the end. Once he has scrolled up he is
/// reading, and nothing moves him: only he goes back down.
public struct EndKeeper: Equatable, Sendable {
    /// Shape is what the scroll view measures: its room, its content, and how far down it is.
    public struct Shape: Equatable, Sendable {
        public var room: Double, content: Double, offset: Double
        public init(room: Double, content: Double, offset: Double) {
            (self.room, self.content, self.offset) = (room, content, offset)
        }
        /// below is what is left under the screen.
        var below: Double { content - offset - room }
    }

    public private(set) var atEnd = true
    /// near is how close to the end still counts as the end.
    static let near = 40.0

    public init() {}

    /// changed takes a new shape; true asks the view to go to the end. gone says
    /// that this change is entries taken away. A shorter content by itself says
    /// nothing: the lazy list guesses the height of what it has not drawn, going
    /// to the end makes it guess anew, and a pull for each guess never comes to rest.
    public mutating func changed(from old: Shape, to new: Shape, gone: Bool = false) -> Bool {
        // A view on its way off the screen has no room or nothing in it: that says nothing of where he is.
        guard new.room > 0, new.content > 0 else { return false }
        if new.below < Self.near {
            atEnd = true
            // More room under the end is empty, and so it is when entries went: the
            // view goes up with it. Pulled past the end by a finger neither is so,
            // and it springs back by itself.
            return new.below < -1 && (new.room > old.room || gone)
        }
        // Only a person moves the view up: a smaller content or a larger room
        // leaves the end on screen, which the line above has seen.
        if new.offset < old.offset { atEnd = false }
        // After a moment with no room at all the view stands anywhere: that counts as a change too.
        return atEnd && (new.content > old.content || new.room < old.room || old.room <= 0)
    }

    /// goes records that the view is on its way to the end: he asked, or sent a message.
    public mutating func goes() { atEnd = true }
    /// leaves records that the view was put elsewhere: back where he was reading.
    public mutating func leaves() { atEnd = false }
}

/// RowPut puts a row back where it stood on screen, step by step. The row's
/// place is measured from the screen's edge, and a scroll sets it from under
/// the header; and a row far away has no real height until it is drawn. So each
/// step looks at where the row is and moves it by what is still missing.
public struct RowPut: Equatable, Sendable {
    public enum Step: Equatable, Sendable {
        /// done: it stands there.
        case done
        /// again: it is not drawn yet; scroll it to the top once more and look again.
        case again
        /// anchor: scroll it so that this share of the row lies on the same share of the screen.
        case anchor(Double)
    }

    /// steps is how many looks it may take.
    public static let steps = 10
    private let wanted: Double
    private let was: Double?
    private var asked = 0.0

    /// height is how tall the row was when it stood there, given when its text
    /// may have wrapped anew since: what was above the screen is then the same
    /// share of it, not the same number of points.
    public init(wanted: Double, height: Double? = nil) { (self.wanted, was) = (wanted, height) }

    /// next takes where the row's top is seen (nil when it is not drawn), its
    /// height, and the screen's room.
    public mutating func next(seen: Double?, height: Double, room: Double) -> Step {
        guard let seen else { return .again }
        var wanted = wanted
        if wanted < 0, let was, was > 0 { wanted *= height / was }
        guard abs(seen - wanted) > 0.5 else { return .done }
        let spare = room - height
        guard abs(spare) > 1 else { return .done } // as tall as the screen: no share of it moves it
        asked += wanted - seen
        return .anchor(asked / spare)
    }
}

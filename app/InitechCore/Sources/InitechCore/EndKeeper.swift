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

    /// changed takes a new shape; true asks the view to go to the end.
    public mutating func changed(from old: Shape, to new: Shape) -> Bool {
        if new.below < Self.near {
            atEnd = true
            return false
        }
        // Only a person moves the view up: a smaller content or a larger room
        // leaves the end on screen, which the line above has seen.
        if new.offset < old.offset { atEnd = false }
        return atEnd && (new.content > old.content || new.room < old.room)
    }

    /// goes records that the view is on its way to the end: he asked, or sent a message.
    public mutating func goes() { atEnd = true }
    /// leaves records that the view was put elsewhere: back where he was reading.
    public mutating func leaves() { atEnd = false }
}

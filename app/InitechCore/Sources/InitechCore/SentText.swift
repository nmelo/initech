import Foundation

/// SentText is a message he sent from this device, until the conversation
/// carries it. Its state is what is known about it. The judgement of whether
/// it arrived is made here and nowhere else.
public struct SentText: Equatable, Sendable, Identifiable {
    public enum State: Equatable, Sendable {
        /// going: sent, and no answer yet.
        case going
        /// answered: the Mac has it, with its verdict (delivered, held, not confirmed).
        case answered(SendResult)
        /// notIn: the Mac said it did not go in, and why.
        case notIn(String)
        /// lost: no answer came, so it may have arrived; the conversation has not been read since.
        case lost
        /// unknown: no answer came, and the conversation read since does not carry it.
        case unknown
    }

    public var id: String
    public var text: String
    public var at: Date
    /// after is the newest entry the conversation held when it was sent, if any was known.
    public var after: String?
    public var state: State

    public init(id: String, text: String, at: Date, after: String?, state: State = .going) {
        (self.id, self.text, self.at, self.after, self.state) = (id, text, at, after, state)
    }

    /// slack is how far the Mac's clock may be behind this device's.
    static let slack: TimeInterval = 120

    /// judged is the state an answer gives.
    public static func judged(_ r: SendResult) -> State {
        r.outcome == .notDelivered ? .notIn(r.words.isEmpty ? "not delivered" : r.words) : .answered(r)
    }

    /// judged is the state a failed send gives. Only a Mac that said so, or a
    /// connection refused before the message could leave, means it did not go in.
    public static func judged(_ error: Error) -> State {
        switch error {
        case ServiceError.status(_, let words?): .notIn(words)
        case ServiceError.unauthorized, ServiceError.certificateRefused: .notIn("not delivered: \(plainWords(error))")
        default: .lost
        }
    }

    /// isCarried says a new entry of the conversation is this message.
    public func isCarried(by m: Message) -> Bool {
        guard m.kind == .nelson, m.text == text else { return false }
        return Self.time(m).map { $0 >= at.addingTimeInterval(-Self.slack) } ?? true
    }

    /// time is an entry's own time, written with or without fractions of a second.
    static func time(_ m: Message) -> Date? {
        guard let at = m.at else { return nil }
        return (try? Date(at, strategy: Date.ISO8601FormatStyle(includingFractionalSeconds: true)))
            ?? (try? Date(at, strategy: .iso8601))
    }

    /// carrier is this message's entry on a page of the conversation. "yes" said
    /// yesterday is not the "yes" just sent: only an entry after the newest one
    /// held at sending counts, or, when that one is not on the page, one whose
    /// own time says so.
    public func carrier(in page: [Message]) -> Message? {
        if let after, let i = page.firstIndex(where: { $0.id == after }) {
            return page[(i + 1)...].first(where: isCarried)
        }
        return page.first { Self.time($0) != nil && isCarried(by: $0) }
    }

    /// Again is what he may do with it: send again only where it surely did not
    /// go in; where that is not known, a second send could arrive twice and the button says so.
    public enum Again: String, Sendable { case sendAgain = "send again", sendAnyway = "send anyway" }

    public var again: Again? {
        switch state {
        case .notIn: .sendAgain
        case .unknown: .sendAnyway
        case .going, .answered, .lost: nil
        }
    }

    /// words is the line under the message, nil when there is nothing to say.
    public var words: String? {
        switch state {
        case .going, .answered: nil
        case .notIn(let why): why
        case .lost: "No answer from the Mac yet."
        case .unknown: "It is not known if this arrived. Look at the pane first."
        }
    }

    /// waits says it is still his own unsent text: what is kept past the lock.
    public var waits: Bool { if case .answered = state { false } else { true } }
}

/// SentLine keeps the message line empty after Send. The keyboard can put its
/// pending correction into the line just after it was emptied, and the text he
/// sent is back; for a moment after Send such a text is dropped. What he types
/// next is not that text and stays.
public struct SentLine: Equatable, Sendable {
    private var words: Int?
    private var sent = ""

    public init() {}

    public mutating func sending(_ text: String) { (sent, words) = (text, Self.count(text)) }
    public mutating func settled() { words = nil }

    /// cameBack says the line holds the sent text again, as it was or corrected.
    public func cameBack(_ text: String) -> Bool {
        guard let words, !text.isEmpty else { return false }
        if text.trimmingCharacters(in: .whitespacesAndNewlines) == sent.trimmingCharacters(in: .whitespacesAndNewlines) { return true }
        return text.count >= 2 && abs(Self.count(text) - words) <= 1 && text.count * 2 >= sent.count
    }

    private static func count(_ text: String) -> Int { text.split(whereSeparator: \.isWhitespace).count }
}

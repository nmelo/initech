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
        /// notIn: the Mac turned it away before anything was typed, and why.
        case notIn(String)
        /// unsure: the Mac typed it and did not see it taken, in its own words:
        /// the text may still stand in the pane's box.
        case unsure(String)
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
        guard r.outcome == .notDelivered else { return .answered(r) }
        let words = r.words.isEmpty ? "not delivered" : r.words
        return r.verdict == "refused" ? .notIn(words) : .unsure(words)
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
    /// own time says so. Of a message the Mac surely has, an entry without a time will do.
    public func carrier(in page: [Message]) -> Message? {
        if let after, let i = page.firstIndex(where: { $0.id == after }) {
            return page[(i + 1)...].first(where: isCarried)
        }
        return page.first { (!waits || Self.time($0) != nil) && isCarried(by: $0) }
    }

    /// Again is what he may do with it: send again only where nothing was typed;
    /// everywhere else a second send could arrive twice, and the button says so.
    public enum Again: String, Sendable { case sendAgain = "send again", sendAnyway = "send anyway" }

    public var again: Again? {
        switch state {
        case .notIn: .sendAgain
        case .unsure: .sendAnyway
        case .unknown: .sendAnyway
        case .going, .answered, .lost: nil
        }
    }

    /// words is the line under the message, nil when there is nothing to say.
    public var words: String? {
        switch state {
        case .going, .answered: nil
        case .notIn(let why), .unsure(let why): why
        case .lost: "No answer from the Mac yet."
        case .unknown: "It is not known if this arrived. Look at the pane first."
        }
    }

    /// refused says the Mac answered that it is not in: shown as a failure, not as a question.
    public var refused: Bool {
        switch state {
        case .notIn, .unsure: true
        case .going, .answered, .lost, .unknown: false
        }
    }

    /// waits says it is still his own unsent text: what is kept past the lock.
    public var waits: Bool { if case .answered = state { false } else { true } }
}

/// SentLine keeps the message line empty after Send. The keyboard and dictation
/// write into the line on their own, and the text he just sent is back. Only
/// that text is ever taken out: come back whole, or corrected in the moment of
/// Send. His next text always wins, however much it looks like the one before:
/// a leftover word is a glitch, a lost one is his.
public struct SentLine: Equatable, Sendable {
    private var sent: String?
    /// moment is Send itself: the line has not changed since, so what is written now is no hand's.
    private var moment = false

    public init() {}

    public mutating func sending(_ text: String) { (sent, moment) = (Self.plain(text), true) }
    /// settled ends the watch: from here on the same words are his.
    public mutating func settled() { sent = nil }

    /// left is what the line should hold after it changed from old to new, nil
    /// when new is his and stays.
    public mutating func left(in new: String, from old: String) -> String? {
        let first = moment
        moment = false
        guard let sent, !sent.isEmpty, !new.isEmpty else { return nil }
        // He types a character at a time; the sent text comes back in one change.
        guard first || new.count >= old.count + 2 else { return nil }
        let now = Self.plain(new)
        return now == sent || first && Self.corrected(now, from: sent) ? "" : nil
    }

    /// plain is the text without what dictation adds as it ends: a capital at the start, a full stop, a space.
    private static func plain(_ text: String) -> String {
        var t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if t.hasSuffix(".") { t.removeLast() }
        return t.prefix(1).lowercased() + t.dropFirst()
    }

    /// corrected says a is b with its last word put right by the keyboard: the
    /// same letters in another order, or one letter more, less or other. A
    /// number is never a correction.
    private static func corrected(_ a: String, from b: String) -> Bool {
        let (new, old) = (a.split(separator: " "), b.split(separator: " "))
        guard new.count == old.count, new.dropLast() == old.dropLast(), let x = new.last?.lowercased(), let y = old.last?.lowercased(),
              !(x + y).contains(where: \.isNumber) else { return false }
        if x.sorted() == y.sorted() { return true }
        let (long, short) = x.count >= y.count ? (Array(x), Array(y)) : (Array(y), Array(x))
        guard long.count - short.count <= 1 else { return false }
        let same = zip(long, short).prefix { $0 == $1 }.count
        return long.dropFirst(same + 1).elementsEqual(short.dropFirst(long.count == short.count ? same + 1 : same))
    }
}

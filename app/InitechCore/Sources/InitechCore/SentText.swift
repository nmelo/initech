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
    /// own time says so. Of a message the Mac surely has, an entry without a time will do.
    public func carrier(in page: [Message]) -> Message? {
        if let after, let i = page.firstIndex(where: { $0.id == after }) {
            return page[(i + 1)...].first(where: isCarried)
        }
        return page.first { (!waits || Self.time($0) != nil) && isCarried(by: $0) }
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

/// SentLine keeps the message line empty after Send. The keyboard and dictation
/// write into the line on their own: a pending correction just after it was
/// emptied, a dictated text once more when the dictation ends. Then the text he
/// sent is back. That text is taken out again; what he types or says next stays.
public struct SentLine: Equatable, Sendable {
    private var sent: [String]?
    /// emptied says the line has been seen empty since Send.
    private var emptied = false

    public init() {}

    public mutating func sending(_ text: String) { (sent, emptied) = (Self.words(text), false) }
    /// settled ends the watch: from here on the same words are his.
    public mutating func settled() { sent = nil }

    /// left is what the line should hold after it changed from old to new, nil
    /// when new is his and stays. A person types a character at a time; the
    /// sent text comes back whole, in one change.
    public mutating func left(in new: String, from old: String) -> String? {
        if new.isEmpty { emptied = true }
        guard let sent, !sent.isEmpty, !new.isEmpty else { return nil }
        guard new.count >= old.count + 2 || !emptied else { return nil }
        let now = Self.words(new)
        if now == sent { return "" }
        // The whole text again and more of it: he sent while still speaking. The rest is his.
        if now.starts(with: sent) {
            return new.split(whereSeparator: \.isWhitespace).filter { !Self.words(String($0)).isEmpty }
                .dropFirst(sent.count).joined(separator: " ")
        }
        // The last word corrected.
        if now.count == sent.count, now.dropLast() == sent.dropLast(), Self.near(now[now.count - 1], sent[sent.count - 1]) { return "" }
        return nil
    }

    /// words is the text as it is compared: no case, no punctuation.
    private static func words(_ text: String) -> [String] {
        text.lowercased().split(whereSeparator: \.isWhitespace)
            .map { String($0.unicodeScalars.filter(CharacterSet.alphanumerics.contains)) }.filter { !$0.isEmpty }
    }

    /// near says b can be a's correction: the same letters but for two.
    private static func near(_ a: String, _ b: String) -> Bool {
        abs(a.count - b.count) <= 2 && a.first == b.first && Array(a).difference(from: Array(b)).count <= 4
    }
}

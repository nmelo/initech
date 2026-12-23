import Foundation

/// EngineWord is the engine an agent runs and its model, as the pane's header
/// names them: "claude opus-5-6", "codex gpt-6.3". Both come from the Mac as
/// they are; there is no table of names here, so a new model needs no new app.
public struct EngineWord: Equatable, Sendable {
    public let engine: String
    /// model is nil when it is not known: the engine then stands alone.
    public let model: String?

    /// init is nil when the engine is not known: then nothing is shown, whatever the model says.
    public init?(engine: String?, model: String?) {
        guard let engine = engine?.trimmingCharacters(in: .whitespaces), !engine.isEmpty else { return nil }
        self.engine = engine
        self.model = model.flatMap { Self.name($0, of: engine) }
    }

    /// name is a model without what is not its name: a provider before a "/",
    /// the engine's own name in front, the size of its context, a date at the end.
    private static func name(_ sent: String, of engine: String) -> String? {
        var m = sent.trimmingCharacters(in: .whitespaces)
        guard !m.hasPrefix("<") else { return nil } // a stand-in such as <synthetic>, not a model
        if let slash = m.lastIndex(of: "/") { m = String(m[m.index(after: slash)...]) }
        for end in [#"\s*\[[^\]]*\]$"#, #"\s*\([^)]*context\)$"#, #"-20\d{6}$"#] {
            m = m.replacingOccurrences(of: end, with: "", options: [.regularExpression, .caseInsensitive])
        }
        if m.lowercased().hasPrefix(engine.lowercased() + "-") { m = String(m.dropFirst(engine.count + 1)) }
        return m.isEmpty || m.lowercased() == engine.lowercased() ? nil : m
    }

    /// spoken is the words VoiceOver reads.
    public var spoken: String {
        model.map { "\(engine), model \($0.replacingOccurrences(of: "-", with: " "))" } ?? engine
    }
}

/// HeaderLine is the line under a pane's name: its state, where it runs, and
/// its engine and model. The type is monospaced, so what fits is counted in
/// characters. Where a pane runs gives way first, then the model; what it is
/// doing and which engine it is are never cut.
public enum HeaderLine {
    private static let dot = " · "
    /// least is how much of the place or the model is worth showing, its "…" included.
    private static let least = 5

    public static func fit(state: String, place: String, word: EngineWord?, columns: Int) -> String {
        guard let word else { return state + dot + place } // the line it was, cut by the screen
        let end = dot + word.engine
        let model = word.model.map { " " + $0 } ?? ""
        let spare = columns - state.count - end.count - model.count - dot.count
        if place.count <= spare { return state + dot + place + end + model }
        if spare >= least { return state + dot + cut(place, to: spare) + end + model }
        let left = columns - state.count - end.count
        if model.count <= left { return state + end + model }
        return state + end + (left >= least ? cut(model, to: left) : "")
    }

    private static func cut(_ s: String, to n: Int) -> String { s.prefix(n - 1) + "…" }
}

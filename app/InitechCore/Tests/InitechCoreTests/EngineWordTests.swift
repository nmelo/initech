import XCTest
@testable import InitechCore

final class EngineWordTests: XCTestCase {
    private func words(_ engine: String?, _ model: String?) -> [String?] {
        let w = EngineWord(engine: engine, model: model)
        return [w?.engine, w?.model]
    }

    func testTheFourEngines_WithTheirModels() {
        XCTAssertEqual(words("claude", "claude-opus-5-6"), ["claude", "opus-5-6"])
        XCTAssertEqual(words("codex", "gpt-6.3"), ["codex", "gpt-6.3"])
        XCTAssertEqual(words("grok", "grok-4.5"), ["grok", "4.5"])
        XCTAssertEqual(words("agy", "gemini-3-pro"), ["agy", "gemini-3-pro"])
    }

    /// Shown as the Mac sends it, without a provider, a date or the size of its context.
    func testTheModel_LosesOnlyWhatIsNotItsName() {
        for (sent, shown) in [("Haiku 5.5", "Haiku 5.5"), ("claude-haiku-5-5", "haiku-5-5"), ("claude-haiku-4-5-20251001", "haiku-4-5"),
                              ("claude-opus-5-6[1m]", "opus-5-6"), ("Opus 5.6 (1M context)", "Opus 5.6"), ("anthropic/claude-opus-5-6", "opus-5-6"),
                              ("openai/gpt-6.3-astra", "gpt-6.3-astra"), ("claudette-2", "claudette-2"), ("a-model-nobody-knows-yet", "a-model-nobody-knows-yet")] {
            XCTAssertEqual(EngineWord(engine: "claude", model: sent)?.model, shown, sent)
        }
    }

    func testAModelThatIsNotKnown_LeavesTheEngineAlone() {
        for none in [nil, "", "  ", "<synthetic>", "claude", "[1m]"] as [String?] {
            XCTAssertEqual(words("claude", none), ["claude", nil], none ?? "nil")
        }
    }

    func testAnEngineThatIsNotKnown_ShowsNothing() {
        for none in [nil, "", " "] as [String?] { XCTAssertNil(EngineWord(engine: none, model: "claude-opus-5-6")) }
    }

    // MARK: the line under the pane's name

    private let opus = EngineWord(engine: "claude", model: "claude-opus-5-6")

    func testWithRoom_TheLineIsWhole_AndWithoutAnEngineAsBefore() {
        XCTAssertEqual(HeaderLine.fit(state: "working", place: "super@rig-a", word: opus, columns: 60), "working · super@rig-a · claude opus-5-6")
        XCTAssertEqual(HeaderLine.fit(state: "idle", place: "eng1@rig-a", word: EngineWord(engine: "codex", model: nil), columns: 60), "idle · eng1@rig-a · codex")
        for columns in [4, 20, 60] {
            XCTAssertEqual(HeaderLine.fit(state: "working", place: "integration-and-release@rig-a", word: nil, columns: columns),
                           "working · integration-and-release@rig-a", "no engine: the line is the one it was, cut by the screen as before")
        }
    }

    /// The place gives way first, then the model; the state and the engine never.
    func testWhenItIsTooLong_ThePlaceIsCutFirst_ThenTheModel_NeverTheStateOrTheEngine() {
        let place = "integration-and-release-engineer-two@warehouse"
        func line(_ columns: Int) -> String { HeaderLine.fit(state: "working", place: place, word: opus, columns: columns) }
        XCTAssertEqual(line(48), "working · integration-and-rel… · claude opus-5-6")
        XCTAssertEqual(line(28), "working · claude opus-5-6", "too little left of the place to say anything")
        XCTAssertEqual(line(22), "working · claude opus…")
        XCTAssertEqual(line(16), "working · claude")
        XCTAssertEqual(line(5), "working · claude")
        for columns in 1...80 {
            let l = line(columns)
            XCTAssertTrue(l.hasPrefix("working"), l)
            XCTAssertTrue(l.contains(" · claude"), l)
            XCTAssertLessThanOrEqual(l.count, max(columns, "working · claude".count), l)
        }
    }

    func testVoiceOver_ReadsWords() {
        XCTAssertEqual(EngineWord(engine: "claude", model: "claude-opus-5-6")?.spoken, "claude, model opus 5 6")
        XCTAssertEqual(EngineWord(engine: "codex", model: "gpt-6.3")?.spoken, "codex, model gpt 6.3")
        XCTAssertEqual(EngineWord(engine: "agy", model: nil)?.spoken, "agy")
    }

    /// The fields as the service sends them, and an older service that sends neither.
    func testTheStatus_CarriesEngineAndModel_AndAnOlderOneStillReads() throws {
        func agent(_ more: String) throws -> AgentStatus {
            try JSONDecoder.service.decode(AgentStatus.self, from: Data(#"{"role":"eng1","state":"idle","alive":true\#(more)}"#.utf8))
        }
        let new = try agent(#","engine":"codex","account":{"user":null,"model":"gpt-6.3"}"#)
        XCTAssertEqual(new.engineWord, EngineWord(engine: "codex", model: "gpt-6.3"))
        XCTAssertNil(try agent("").engineWord)
        XCTAssertNil(try agent(#","engine":null,"account":{"user":"x","model":"claude-opus-5-6"}"#).engineWord)
        XCTAssertEqual(try agent(#","engine":"grok","account":null"#).engineWord, EngineWord(engine: "grok", model: nil))
    }
}

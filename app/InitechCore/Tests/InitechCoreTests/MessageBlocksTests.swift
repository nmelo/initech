import XCTest
@testable import InitechCore

/// A reply's text split into the blocks it is written in, so the pane draws a table as a table.
final class MessageBlocksTests: XCTestCase {
    func testHeadingsParagraphsAndRules() {
        XCTAssertEqual(MessageBlock.parse("## The survey ##\nAll three bays.\nTwo lines stay two lines.\n\n---\nLast."),
                       [.heading(level: 2, text: "The survey"), .paragraph("All three bays.\nTwo lines stay two lines."), .rule, .paragraph("Last.")])
        XCTAssertEqual(MessageBlock.parse("#hashtag is not a heading"), [.paragraph("#hashtag is not a heading")])
    }

    func testLists_KeepTheirMarksDepthAndContinuations() {
        let text = "- one\n- two is long\n  and goes on\n  - under two\n1. first\n2) second\n* star"
        XCTAssertEqual(MessageBlock.parse(text), [
            .item(depth: 0, marker: "-", text: "one"), .item(depth: 0, marker: "-", text: "two is long\nand goes on"),
            .item(depth: 1, marker: "-", text: "under two"), .item(depth: 0, marker: "1.", text: "first"),
            .item(depth: 0, marker: "2)", text: "second"), .item(depth: 0, marker: "-", text: "star")])
    }

    func testCode_IsKeptExactly_EvenWhenTheFenceNeverCloses() {
        XCTAssertEqual(MessageBlock.parse("Run:\n```sh\n# not a heading\n  | not | a table\n\necho\n```\nDone."),
                       [.paragraph("Run:"), .code("# not a heading\n  | not | a table\n\necho"), .paragraph("Done.")])
        XCTAssertEqual(MessageBlock.parse("```\nstill open"), [.code("still open")])
        XCTAssertEqual(MessageBlock.parse("- step\n  ```\n  make\n    all\n  ```"), [.item(depth: 0, marker: "-", text: "step"), .code("make\n  all")])
    }

    func testATable_WithItsCells_AndAPipeInsideCodeOrEscaped() {
        let got = MessageBlock.parse("| Bay | Notes |\n|:--|--:|\n| one | `a|b` |\n| two | c \\| d |\n| three |\nafter")
        XCTAssertEqual(got, [.table(MessageTable(header: ["Bay", "Notes"], rows: [["one", "`a|b`"], ["two", "c | d"], ["three", ""]], trailing: [false, true])),
                             .paragraph("after")])
    }

    /// No text is ever lost: a row with more cells than the header keeps them, and a line of pipes with no rule under it is text.
    func testATableThatIsNotOne_IsText_AndExtraCellsStay() {
        XCTAssertEqual(MessageBlock.parse("ls | wc -l\nnext"), [.paragraph("ls | wc -l\nnext")])
        XCTAssertEqual(MessageBlock.parse("|a|b|\n|-|-|\n|1|2|3|"), [.table(MessageTable(header: ["a", "b"], rows: [["1", "2 | 3"]], trailing: [false, false]))])
    }

    func testQuotes_JoinTheirLines() {
        XCTAssertEqual(MessageBlock.parse("> four days\n> at least\n\nok"), [.quote("four days\nat least"), .paragraph("ok")])
    }

    /// Feed it nothing: no text, or only blank lines, is no blocks.
    func testNothing_IsNoBlocks() {
        XCTAssertEqual(MessageBlock.parse(""), [])
        XCTAssertEqual(MessageBlock.parse("\n  \n"), [])
    }

    /// Every word of a long mixed reply is in some block.
    func testEveryWordSurvives() {
        let text = "# A\nalpha **beta**\n- gamma\n  delta\n> epsilon\n```\nzeta\n```\n|eta|theta|\n|---|---|\n|iota|kappa|\n\nlambda\n***\nmu"
        let all = MessageBlock.parse(text).map { String(describing: $0) }.joined()
        for w in ["alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta", "iota", "kappa", "lambda", "mu"] { XCTAssertTrue(all.contains(w), w) }
    }

    func testColumnWidths_CountWhatIsSeen_AndStopAtTheMost() {
        let t = MessageTable(header: ["a", "Notes"], rows: [["**bold**", String(repeating: "x", count: 90)], ["日本", "y"]], trailing: [false, false])
        XCTAssertEqual(t.columnWidths(most: 28), [4, 28], "marks are not seen and take no room; a wide character takes two")
    }
}

import Foundation

/// MessageBlock is one block of a reply: agents write Markdown, and a table or
/// a list drawn as its raw marks cannot be read on a phone. Only the blocks
/// are split here; the marks inside a line (bold, code, a link) are left in
/// the text for MessageText.inline. Lines stay as they were written: a single
/// line break is kept, as the pane on the Mac shows it. No text is ever
/// dropped: what is not clearly a block is a paragraph.
public enum MessageBlock: Equatable, Sendable {
    case heading(level: Int, text: String)
    case paragraph(String)
    /// item is one list line; depth 0 is the outermost list.
    case item(depth: Int, marker: String, text: String)
    case code(String)
    case quote(String)
    case table(MessageTable)
    case rule

    /// parse splits a message into its blocks.
    public static func parse(_ text: String) -> [MessageBlock] {
        let lines = text.replacingOccurrences(of: "\r\n", with: "\n").components(separatedBy: "\n")
        var out: [MessageBlock] = []
        var words: [String] = []     // the paragraph being gathered
        var indents: [Int] = []      // the indent of each open list level
        var inItem = false           // the line before belongs to the last list item
        func endParagraph() {
            if !words.isEmpty { out.append(.paragraph(words.joined(separator: "\n"))) }
            words = []
        }
        var i = 0
        while i < lines.count {
            let line = lines[i], bare = line.trimmingCharacters(in: .whitespaces), indent = Self.indent(line)
            if bare.isEmpty { endParagraph(); inItem = false; i += 1; continue }
            if let fence = Self.fence(bare) {
                endParagraph(); inItem = false
                var body: [String] = []
                i += 1
                while i < lines.count {
                    let end = lines[i].trimmingCharacters(in: .whitespaces)
                    if end.hasPrefix(fence), end.allSatisfy({ $0 == fence.first }) { break }
                    body.append(Self.without(indent, lines[i]))
                    i += 1
                }
                i += 1
                out.append(.code(body.joined(separator: "\n")))
                continue
            }
            if let (table, next) = MessageTable.read(lines, from: i) {
                endParagraph(); inItem = false; indents = []
                out.append(.table(table)); i = next
                continue
            }
            if Self.isRule(bare) { endParagraph(); inItem = false; indents = []; out.append(.rule); i += 1; continue }
            if let h = Self.heading(bare) { endParagraph(); inItem = false; indents = []; out.append(h); i += 1; continue }
            if bare.hasPrefix(">") {
                endParagraph(); inItem = false
                var said: [String] = []
                while i < lines.count, lines[i].trimmingCharacters(in: .whitespaces).hasPrefix(">") {
                    said.append(lines[i].trimmingCharacters(in: .whitespaces).dropFirst().trimmingCharacters(in: .whitespaces))
                    i += 1
                }
                out.append(.quote(said.joined(separator: "\n")))
                continue
            }
            if let (marker, rest) = Self.item(bare) {
                endParagraph()
                while let last = indents.last, last > indent { indents.removeLast() }
                if indents.last != indent { indents.append(indent) }
                out.append(.item(depth: indents.count - 1, marker: marker, text: rest))
                inItem = true; i += 1
                continue
            }
            if inItem, indent >= 2, case let .item(depth, marker, text)? = out.last {
                out[out.count - 1] = .item(depth: depth, marker: marker, text: text + "\n" + bare)
                i += 1
                continue
            }
            inItem = false
            if indent == 0 { indents = [] }
            words.append(line)
            i += 1
        }
        endParagraph()
        return out
    }

    private static func indent(_ line: String) -> Int {
        var n = 0
        for c in line { if c == " " { n += 1 } else if c == "\t" { n += 4 } else { break } }
        return n
    }

    private static func without(_ indent: Int, _ line: String) -> String {
        String(line.dropFirst(min(indent, line.prefix { $0 == " " }.count)))
    }

    private static func fence(_ bare: String) -> String? {
        for mark in ["```", "~~~"] where bare.hasPrefix(mark) {
            let run = String(bare.prefix { $0 == mark.first })
            return bare.dropFirst(run.count).contains("`") ? nil : run // ```a``` on one line is inline code
        }
        return nil
    }

    private static func isRule(_ bare: String) -> Bool {
        let marks = bare.filter { $0 != " " }
        return marks.count >= 3 && ["-", "*", "_"].contains(where: { m in marks.allSatisfy { $0 == m } })
    }

    private static func heading(_ bare: String) -> MessageBlock? {
        let level = bare.prefix { $0 == "#" }.count
        guard (1...6).contains(level), bare.dropFirst(level).first == " " else { return nil }
        var text = bare.dropFirst(level).trimmingCharacters(in: .whitespaces)
        if let cut = text.range(of: #"\s+#+$"#, options: .regularExpression) { text.removeSubrange(cut) }
        return .heading(level: level, text: text)
    }

    /// item reads a list line: "-", "*" or "+", shown as "-", or a number with its dot or bracket.
    private static func item(_ bare: String) -> (String, String)? {
        guard let space = bare.firstIndex(of: " ") else { return nil }
        let mark = String(bare[..<space]), rest = bare[space...].trimmingCharacters(in: .whitespaces)
        if ["-", "*", "+"].contains(mark) { return ("-", rest) }
        guard let last = mark.last, last == "." || last == ")", (2...4).contains(mark.count), mark.dropLast().allSatisfy({ $0.isASCII && $0.isNumber }) else { return nil }
        return (mark, rest)
    }
}

/// MessageTable is a table in a reply: its header, its rows, each as long as
/// the header, and which columns are set to the right.
public struct MessageTable: Equatable, Sendable {
    public var header: [String]
    public var rows: [[String]]
    /// trailing says the column is written "---:", as numbers are.
    public var trailing: [Bool]

    /// read is the table that starts at line i, and the line after it: a line
    /// of cells with a line of dashes for each of them under it.
    static func read(_ lines: [String], from i: Int) -> (MessageTable, Int)? {
        guard i + 1 < lines.count, lines[i].contains("|"), lines[i + 1].contains("-"), lines[i + 1].contains("|") else { return nil }
        let header = cells(lines[i]), dashes = cells(lines[i + 1])
        guard header.count == dashes.count,
              dashes.allSatisfy({ $0.range(of: #"^:?-+:?$"#, options: .regularExpression) != nil }) else { return nil }
        var rows: [[String]] = []
        var next = i + 2
        while next < lines.count, lines[next].contains("|") {
            var row = cells(lines[next])
            if row.count > header.count {
                row = Array(row[..<(header.count - 1)]) + [row[(header.count - 1)...].joined(separator: " | ")]
            }
            rows.append(row + Array(repeating: "", count: header.count - row.count))
            next += 1
        }
        return (MessageTable(header: header, rows: rows, trailing: dashes.map { $0.hasSuffix(":") && !$0.hasPrefix(":") }), next)
    }

    /// cells splits a line at its pipes, but not at one inside `code` or written "\|".
    static func cells(_ line: String) -> [String] {
        var out: [String] = [], cell = "", inCode = false, escaped = false
        for c in line.trimmingCharacters(in: .whitespaces) {
            if escaped { cell += c == "|" ? "|" : "\\" + String(c); escaped = false; continue }
            if c == "\\" { escaped = true; continue }
            if c == "`" { inCode.toggle() }
            if c == "|" && !inCode { out.append(cell); cell = "" } else { cell.append(c) }
        }
        if escaped { cell += "\\" }
        out.append(cell)
        if out.first?.trimmingCharacters(in: .whitespaces).isEmpty == true { out.removeFirst() }
        if out.count > 1, out.last?.trimmingCharacters(in: .whitespaces).isEmpty == true { out.removeLast() }
        return out.map { $0.trimmingCharacters(in: .whitespaces) }
    }

    /// columnWidths is each column's width in characters, as seen (marks take
    /// no room, a wide character takes two), and at most `most`: a longer cell
    /// wraps inside its column.
    public func columnWidths(most: Int) -> [Int] {
        header.indices.map { c in
            ([header[c]] + rows.map { $0[c] }).map(MessageText.width).max().map { min(max($0, 1), most) } ?? 1
        }
    }
}

/// MessageText is the text inside a block.
public enum MessageText {
    /// inline reads the marks inside a line (bold, italic, code, links) and
    /// keeps its line breaks; text that cannot be read is given as it is.
    public static func inline(_ text: String) -> AttributedString {
        let how = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        return (try? AttributedString(markdown: text, options: how)) ?? AttributedString(text)
    }

    /// width is how many columns of a terminal the text takes, its longest line.
    static func width(_ text: String) -> Int {
        String(inline(text).characters).split(separator: "\n").map { $0.reduce(0) { $0 + (wide($1) ? 2 : 1) } }.max() ?? 0
    }

    private static func wide(_ c: Character) -> Bool {
        guard let v = c.unicodeScalars.first?.value else { return false }
        return (0x1100...0x115F).contains(v) || (0x2E80...0xA4CF).contains(v) || (0xAC00...0xD7A3).contains(v)
            || (0xF900...0xFAFF).contains(v) || (0xFE30...0xFE6F).contains(v) || (0xFF00...0xFF60).contains(v) || (0x1F300...0x1FAFF).contains(v)
    }
}

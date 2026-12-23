import InitechCore
import SwiftUI

/// BlocksView draws a message's text in the blocks it is written in: headings,
/// lists, tables, code and quotes, each in the pane's own type and colours. A
/// table and a code block keep their shape and scroll sideways when they are
/// wider than the screen; everything else wraps.
struct BlocksView: View {
    let text: String
    var color = Theme.text
    /// column is one character of a table's type, so columns line up at any text size.
    @ScaledMetric(relativeTo: .caption) private var column: CGFloat = 7.4
    /// widest is how many characters a table's cell takes before it wraps.
    private static let widest = 28

    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            ForEach(Array(MessageBlock.parse(text).enumerated()), id: \.offset) { _, block in draw(block) }
        }
        .textSelection(.enabled)
    }

    @ViewBuilder private func draw(_ block: MessageBlock) -> some View {
        switch block {
        case let .heading(level, text):
            Text(MessageText.inline(text)).font(Theme.mono(level <= 2 ? .callout : .subheadline, .bold)).foregroundStyle(Theme.bright)
                .padding(.top, 3).accessibilityAddTraits(.isHeader)
        case let .paragraph(text):
            words(text)
        case let .item(depth, marker, text):
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(marker).font(Theme.mono(.subheadline)).foregroundStyle(Theme.dim).fixedSize()
                words(text)
            }
            .padding(.leading, CGFloat(min(depth, 4)) * 16)
        case let .code(text):
            ScrollView(.horizontal) {
                Text(verbatim: text).font(Theme.mono(.footnote)).foregroundStyle(Theme.text).lineSpacing(2)
                    .fixedSize().padding(10)
            }
            .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.bar, in: RoundedRectangle(cornerRadius: 6))
        case let .quote(text):
            Text(MessageText.inline(text)).font(Theme.mono(.subheadline)).foregroundStyle(Theme.soft).lineSpacing(3)
                .padding(.leading, 12)
                .overlay(alignment: .leading) { Rectangle().fill(Theme.dim).frame(width: 2) }
        case let .table(table):
            draw(table)
        case .rule:
            Rectangle().fill(Theme.line).frame(height: 1).padding(.vertical, 3)
        }
    }

    private func words(_ text: String) -> some View {
        Text(MessageText.inline(text)).font(Theme.mono(.subheadline)).foregroundStyle(color).lineSpacing(3)
            .fixedSize(horizontal: false, vertical: true)
    }

    private func draw(_ table: MessageTable) -> some View {
        let widths = table.columnWidths(most: Self.widest)
        func row(_ cells: [String], _ weight: Font.Weight, _ tint: Color) -> some View {
            HStack(alignment: .top, spacing: 16) {
                ForEach(cells.indices, id: \.self) { c in
                    Text(MessageText.inline(cells[c])).font(Theme.mono(.caption, weight)).foregroundStyle(tint)
                        .multilineTextAlignment(table.trailing[c] ? .trailing : .leading)
                        .frame(width: CGFloat(widths[c]) * column + 1, alignment: table.trailing[c] ? .trailing : .leading)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(.vertical, 6)
        }
        return ScrollView(.horizontal) {
            VStack(alignment: .leading, spacing: 0) {
                row(table.header, .bold, Theme.bright)
                ForEach(table.rows.indices, id: \.self) { r in
                    Rectangle().fill(Theme.line).frame(height: 1)
                    row(table.rows[r], .regular, color)
                }
            }
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
    }
}

/// StillTrying says a screen's first read has no answer yet and is still
/// trying. It takes no room until the read has waited a while (ReachLine).
struct StillTrying: View {
    let since: Date?

    var body: some View {
        if let since {
            TimelineView(.periodic(from: since, by: 1)) { clock in
                if ReachLine.of(waited: clock.date.timeIntervalSince(since)) == .trying {
                    Text("cannot reach the mac yet. still trying…")
                        .font(Theme.mono(.footnote)).foregroundStyle(Theme.orange)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .accessibilityIdentifier("reach-line")
                }
            }
        }
    }
}

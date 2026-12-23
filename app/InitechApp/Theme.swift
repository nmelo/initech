import InitechCore
import SwiftUI

/// Theme is the app's look: a terminal's. Near-black, monospaced, one red for
/// what can be pressed, and a colour per pane state. Every screen takes its
/// colours and fonts from here, so the look changes in one place.
enum Theme {
    static let bg = Color(red: 0.027, green: 0.031, blue: 0.039)
    /// bar is the background of the bars at the screen's edges.
    static let bar = Color(red: 0.047, green: 0.055, blue: 0.071)
    static let line = Color(red: 0.106, green: 0.118, blue: 0.141)
    /// strip is the band of a pane's list strip, a shade bluer and lighter than the bars.
    static let strip = Color(red: 0.137, green: 0.157, blue: 0.204)
    static let bright = Color.white
    static let text = Color(red: 0.843, green: 0.855, blue: 0.878)
    /// soft is secondary text that must still be read; dim is the quietest.
    static let soft = Color(red: 0.604, green: 0.627, blue: 0.667)
    static let dim = Color(red: 0.424, green: 0.447, blue: 0.490)
    /// faint is the empty part of a meter.
    static let faint = Color(red: 0.149, green: 0.165, blue: 0.192)
    static let red = Color(red: 1.0, green: 0.353, blue: 0.302)
    static let green = Color(red: 0.188, green: 0.820, blue: 0.345)
    static let blue = Color(red: 0.290, green: 0.639, blue: 1.0)
    static let orange = Color(red: 1.0, green: 0.624, blue: 0.039)
    static let grey = Color(red: 0.627, green: 0.627, blue: 0.667)

    /// sidebarWidth is the list's width beside the pane on iPad: the system's
    /// 320 points and 15% more.
    static let sidebarWidth: CGFloat = 368

    /// headerHeight is the least height of a header at the top of the screen:
    /// the list's prompt line and the pane's two lines, which sit side by side
    /// on iPad and must end level.
    static let headerHeight: CGFloat = 56

    /// barHeight is the least height of a bar at the bottom of the screen: the
    /// list's keys and the pane's input line, which sit side by side on iPad and
    /// must end level.
    static let barHeight: CGFloat = 52

    /// largestInHeader and largestInBar are how far a header's line and the
    /// bottom bar grow with his text size: past them the words would not fit
    /// beside each other. What he reads grows as far as he set it.
    static let largestInHeader = DynamicTypeSize.xxxLarge
    static let largestInBar = DynamicTypeSize.xLarge

    /// mono is the app's typeface at a text style, so it follows the text size
    /// he set on the device.
    static func mono(_ style: Font.TextStyle, _ weight: Font.Weight = .regular) -> Font {
        .system(style, design: .monospaced).weight(weight)
    }
}

extension View {
    /// openMark shows that a row's pane is the one open beside the list.
    func openMark(_ open: Bool) -> some View {
        frame(maxWidth: .infinity, alignment: .leading)
            .background(open ? Theme.bar : Theme.bg)
            .overlay(alignment: .leading) { if open { Rectangle().fill(Theme.red).frame(width: 3) } }
    }
}

/// ContextBarView is a pane's context as ten blocks, lit up to its percentage
/// and orange once it runs high.
struct ContextBarView: View {
    let percent: Int
    /// done says the bar measures work finished, where more is better: it stays green.
    var done = false

    var body: some View {
        let meter = ContextMeter(percent: percent)
        HStack(spacing: 1.5) {
            ForEach(0..<ContextMeter.blocks, id: \.self) { i in
                Rectangle()
                    .fill(i < meter.filled ? (meter.high && !done ? Theme.orange : Theme.green) : Theme.faint)
                    .frame(width: 5, height: 10)
            }
        }
        .accessibilityHidden(true)
    }
}

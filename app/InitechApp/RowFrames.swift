import UIKit
import InitechCore
import SwiftUI

/// Trace writes what the conversation measures to the file a test names (throwaway).
@MainActor
enum Trace {
    static var lines: [String] = []
    static var pulls = 0
    static let start = Date()
    static var count = 0
    static func argument(_ name: String) -> String? {
        CommandLine.arguments.firstIndex(of: name).flatMap { $0 + 1 < CommandLine.arguments.count ? CommandLine.arguments[$0 + 1] : nil }
    }
    static let path = argument("-trace")
    private static var watching = false
    /// machine is the state of the Mac under the simulator: read only, names and counts, no arguments.
    static func machine() -> String {
        var load = [0.0, 0, 0]; getloadavg(&load, 3)
        var vm = vm_statistics64(), n = mach_msg_type_number_t(MemoryLayout<vm_statistics64>.size / MemoryLayout<integer_t>.size)
        let ok = withUnsafeMutablePointer(to: &vm) { p in p.withMemoryRebound(to: integer_t.self, capacity: Int(n)) { host_statistics64(mach_host_self(), HOST_VM_INFO64, $0, &n) } }
        let gb = { (pages: UInt32) in String(format: "%.1f", Double(pages) * Double(getpagesize()) / 1e9) }
        var mib = [CTL_KERN, KERN_PROC, KERN_PROC_ALL], size = 0
        sysctl(&mib, 3, nil, &size, nil, 0)
        var all = [kinfo_proc](repeating: kinfo_proc(), count: size / MemoryLayout<kinfo_proc>.stride + 50)
        size = all.count * MemoryLayout<kinfo_proc>.stride
        let got = sysctl(&mib, 3, &all, &size, nil, 0) == 0 ? size / MemoryLayout<kinfo_proc>.stride : 0
        var names: [String: Int] = [:]
        for var p in all.prefix(got) {
            let name = withUnsafePointer(to: &p.kp_proc.p_comm) { $0.withMemoryRebound(to: CChar.self, capacity: 17) { String(cString: $0) } }
            if ["eyboard", "kbd", "SpringBoard", "backboardd", "PosterBoard", "launchd_sim", "TextInput"].contains(where: name.contains) { names[name, default: 0] += 1 }
        }
        let i = ProcessInfo.processInfo
        return "\(i.operatingSystemVersionString) up \(Int(i.systemUptime / 3600)) h load \(load.map { String(format: "%.1f", $0) }.joined(separator: " ")) free \(ok == KERN_SUCCESS ? gb(vm.free_count) : "?") GB inactive \(gb(vm.inactive_count)) compressed \(gb(vm.compressor_page_count)) thermal \(i.thermalState.rawValue) processes \(got) \(names.sorted { $0.key < $1.key }.map { "\($0.key) \($0.value)" }.joined(separator: ", "))"
    }
    /// watch writes, once a second for 80 s, which layers still have an animation,
    /// and the processor time the app used in that second.
    static func watch() {
        guard let path, !watching else { return }
        watching = true
        func cpu() -> Double { var r = rusage(); getrusage(RUSAGE_SELF, &r); return Double(r.ru_utime.tv_sec + r.ru_stime.tv_sec) + Double(r.ru_utime.tv_usec + r.ru_stime.tv_usec) / 1e6 }
        Task { @MainActor in
            var out: [String] = ["machine " + machine()], used = cpu()
            for _ in 0..<80 {
                try? await Task.sleep(for: .seconds(1))
                var found: [String: Int] = [:]
                func look(_ l: CALayer, _ window: String) {
                    for k in l.animationKeys() ?? [] {
                        let a = l.animation(forKey: k), who = l.delegate.map { String(describing: type(of: $0)) } ?? String(describing: type(of: l))
                        found["\(window) / \(who.prefix(70)) / \(k) dur \(String(format: "%.2f", a?.duration ?? -1)) rep \(a?.repeatCount ?? -1) speed \(l.speed)", default: 0] += 1
                    }
                    l.sublayers?.forEach { look($0, window) }
                }
                for w in UIApplication.shared.connectedScenes.compactMap({ $0 as? UIWindowScene }).flatMap(\.windows) { look(w.layer, String(describing: type(of: w))) }
                let now = cpu()
                out.append("\(Int(Date().timeIntervalSince(start) * 1000)) cpu \(String(format: "%.2f", now - used)) measures \(count) pulls \(pulls) animations \(found.isEmpty ? "none" : found.map { "\($0.value)x \($0.key)" }.sorted().joined(separator: " ; "))")
                used = now
                if out.count % 20 == 0 { out.append("machine " + machine()) }
                try? out.joined(separator: "\n").write(toFile: path + ".anim", atomically: true, encoding: .utf8)
            }
        }
    }
    static func add(_ s: String) {
        guard let path else { return }
        // The first 400 and then every hundredth, so that a circle neither hides nor drowns the app.
        count += 1
        guard count < 400 || count % 100 == 0 else { return }
        lines.append("\(Int(Date().timeIntervalSince(start) * 1000)) n\(count) pulls \(pulls) \(s)")
        try? lines.joined(separator: "\n").write(toFile: path, atomically: true, encoding: .utf8)
    }
}

/// RowFrames is where the conversation's rows stand on screen, the screen's
/// room, and what is held while the pane gets another width. It is measured on
/// every scroll and draws nothing.
@MainActor
final class RowFrames {
    var of: [String: CGRect] = [:]
    /// height is how tall the row he reads in is.
    var height: CGFloat = 0
    private(set) var room: CGFloat = 0
    /// width is the pane's, the one source for it: two that differ by a point
    /// would never come to rest.
    private(set) var width: CGFloat = 0
    /// holding is the time from a new width until the text stands in it: what
    /// moves then is not his reading. was is where he read, nil at the end.
    private(set) var holding = false
    private(set) var was: (place: Reading, height: CGFloat)?
    var settle: Task<Void, Never>?

    /// stays is where he reads as entries are about to go from the conversation.
    var stays: Reading?
    /// gone is true from the moment entries go until the content got shorter by it.
    var gone = false

    /// rearranged is the place to put him back to, when rows went or came above
    /// what he reads; nil when nothing above it changed, or it is gone itself.
    func rearranged(from before: [String], to ids: [String]) -> Reading? {
        defer { stays = nil }
        guard let stays, let was = before.firstIndex(of: stays.id), let now = ids.firstIndex(of: stays.id),
              before[..<was] != ids[..<now] else { return nil }
        return stays
    }

    /// screen takes the room; true when what moved says something of where he is.
    func screen(room: CGFloat) -> Bool {
        if room > 0 { self.room = room } // also while he is held: he is put back by the screen's height now
        return !holding
    }

    /// takes is true for a new width under which he is to be held. The first is no change.
    func takes(width: CGFloat, holds: Bool, reading: Reading?) -> Bool {
        guard width > 0, width != self.width else { return false }
        let first = self.width == 0
        self.width = width
        guard !first, holds else { return false }
        if !holding { (holding, was) = (true, reading.map { ($0, height) }) }
        return true
    }

    func rests() { (holding, was) = (false, nil) }
}

import Foundation

/// PinEdit is one change to his pinned list. It is applied to the list the Mac
/// holds at that moment, never to the one this device last read: the whole
/// list is what gets stored, so a list built from an old one, or from none,
/// would erase the pins made since on another device.
public enum PinEdit: Sendable {
    case pin(rig: String, pane: String)
    case unpin(rig: String, pane: String)
    case rename(rig: String, pane: String, name: String)
    /// order is the pins as he has just put them. A pin the Mac has and this
    /// list does not goes to the end; one the Mac no longer has stays gone.
    case order([Pin])

    /// changes says the edit makes another list of this one. One that does not
    /// is done already, here or on another device, and is not stored again.
    public func changes(_ onTheMac: [Pin]) -> Bool {
        func said(_ pins: [Pin]) -> [[String]] { pins.sorted { $0.order < $1.order }.map { [$0.rig, $0.pane, $0.name] } }
        return said(applied(to: onTheMac)) != said(onTheMac)
    }

    /// applied is the new list, numbered from 0 in its order.
    public func applied(to onTheMac: [Pin]) -> [Pin] {
        var pins = onTheMac.sorted { $0.order < $1.order }
        func at(_ rig: String, _ pane: String) -> Int? { pins.firstIndex { $0.rig == rig && $0.pane == pane } }
        switch self {
        case let .pin(rig, pane):
            if at(rig, pane) == nil { pins.append(Pin(rig: rig, pane: pane, name: pane, order: 0)) }
        case let .unpin(rig, pane):
            if let i = at(rig, pane) { pins.remove(at: i) }
        case let .rename(rig, pane, name):
            if let i = at(rig, pane) { pins[i].name = name }
        case let .order(shown):
            let placed = shown.compactMap { p in at(p.rig, p.pane).map { pins[$0] } }
            pins = placed + pins.filter { p in !placed.contains { $0.rig == p.rig && $0.pane == p.pane } }
        }
        return pins.enumerated().map { i, p in
            var p = p
            p.order = i
            return p
        }
    }
}

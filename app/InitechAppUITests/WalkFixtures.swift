import Foundation

/// WalkFixtures is the made-up world the walk's pictures are drawn from: rigs,
/// panes, people and work that exist nowhere. The repo and the job's artifacts
/// are public, so nothing here is copied from a running rig.
enum WalkFixtures {
    static let longPane = "integration-and-release-engineer-two"
    static let longRig = "warehouse-robotics-control-plane"

    static func agent(_ role: String, _ state: String, alive: Bool = true, bead: String? = nil, context: Int? = 40,
                      banner: String = "none", screen: [String]? = nil, strip: [String]? = nil) -> AgentStatus {
        var a = AgentStatus(role: role, state: state, alive: alive, beads: bead.map { [$0] }, contextPercent: context, banner: banner, screen: screen)
        a.strip = strip
        // Four engines among the panes that are pictured; every other pane is of an initech that names none.
        let runs: [String: (String, String?)] = ["super": ("claude", "claude-opus-5-6"), "eng2": ("codex", "gpt-6.3-astra"), "arch": ("grok", "grok-4.5"),
                                                 "qa1": ("agy", nil), longPane: ("claude", "claude-fable-5-2-20261101[1m]")]
        if let (engine, model) = runs[role] { (a.engine, a.account) = (engine, .init(model: model)) }
        return a
    }

    static let dialog = ["Bash command", "", "  make release VERSION=2.4.0 && scripts/publish.sh --channel stable --notes notes/2.4.0.md",
                         "  Publish the release", "", "This command requires approval", "", "Do you want to proceed?",
                         "❯ 1. Yes", "  2. Yes, and don't ask again for make release commands in /work/rig-a", "  3. No, and tell Claude what to do differently (esc)"]
    static let longStrip = ["#1 Release 2.4.0 tonight? Two fixes, both tested. Recommended: yes.",
                            "#2 The label printer in bay four needs its cover closed by hand before the night run can start. Recommended: do it on the way out.",
                            "#3 Renew the signing certificate? It runs out in nine days. Recommended: yes.",
                            "#4 Keep the old pairing link working for one more week? Recommended: no.",
                            "#5 Move the nightly run to 02:00? Recommended: yes.",
                            "#6 Archive the three finished surveys? Recommended: yes."]

    /// status is eight rigs with panes in every state.
    static var status: StatusReply {
        func rig(_ name: String, _ agents: [AgentStatus]) -> RigStatus { RigStatus(rig: name, root: "/work/\(name)", readAt: nil, agents: agents) }
        let crew = (1...9).map { agent("eng\($0)", $0 % 3 == 0 ? "running" : "idle", bead: "rgc-\($0)a", context: $0 * 10) }
        return StatusReply(rigs: [
            rig("rig-a", [agent("super", "running", bead: "rga-r0q", context: 65),
                          agent("eng1", "idle", bead: "rga-7f2", context: 31),
                          agent("eng2", "waiting", bead: "rga-k11.4", context: 88, banner: "dialog", screen: dialog, strip: longStrip),
                          agent("eng3", "background", context: 12),
                          agent("qa1", "pending", context: 8, screen: ["✻ Cooked for 2s", String(repeating: "─", count: 60), "❯ looks good, landing it now", String(repeating: "─", count: 60), "  ⎇ main │ Account │ 12%"]),
                          agent("qa2", "stopped", alive: false, context: nil)]),
            rig("rig-b", [agent("super", "idle", context: 72), agent("arch", "idle", context: 44)]),
            rig("rig-c", crew),
            rig("rig-d", []),
            rig("rig-e", [agent("super", "suspended", context: 20)]),
            rig(longRig, [agent(longPane, "running", bead: "wrc-0a1b.12.3", context: 97), agent("super", "idle", context: 3)]),
        ])
    }

    static let pins = [Pin(rig: "rig-a", pane: "super", name: "Rig A", order: 0),
                       Pin(rig: "rig-a", pane: "eng2", name: "the release", order: 1),
                       Pin(rig: longRig, pane: longPane, name: "Integration and release engineer number two", order: 2),
                       Pin(rig: "rig-b", pane: "arch", name: "drawings", order: 3),
                       Pin(rig: "rig-a", pane: "qa1", name: "qa1", order: 4),
                       Pin(rig: "rig-z", pane: "super", name: "the old workshop", order: 5)]

    static func message(_ id: String, _ kind: Message.Kind, _ text: String, from: String? = nil, footer: [String]? = nil, tool: Message.Tool? = nil) -> Message {
        Message(id: id, at: nil, kind: kind, text: text, footer: footer, tool: tool, from: from)
    }

    /// shapes is a conversation with every shape a reply is written in.
    static let shapes: [Message] = [
        message("s1", .nelson, "how did the survey go, and what is left?"),
        message("s2", .tool, "", tool: .init(name: "Read", summary: "notes/survey.md", detail: "42 lines")),
        message("s3", .tool, "", tool: .init(name: "Bash", summary: "make survey", detail: "ok  survey  2.114s")),
        message("s4", .agent, """
        ## The survey is done

        All **three** bays are measured; the numbers are in `notes/survey.md`.

        ### What I found

        - Bay one is fine as it is.
        - Bay two is 4 mm short on the left side, which matters only if the long rack goes there and nowhere else.
          - The rack can be cut.
          - Or it goes in bay three.
        - Bay three has room for both.

        | Bay | Width | Fits the long rack | Notes |
        |---|---:|:---:|---|
        | one | 2,410 mm | yes | nothing to do |
        | two | 2,396 mm | no | short by 4 mm on the left side, cut the rack or move it |
        | three | 2,880 mm | yes | room for both racks |

        1. Cut the rack, or move it.
        2. Order the brackets.

        ```sh
        make survey BAY=two && scripts/report.sh --format table --out notes/bay-two-measured-again.md
        echo "done"
        ```

        > The brackets take four days to arrive.

        ---

        Say **cut** or **move** and I start.
        """, footer: ["▶ #1 Cut the rack or move it? Recommended: **move**."]),
        message("s5", .message, "**Bay two** is measured again: 2,396 mm.\n\n- same as before\n- `make survey` is green", from: "eng1"),
        message("s6", .message, "The brackets are ordered. Nothing for you to do.", from: "super of rig-b"),
        message("s7", .agent, "Noted, both of them. Nothing else changed."),
    ]

    /// long is count short replies, each naming its place.
    static func long(_ count: Int) -> [Message] {
        (1...count).map { message("m\($0)", .agent, "entry \($0): the shelf was checked and put back where it was") }
    }

    /// tall is a conversation whose newest reply is several screens high.
    static var tall: [Message] {
        [message("t1", .nelson, "list every shelf"),
         message("t2", .agent, (1...160).map { "Shelf \($0) is in place and carries its label." }.joined(separator: "\n"))]
    }

    static let blockers = """
    [{"rig":"rig-a","waiting":[{"pane":"super","text":"Release 2.4.0 tonight?","recommendation":"yes: two fixes, both tested"},\
    {"pane":"","text":"Pick the colour of the bay doors","recommendation":"","bead":"rga-d00r"},\
    {"pane":"eng2","text":"Keep the old pairing link working for one more week, or let it go on Friday when the new one has been out for a month and nobody uses the old one?","recommendation":""}],\
    "stuck":[{"pane":"eng2","reason":"permission prompt open"},{"pane":"qa1","reason":"text left unsent in the input box"}],"quiet":false},\
    {"rig":"rig-b","waiting":[],"stuck":[],"quiet":true},{"rig":"rig-c","waiting":[],"stuck":[{"pane":"eng4","reason":"rgc-4a quiet 1h40m, its owner idle"}],"quiet":false},\
    {"rig":"rig-d","waiting":[],"stuck":[],"quiet":true},{"rig":"rig-e","waiting":[],"stuck":[],"quiet":true},\
    {"rig":"\(longRig)","waiting":[{"pane":"\(longPane)","text":"Order the second controller?","recommendation":"yes"}],"stuck":[],"quiet":false}]
    """
    static let blockersQuiet = """
    [{"rig":"rig-a","waiting":[],"stuck":[],"quiet":true},{"rig":"rig-b","waiting":[],"stuck":[],"quiet":true}]
    """

    /// progress is about ninety efforts over five rigs, most of one piece of
    /// work, as the service sends them: stages, waits, flags and long titles mixed.
    static var progress: String {
        let titles = ["Labels: the printer keeps its place after a jam", "Doors: a door left open is said once, not every minute",
                      "Survey: a bay measured twice shows both numbers and the day each was taken, so nobody measures it a third time",
                      "Racks: the long rack fits bay three", "Night run: it starts by itself", "Report: totals add up when a bay is empty"]
        let stages = ["in_progress", "waiting", "in_qa", "qa_passed", "open", "blocked", "ready_for_qa", "waiting_for_release"]
        var out: [String] = []
        for (r, n) in [("rig-a", 14), ("rig-b", 9), ("rig-c", 41), ("rig-e", 6), (longRig, 19)] {
            let tag = ["rig-a": "rga", "rig-b": "rgb", "rig-c": "rgc", "rig-e": "rge"][r] ?? "wrc"
            for i in 0..<n {
                let id = "\(tag)-\(String(1000 + i * 37, radix: 36))", stage = stages[(i * 5 + n) % stages.count]
                let owner = i % 6 == 5 ? "-" : "eng\(i % 9 + 1)"
                let quiet = i % 11 == 3 ? #"[{"id":"\#(id)","owner":"\#(owner)","wait":"2h"}]"# : "null"
                let waiting = stage == "waiting" && i % 2 == 0 ? #"[{"id":"\#(id)","owner":"\#(owner)","wait":"the brackets, which arrive on Thursday with the second van"}]"# : "null"
                let stuck = i % 17 == 4 ? #"["\#(id)"]"# : "null"
                out.append(#"{"rig":"\#(r)","prefix":"\#(id)","hours":6,"beads":[{"id":"\#(id)","stage":"\#(stage)","owner":"\#(owner)","ac":"-","ac_proven":\#(i % 3 == 0 ? "1" : "null"),"ac_items":\#(i % 3 == 0 ? "4" : "null"),"commits":\#(i % 4),"title":"\#(titles[i % titles.count])"}],"closed":0,"total":1,"worked_by_engineers":0,"writing_review_only":0,"closed_recent":\#(i % 7 == 2 ? #"[{"id":"\#(id).1","title":"\#(titles[(i + 2) % titles.count])"}]"# : "null"),"critical_path":null,"engineers":null,"quiet":\#(quiet),"stuck_after":"20m","stuck_ids":\#(stuck),"waiting":\#(waiting)}"#)
            }
        }
        out.append(#"{"rig":"rig-a","prefix":"rga-w4lk.","hours":6,"beads":[{"id":"rga-w4lk.2","stage":"in_progress","owner":"eng1","ac":"2/6","ac_proven":2,"ac_items":6,"commits":3,"title":"Walk step two: every bay is pictured"},{"id":"rga-w4lk.5","stage":"in_qa","owner":"qa1","ac":"-","ac_proven":null,"ac_items":null,"commits":1,"title":"Walk step five: the pictures are read"}],"closed":4,"total":11,"worked_by_engineers":3,"writing_review_only":1,"closed_recent":[{"id":"rga-w4lk.1","title":"Walk step one: the list of bays"}],"critical_path":[{"id":"rga-w4lk.2","waiting":4,"stage":"in_progress","title":"Walk step two"}],"engineers":["eng1","eng2","qa1"],"quiet":null,"stuck_after":"20m","stuck_ids":null,"waiting":null}"#)
        return "[" + out.joined(separator: ",") + "]"
    }
}

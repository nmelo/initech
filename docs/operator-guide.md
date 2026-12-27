# Operator Guide

You know Claude Code. You've never used initech. This guide gets you from zero to running a productive multi-agent session.

The README covers installation, configuration, command reference, and architecture. This guide covers the workflow: how to think about running a team of agents, what to do when things go wrong, and the patterns that make sessions productive.

## Your First Session

### Before You Launch

If you haven't set up a project yet: `mkdir myproject && cd myproject && initech init`. The init wizard walks you through project name, repo URL, and an interactive role selector. Start with the Standard preset (super, pm, eng1, eng2, qa1, qa2, shipper). You can add or remove agents later.

Re-running `initech init` in an existing project is safe for your files: it never deletes a role's existing `src/` directory. If a clone fails where `src/` already exists but is not a git checkout, init reports the failure, says the directory was left untouched, and leaves it as it is.

### The Files Your Agents Read

`initech init` writes one root `CLAUDE.md` at the project root and one `CLAUDE.md` per agent in its directory. Every agent reads both.

- **The root `CLAUDE.md` is the shared rulebook.** It holds what applies to every agent: the project documents, the roles, how work moves through beads, escalation, which changes are sensitive, the docs line every commit carries, evidence, QA pairs, who files and who closes beads, messaging, budget, the shared-machine rules and the learning protocol. A rule that applies to everyone is written here once.
- **`fleet/` and `skills/` hold what the rules point at.** `fleet/lessons.md` holds the incident behind each rule, `fleet/reference.md` the commands, and `skills/` one skill per repeated procedure, kept by super. `initech init` creates them once and never overwrites them, even with `--force`.
- **An agent's own `CLAUDE.md` carries only what that role does differently:** its identity, failure modes, decision authority and workflow. It opens by pointing at the root.

Each agent's `CLAUDE.md` starts with a two-line generated header naming the template it came from and a hash of its contents. `initech add-agent <role> --regen` rewrites that agent's `CLAUDE.md` from the current template, for example after upgrading initech. It refuses a file you edited after it was generated, or one with no header, and says why; add `--force` to overwrite it anyway.

Nothing changes in an existing project on its own. Its files change only when you rerun `initech init --force` (which rewrites the root and every agent's `CLAUDE.md`) or `initech add-agent <role> --regen`. Your `docs/`, `AGENTS.md` and `.gitignore` are never rewritten: init creates them when they are missing, with or without `--force`, and otherwise leaves them as they are.

### What Happens on Launch

Run `initech` (no subcommand) from your project root. The TUI starts agents in batches and leaves suspended agents parked. Each agent gets its own PTY with the command and flags from your `initech.yaml`.

If you move a Claude session to the background, it can keep running through `initech down`. Claude's `--continue` skips sessions still running there, so the pane can open empty. Initech leaves Claude's background service alone by design and cannot tell which sessions are running there.

When the rig starts at least one Claude Code pane with `--continue`, Initech sends the local `super` one message through the usual send path. If `super` is set to stay parked at startup, Initech records the note once in `.initech/initech.log` and leaves `super` parked.

> [from initech] note: a Claude pane whose session was moved to the background starts empty; its work stays in that background session

`initech start <role> [role...]` prints the same note without the sender prefix once on stderr before its first request. It does so only when the local project matches the socket and at least one requested role is configured for Claude Code with `--continue`. In both cases the note describes a risk based on the command and leaves the exit code unchanged.

Each agent pane gets `INITECH_AGENT` and `BEADS_ACTOR` set to its role, and `INITECH_SOCKET` pointing at this session, so `bd` records the agent as the actor of every bead change. The role wins over a `BEADS_ACTOR` already set in the shell that launched initech; that shell's own environment is never changed. `initech` commands find their session by `INITECH_SOCKET` and act as the agent `INITECH_AGENT` names; run where neither is set, they act as outside any pane. A Codex agent starts with `--no-daemon` and those three values as Codex's own `-c shell_environment_policy.set.<name>=<value>` options, placed right after the `codex` executable in its command (a role's own arguments keep their order, and the guard is added once). Without them, Codex runs commands in an app-server daemon that outlives the pane that started it and carries that pane's environment, so another rig's agent could send as it. Only those three values go on the command line. Before the pane starts, initech runs that Codex with the guard and `--version`; a Codex that refuses it, or a command with no `codex` executable, does not start, and the pane's start fails with one line naming the agent and Codex's own error.

On a project's first launch, a welcome box lists the main shortcuts for 10 seconds, after the consent question if that is due. The key or paste that dismisses it still counts: a letter or a paste reaches the focused pane and a shortcut does its action. Escape only dismisses it.

You'll see a grid of panes. Each pane is a live Claude Code session. The rig panel across the top shows who is awake, what each has in hand, and whether anything needs you (Alt+s pins and unpins it). Within 10-30 seconds, agents initialize and their prompts appear.

### Your First Five Minutes

1. **Find the super pane.** Click it or use Alt+Left/Right to navigate. Super is your coordinator. Every other agent communicates through super.

2. **Tell super what to do.** Type naturally in super's pane. "We're building a REST API for user management. Start with the PRD." Super will dispatch work to PM, who will produce a PRD, which you review, and the cycle begins.

3. **Watch the overlay.** Green dots mean an agent is actively processing. Gray dots mean idle. Yellow dots (idle with work waiting) mean something needs your attention. Toasts appear in the bottom-right when agents complete beads, stall, or hit errors.

4. **Don't micromanage.** Let super coordinate. Your job is to set direction, make decisions when asked, and approve results. Super handles dispatch, monitoring, and QA routing.

## What a Trained Fleet Sets

`initech init` ends a new `initech.yaml` with commented-out examples of the settings experienced fleets add by hand. None of them takes effect until you remove the `#`. `initech init --force` on an existing project adds only the examples the file does not already have, live or commented, and changes no line you wrote; a plain `initech init` on an existing project adds nothing. One exception to both: if the file has no `attention.hooks` answer yet, init asks the consent question and adds that one key.

When initech changes `initech.yaml` (the hooks answer, `initech add-agent`, `initech delete-agent`), it re-reads the file and changes only the lines of the keys it means to change. Your comments, blank lines, key order and keys initech does not know stay exactly as they are; a new key goes at the end of its section. Removing a role takes only its own lines and each `leads` entry that names it as agent or lead. A list written on one line (`roles: [a, b]`) is rewritten as one item per line when it changes, and a comment on that line goes with it. If the file does not parse, or a change cannot be made safely (for example a value that comes from a YAML merge key), initech leaves the file untouched and names the key and line to change by hand. Two initech commands writing the file at once both land.

| Key | What it does | Set it when |
|-----|--------------|-------------|
| `attention.hooks` | Installs the notification hook that tells initech an agent is waiting on you. Written by the consent question (`true` for yes, `false` for no): at init, or for a project without an answer, on screen the first time window 1 starts, where any key other than `y` or `n` asks again next start. A `--window` viewer never asks. Once answered it is never asked again. | You answered the init question; change it by hand to switch. |
| `claude_command` | Replaces the `claude` command for every agent, e.g. `[env, SOME_VAR=1, claude]` to set an environment variable. | Every agent needs the same wrapper or environment. |
| `claude_args` | Flags for every Claude agent, e.g. `[--continue, --dangerously-skip-permissions]` to resume the last eligible session and skip permission prompts. | Agents should pick up where they left off and work unattended. |
| `resource.auto_suspend`, `resource.pressure_threshold` | Parks idle agents when memory use passes the threshold (a percentage). Off when absent. | The machine runs more agents than its memory comfortably holds. |
| `resource.idle_suspend` | Puts an agent to sleep once it has been idle this long, e.g. `30m`; at least `10m`. Off when absent, and independent of `auto_suspend`. See [Sleep by idleness](#sleep-by-idleness). | Idle agents hold memory and places under the machine ceiling. |
| `running_pane_tint` | Background tint behind panes that are working. The default is `#1e2022`, the dark grey the trained fleets use; a rig that sets its own color keeps it, and `none` turns it off. | The default tint is too faint on your display. |
| `typing_hold_quiet_s`, `typing_hold_max_s` | How long a message to a pane you are typing in waits for you to pause, and the longest it waits. See [Typing hold](#typing-hold). | The default 4 s pause or 30 s cap does not fit how you type. |
| `role_overrides.<role>.claude_args` | Flags for one role. They REPLACE `claude_args` for that role, so repeat the shared flags, then add e.g. `--model <model>` or `--settings <path>` for a per-agent settings file. | One role needs a different model or its own settings. |
| `beads.stuck_after` | How long a bead may sit before it reads stuck, as a duration such as `20m`. One hour when absent; a value that is not a duration above zero fails the load. The pane header, the overlay, `initech progress` and the app all count by it, and so do the rig panel's stale alarm and the rig numbers' no-move count, which take twenty minutes when the key is absent; `initech progress --stuck-after <duration>` asks for another value for one run. | The rig's beads move faster or slower than one an hour. |
| `leads` | Map agents to their direct lead at the top level of `initech.yaml`, for example `leads: {eng1: lead1, eng2: lead1}`. Use two different names from the local `roles` list. An unknown name, a remote address or a self-assignment blocks startup and daemon reload. Remove the entry named in the error or correct it. Changes to idle alert routing and [watch list access](#initech-watch) take effect the next time you start the rig. For idle alerts, initech looks up the owner once. It sends the alert to super if the owner has no entry. | A lead receives idle alerts and can list each team member's watches. |
| `beads.idle_after` | How long the owner's pane of an `in_progress` bead may sit idle before the bead reads idle-owner, as a duration such as `30m`. Twenty minutes when absent; a value that is not a duration above zero fails the load. The pane header, the overlay, `initech progress` (whose JSON the app service carries) and the idle alert all use this threshold. | The rig's agents think longer or shorter than twenty minutes between steps. |
| `product_repo` | A top-level path to a local clone of the rig's product repo, absolute or relative to the rig root: the rig numbers then read that clone's `origin/main` after a fetch bounded at 10 seconds, and the push runs of the GitHub repo its `origin` names, instead of the first repo's. A path that is not a git clone warns once at load and the repo numbers print `?`; under `numbers:` it fails the load with `"product_repo" is not a number's _min or _max`. | The rig's first repo is not its product. |
| `numbers` | Thresholds for the rig's numbers, such as `gate_red_max: 1` or `idle_engineers_min: 2`; each crossing sends super one line. None when absent; an unknown key or a value below zero fails the load naming the key. See [Rig numbers](#rig-numbers). | You want super told when a number leaves its range. |
| `telemetry` | `false` turns off the daily anonymous usage ping. On when absent. See [Usage data](#usage-data). | You do not want initech to send it. |
| `ceiling` | Not a rig key. The machine ceiling is the whole Mac's and lives in its own file; a `ceiling:` key in `initech.yaml` fails the load and names that file. See [The machine ceiling](#the-machine-ceiling). | Never: no rig can set or raise it. |
| `watches.max_waiting_per_owner` | Each agent in each rig can hold 20 waiting watches by default. | To change the limit for every rig, set a positive whole number in the [second document of `machine.yaml`](#the-machine-ceiling). |

## The Dispatch Cycle

This is the core loop that drives all work in initech.

### The Full Cycle

```
You decide what to build
  -> PM grooms it into bead(s) with acceptance criteria
    -> Super dispatches to an engineer
      -> Engineer comments PLAN, implements, writes tests, comments DONE
        -> Engineer hands it straight to its QA pair when the root says QA tests it (a sensitive change, a new user flow, a P1 fix)
          -> QA verifies, sends PASS or FAIL to the engineer and super
            -> Super closes the bead on evidence it checked itself (or it bounces back for rework)
```

Every step has a handoff. Messages between agents flow through `initech send`. Every transition is tracked in beads (`bd`). Nothing is invisible.

Agents on the same bead talk to each other directly and post everything on the bead; super reads the bead and steps in when a ready bead sits unclaimed. The root `CLAUDE.md` holds a **QA pairs** table that `initech init` generates from the roles list: engineers are split into blocks, one per QA, with any extra engineers going to the first QAs. If your pair is busy, the first free QA takes the work. With no QA role, the table says the engineer's DONE evidence is the gate and super closes on it after checking it; super never grades. Edit the table to change pairs. `initech add-agent` of an eng or qa role re-renders the table and says so, unless you edited it, in which case it leaves the table alone and tells you to add the new agent's pair yourself.

### Dispatching with assign

`initech assign <agent> <bead>... [-m "..."]` claims the beads in bd, shows them on the agent's ribbon and sends the agent one message. It looks at each bead first:

- **Already with that agent** (assigned to it, in the status a dispatch would write: in progress, or in QA for a QA agent): a fold-in. bd is left as it is, the message is delivered, and the ribbon gains the bead if it lacks it while keeping the beads it already shows.
- **In progress or in QA with another agent**: refused with one line naming who has it. `--move` reassigns it: the bead leaves the other agent's ribbon, and that agent is told in one line who moved it and to whom.
- **Closed**: refused; follow-on work gets its own bead.
- **Anything else**: dispatched, replacing the agent's ribbon with the beads of the call.

`initech deliver` fails the same way when its hand-off report does not reach the `--to` agent: the bead moves, but the command exits non-zero and prints the `initech send` line to tell the agent by hand (see Pane Ribbons for the summary line). With `--to`, it always reports to that agent or fails this way, on every step, and a `--to` that names no agent is refused before bd is touched. Without `--to`, the report goes to `super` and only when the acting agent changes: a hand-off, a verdict, a failure or the final close; `--report` forces one on any other step.

An agent that is stopped or whose process has exited gets nothing: no bead is claimed, and assign exits non-zero with the same reason `initech send` gives and the command that brings the agent back.

Several beads in one call each get their own rule; a refused bead is listed as failed, and the command fails only when every bead does. The event log records each dispatch, saying "fold-in" or "moved from" where it applies. Against an initech that does not report ribbons, a fold-in leaves the ribbon as it was and a move leaves the previous holder's ribbon alone, each with a warning; the message is still delivered.

**A reminder before new work on a full context.** With `dispatch_context_warn_percent` set (see Configuration), `initech assign` and `initech bead <bead> --agent <agent>` check the target's context, the number `initech status --json` gives as `context_percent`, before the dispatch. When it is at or above the setting and a bead is new to the agent (not on its ribbon, and for assign not a fold-in that bd already holds for it), the agent that ran the command gets one line from initech, through the send path like any message:

`[from initech] eng1 is at 85% context; clear it (initech clear eng1) or restart it (initech restart eng1) before new work`

Run outside a pane, the line goes to stderr. It is advice only: the dispatch happens as asked, and its output and exit code are unchanged; a line that cannot be delivered is one stderr line. No line comes when the setting is off, when the context is not reported (for example, a generic command without a context reader), or when an agent sets its own bead with `initech bead`.

**Work with no bead.** `initech assign <agent> -m "..."` with no bead id dispatches a small job that has no ticket, so it is still visible. Nothing is written to bd. The message is delivered exactly as `initech send` delivers it, the -m text as given. Once it is accepted, the agent's ribbon shows `no bead` and the message's first words (cut at 80 characters, like a bead title), `initech status` shows the same words in the Bead column ahead of any bead bd still has assigned to that agent, and the event log records the dispatch with no bead id. The marker is shown in every window, wakes with a suspended agent, and ends the way a bead pointer does: the next bead registered for the agent (`initech assign` or `initech bead`) replaces it, and `initech bead --clear` removes it; it does not survive a TUI restart. `initech assign <agent>` with neither a bead nor -m is a usage error. An initech too old to know work with no bead leaves the ribbon as it was and assign warns; the message is still delivered.

### What the Operator Does at Each Step

**Setting direction.** Tell super what you want. Be specific about the problem, not the solution. "Users can't paste images into agent panes" is better than "add EventPaste handling to tui.go". Let PM and arch figure out the how.

**Reviewing.** When PM produces a PRD or spec, read it. When an engineer proposes a design, review it. Your approval unblocks implementation. Delays here stall the whole pipeline.

**Deciding.** Super will present decisions as structured options: "Option A does X, option B does Y, I recommend A because Z." Pick one and move on. If you need more info, ask. Don't let decisions sit.

**New beads.** Every bead exists because you said yes: pm drafts the proposal, super asks you one question, pm files on your yes. Super closes beads once the engineer and QA are done and the change is merged, after checking the evidence itself.

### Sensitive Changes

One question sets how much review a change gets: is it sensitive? The root `CLAUDE.md` defines it (money; sign-in, access or credentials; a database or stored-data migration; a data format between components) and has one line you edit to add your project's own areas. A sensitive change gets a ruling before code, a short-lived `review/<bead-id>` branch, a mutation table, and QA's verdict (and sec's, when you have a sec agent) on its branch head before it merges. Everything else goes straight to main; QA tests it on main only when it is a new user flow or a P1 fix. An engineer who finds the spec silent or the bead bigger than written says so in one line before the PLAN, and the bead stops until someone answers.

The root and every agent's `CLAUDE.md` name only the roles your fleet has: without a `sec` agent, pm rules on a sensitive change alone; without an `arch` agent, a `bigger:` line goes to super. In the root, each sentence that depends on the roles sits alone between two `<!-- initech:roles <name> ... -->` markers. Hiring or firing an agent (`initech add-agent`, `initech delete-agent`) rewrites the text between those markers and nothing else, so your own edits to the root stay, including the time box and review rules. A root missing a block keeps it missing and the command says so. An agent's own `CLAUDE.md` is rendered for the roles the fleet had at the time; after hiring `sec` or `arch`, `initech add-agent <role> --regen` brings another agent's file up to date.

### Evidence Tiers

PM sets an evidence tier on each bead when grooming it. It decides how much of the engineer's evidence QA re-runs:

- **FULL** (the default): QA reproduces the engineer's red-then-green test run, checks the change runs from the real entry point, and runs it by hand.
- **LIGHT**: QA checks the runs and artifacts the engineer cited instead of re-running them. A bead that touches security, a public artifact or data leaving the system is never LIGHT.
- **NONE**: every criterion is a readback of deployed state or a CI run; super opens the cited runs and closes the bead.

## Reading the TUI

Keys always go to the highlighted pane, in every layout: whatever you type, paste or press Enter on lands in the pane drawn as focused, never in one you cannot see. A grid smaller than the fleet shows the first panes, and the focus moves to one of them; Option+arrows step through the panes on screen. When live mode moves the focused agent off screen, the focus moves to a pane that is drawn. Scrolling over a pane focuses it and highlights it at once.

When fewer than ten content rows remain after the list strip, the tile shows the bottom of a 40-row terminal at the tile’s width. Scrolling and text selection follow those visible rows. An agent with no tile runs at 80 columns by 40 rows, including when a message wakes it. Showing it again restores its tile width. Sends and `initech peek` read the full terminal in either case.

`initech add <name>` reports a short tile in one line, for example `Added eng12: a 1-row tile; its terminal is 40 rows.` If the layout has no visible slot for the new seat, the line says `no visible tile` and gives its terminal height.

### Agents grid

Press Alt+a to open the grid and type a name or the first digits of a pane number. The picker ignores case and dims agents that don’t match. Exact matches come first, followed by prefixes, matches elsewhere in a name, and names with one wrong, missing or extra letter. For example, `cadex` finds `codex` and `clodops` finds `cloudops`. For an agent on another machine, you can type its name with or without the host prefix. Single-letter searches and digits match literally.

Press Enter to select the best match in the list. The arrow keys step through matches in that order. Enter and the arrows break ties in grid order. The footer reads `Spc hide  ↵ grab  p pin  P protect  s/S suspend  / find  g group  < > band  m monitor  A all  R reset  Esc close`. With multiple windows, `m` moves the selected agent’s whole group to the next window.

An agent's number is its place in the main window's grid. Read down each column from left to right, in the order the grid shows each window's columns. Agents on other machines follow this machine's agents. The main window lays out panes in that order, Option+arrows step through it, and `initech status`, `initech patrol` and the app list agents in it. Moving an agent within a column, grabbing it into another group or moving a column updates the numbers immediately. The numbers hold across a restart, and a hidden agent keeps its number.

A second window shows the same numbers for the main window's agents. Its ribbons update as you move, add or remove agents in the main window, without a keypress or a reconnect. The second window keeps its own pane arrangement. If either window runs an older version without this feature, the second window numbers the main window's agents in creation order.

### Rig panel

The rig panel is your dashboard: a band across the top of the window, with the pane grid below it. Alt+s, or `panel` in the command bar, pins and unpins it; unpinned, the grid takes the whole height. It starts pinned every time initech starts, in every window. Alt+= makes its boxes one row taller and Alt+- one row shorter, from 3 rows up to half the screen; window 1 keeps the height in `layout.yaml` as `panel_rows` (8 when absent; a stored height under 3, or over half the screen it is shown on, reads as 8 with one warning). On a screen under 30 rows each box keeps one row.

The title row answers whether anything needs a person. The project's name is at the left, followed, when they apply, by `N visible, M hidden` (agents hidden from this window's grid) and `+N <window> · alt+a shows all` (agents on another window). The alarms on the right are `on Nelson N` (beads waiting on Nelson), `blocked N`, `stale <window> N` (beads in progress with no move, a status change, comment or commit, for the rig's `beads.stuck_after`, twenty minutes when it is absent, which the label names: `stale 20m`, `stale 2h`; a parent's move is the newest of its own and any descendant's, at any depth, so an epic whose children move is never stale; and a bead in `waiting`, `waiting_for_release` or `deferred` is never listed), and `prompts N` (agents at a permission prompt or dialog). A zero alarm is dim. A non-zero alarm shows its bead IDs in red or its agent names in yellow for prompts.

The header ends with `N awake · +N working · N idle · N suspended`. The two middle counts appear only when non-zero. The suspended total stays visible at zero and reads in the same dim color as a zero alarm. `+N working` counts working agents who did not fit in the box below. `N idle` counts the remaining awake agents who have no bead and are neither running nor in the background. As the window narrows, the header drops alarm IDs and agent names first, then `N idle`, `+N working`, `N suspended`, and finally `N awake`. The four alarm counts keep the remaining space.

The agents box, titled `agents · N working · N holding`, uses every available row for agents. First, the agents working now, `running` or `background`, longest in that state first. Then every agent holding a bead while idle, at a prompt or stuck, marked `idle`, `prompt` or `stuck` (its bead reads stuck by the same rule as its pane header), longest first. An agent holds a bead when its ribbon shows one, or when bd names it the assignee of a bead in progress, waiting, blocked, on Nelson or in a QA state; the ribbon's bead is shown when it has one, otherwise the assigned bead in progress, or else the one that moved last. Right after a start, until window 1's first bead read answers, only the ribbon counts. Each row has a dot, the name, the state, how long it has been in that state (`2m`, `1h04m`), and its bead with its state icon and as many words of the bead's title as fit, or `—`. The box keeps the idle, prompted and stuck bead holders, adding a column when they need one. The longest-running workers fill the remaining cells. The box shows `prompt` as soon as a pane needs an answer and shows its current state as soon as the prompt clears. Other state changes take effect once they have held 3 seconds, so a pane that flickers between idle and running keeps its place. The time shown counts from when the displayed state began. The order changes only when an agent's state settles to a new one, or it gains or loses a bead; the pane grid keeps its own order. On a narrow window the box title's counts go first, then the bead titles, then the time column; a bead id stays while its row is shown, and the `moved 30m` box gives way before the agents box loses a holder. When the panel is one row tall, that row shows the first agent holding a bead in preference to a working one. The `moved 30m` box beside it shows what moved in the last half hour, by effort. An effort is a bead in progress or waiting that has beads under it, linked as parent and child or by a dotted id (`nrt-pnxg.77` under `nrt-pnxg`). Each effort is one row: its icon and id, its title, its beads closed of all of them, its closes per hour over the last three hours (dim at none), and in red its stale, blocked and on-Nelson counts, with its waiting count in yellow. Under it, indented, are its beads that moved in the last 30 minutes, newest first: icon and id, title cut at 56 characters, the kind of change that moved it (`filed`, `claimed`, `comment`, `commit`, `qa`, `waiting`, `blocked`, `nelson`; left blank when initech cannot tell) and how long ago. The kind comes from the beads events journal when the rig has it on (`bd config set events-journal true`, which initech never sets), checked on every poll against each move; a commit comes from the commits that name the bead, and otherwise the kind is read from the bead's status. The journal records only the writes made on this machine's clone, so on a rig whose beads are also written from another machine the first move the journal lacks switches the box to `bd history` for the rest of the session (up to 20 beads a poll), and initech says so once in its log and once to super. An effort under an effort follows its parent's beads, indented one step more; an effort with nothing moved keeps its one row; beads that moved under no effort hang under a last row named for the project. Closed and archived beads never show. The box is as tall as the agents box: the effort rows first, then the newest bead rows, and `+n more` under an effort that lost rows. When the window is too narrow to keep the moved box 30 columns wide, the agents box folds as above, and when that is not enough the moved box is not drawn. A second window shows the same panel with its own agents; it does not read the beads the `moved 30m` box is drawn from, so that box says `moved 30m is in window 1`.

While the panel is shown, the bottom bar shows the rig numbers on the left (Rig numbers, below) and the machine on the right, before the layout mode, battery and clock: `free 11 GB · floor 8 · sessions 14/40 · fleet quota — · load 3.5/15`, from the machine ceiling's own reading: free memory and the floor below which a start or wake is refused, awake sessions over the sessions ceiling, the fleet quota and the 5-minute load over this machine's cores, dim below them, yellow up to twice them and red above. The fleet quota is how much of the weekly cap the fleet's Claude accounts have used, the mean of every account's seven-day figure in the file cla writes on each poll (`~/.claude-accounts/usage.json`, read once a minute; initech reads nothing else of that folder), as a whole percent and four cells (`58% ▓▓░░`); an account whose figure is outside 0 to 100 is left out, and the quota is a dash when the file is missing or cannot be read, when no account is left with a figure, when no account says when it was polled, or when the newest poll in it is over 10 minutes old.

| Dot | Meaning |
|-----|---------|
| Green (filled) | Running: the agent is working |
| Gray (hollow) | Anything else that is awake: background, idle, or at a prompt (the state word says which) |

### Rig numbers

The main window reads the rig's numbers once a minute and keeps them. The rig panel's bottom bar shows them on its left: `merges/h 3 · main ✓10 ✗1 · median 2m · closed today 9`. The repo is the rig's product repo: the `product_repo` clone's `origin/main` when `initech.yaml` sets one, otherwise the first repo. In order: commits on that repo's `main` in the last hour; today's push CI runs on its `main`, since local midnight, passed and failed; the median minutes of today's runs (`—` with none yet); and beads closed since local midnight. The fail count is red when there are any, and the whole `main` item is red when the latest finished run failed. The numbers also keep the hour's gate (`gate_green`, `gate_red` and their median), the landing line (beads at `qa_passed` that none of that `main`'s latest 100 commits names), the hour's filed and closed beads, `in_progress` beads with no move for the rig's `beads.stuck_after`, twenty minutes when it is absent (a status change, a comment or a commit, a parent's being its family's newest; the panel's title row shows them as `stale <window>` and the bar names the window, `no move 20m`) and idle engineers (`eng<N>` panes), for the thresholds below and the JSON. The repo numbers come from `git` (the `product_repo` clone, fetched) and `gh`, at most once a minute with each read bounded at 10 seconds; the bead numbers come from the bead poll the window already makes, with no bd call of their own. A number initech could not read prints `?` (when `gh` cannot reach GitHub, logged once); a rig whose repo is not on GitHub, or that has none, prints its repo numbers as `-`. `initech status` prints the bar's left part after the agent table, its red parts red. `initech status` reads the main window's numbers and never runs `gh` itself, except when the main window has none yet, when it reads them once and says so after the line (`computed now: window 1 has no numbers yet`). `initech status --json` stays one object per agent; `initech status --json --numbers` prints the numbers as one object with `source` (`window 1` or `computed`), `numbers` (each field, null when unknown, with today's `main_pass_today`, `main_fail_today`, `main_latest_red`, `main_median_minutes_today` and `closed_today` beside the rest) and `line`, the one-line form it always had.

A `numbers:` block in `initech.yaml` sets thresholds: one key per number and direction, `<number>_max` or `<number>_min`, for `merges_per_hour`, `gate_green`, `gate_red`, `gate_median_minutes`, `landing_depth`, `filed`, `closed`, `no_move_20m` (the no-move count, by the rig's `beads.stuck_after` when set, whatever the name says) and `idle_engineers`. A number above its max or below its min sends super one line through the send path, under its usual holds, such as `[from initech] rig numbers: gate red is 2, over its max of 1`. It sends once per crossing, nothing while the number stays outside, and again only after it comes back inside and crosses again; an unknown number never sends. With no block nothing is sent and the line still prints.

### Pane Ribbons

Each pane has a bottom ribbon showing:
- **Pane number and name**: "1 super", "2 eng1"; the number is the agent's number in the Agents grid
- **Status tag**: `[dead]` (process died), `[susp]` (suspended), `[+N]` (scrolled back N lines)
- **Bead ID**: Shows after the name when the agent has claimed a bead, after one character for the bead's state: `○` open, `▶` in_progress, `◎` ready_for_qa or in_qa, `◆` qa_passed, ready_to_ship or waiting_for_release, `☾` waiting, `■` blocked, `?` waiting_on_nelson, `❄` deferred, `✓` closed, such as `2 eng1 ▶ ini-abc`. The state is the one bd gave at the last 10-second read below, so a bead that moves shows its new icon at the next read. A status not in that list, a bead whose status has not been read yet (one just named with `initech bead`), and a pane another window runs show `|` instead. If a terminal font cannot draw one of the icons, its fallback is `z` for `☾`, `⊙` for `◎` and `+` for `◆`.
- **No bead**: `no bead` and the first words of the message, for work dispatched with `initech assign <agent> -m "..."` and no bead
- **`▶ N`**: after the bead, when the agent set a list strip that the pane is too small to show (N is its number of items)

In fullscreen mode Claude Code handles the wheel and keeps its prompt visible. In inline mode Initech scrolls terminal history and shows `[+N]` in the ribbon. When Initech supplies Claude’s notification settings, it includes `"tui": "fullscreen"` if your user settings select it and no other settings file specifies a different mode. Custom `--settings`, `--setting-sources` and `--bare` launches keep their own display choices.

**The list strip.** An agent can set a short list (what waits on you, for example) with `initech strip`; initech draws it directly above the pane's bottom ribbon, on a slightly lighter background, one item per line starting with `▶`, in the agent's order, with one blank row of that background above the first item and one below the last. A long item wraps under its text and is never cut. The agent's own screen gives up the strip's rows and redraws above it; the ribbon never moves. The strip, its two blank rows included, takes at most a third of the pane and always leaves the agent 6 rows; past that it shows whole items from the top and a line `▶ +N more` above the bottom blank row. A pane too short to spare three rows (the two blank rows and one item line), or under 13 columns wide, shows no strip and puts `▶ N` in the ribbon instead. The strip shows in every window and on every machine that shows the agent. A second window shows existing strips as soon as it connects. A window or machine running an older release leaves blank rows where the strip would be, until it is upgraded. It cannot be selected or answered: you answer in the agent's prompt, as always.

bd is the record of who holds a bead, and each agent's bead comes from it: every 10 seconds initech reads the in_progress beads from bd (one call, bounded at 5 seconds) and shows on each agent the bead assigned to its role. When a role holds two, the one last named with `initech bead` wins, else the most recently updated. `initech bead <id>` is a manual override. It takes only bead ids (a prefix, a dash and a key, with an optional dotted child number, such as `ini-abc` or `ini-abc.2`), checked against bd when bd answers. A pasted bd row (`id`, a tab, its title) is cut to the id, and stderr says what was kept. An id bd does not know, an empty argument and anything else are refused with one line and exit 1, and nothing changes; when bd does not answer, the id is set with a note. Only the id is stored and sent, to the ribbon, `initech status` and the session-bead record; bd's title shows on the ribbon for display only. The agent shows that bead until `initech bead --clear`, which returns it at once to the bead bd says, the last-named one when the role holds two, from bd's last answer with no wait for the next read. While bd is not answering, `--clear` returns to the last bead bd gave, still marked. When bd does not answer, each agent keeps the last bead bd gave and the ribbon, `initech status` and `patrol` mark it `bead? bd unreachable`; nothing is guessed. An agent that has been working (running, or quiet with a background job) for fifteen minutes with no bead, from bd or `initech bead`, reads `no bead` in its ribbon, in `initech status` and in `patrol`; idle and suspended time do not count, and the marker clears the moment a bead appears. It is display only: nothing is typed into the agent. A project without bd shows only what `initech bead` sets. A second window shows what window 1 reads. A claim (`bd update --assignee` plus `initech bead`, or `initech assign`) puts the bead on the agent's ribbon. `initech deliver` puts the ribbon where its bd write leaves the bead, never on the `--to` agent, who only gets the report: the bead comes off the deliverer's ribbon unless bd still has the deliverer holding it in progress, ready for QA or in QA (other beads on that ribbon stay); a QA FAIL that returns the bead to its implementer adds it to that agent's ribbon when the agent is a pane in this initech; a hand-off and a PASS set no other ribbon, so a QA agent's ribbon shows the bead once it claims it. deliver's last line ends with what happened to the ribbon: `ribbon cleared`, `ribbon set on <agent>`, `ribbon unchanged`, or `ribbon NOT updated: <reason>`; bd is written either way and the ribbon outcome does not change the exit code. The report to the `--to` agent is named on the same line, just before the ribbon: when it did not arrive (no such pane, the agent stopped, no TUI running), the line reads `report NOT sent to <agent>: <reason>` and deliver exits non-zero, printing the `initech send` command that tells the agent by hand. The bead has still moved. The TUI log records one line for every ribbon write it receives, with the agent, the bead ids or `clear`, and the result.

initech also keeps a record of which Claude session was on which agent and bead, and when, in `~/.claude-accounts/records/<rig>-YYYY-MM.jsonl`, where the cost ledger (cla) reads it, so the ledger charges each session's spend to the bead it worked. `<rig>` is the project name from initech.yaml, else the project folder's name. Claude Code names its transcript folder after the working directory's real path, so a rig root reached through a symlink is resolved: initech looks under both spellings and reads the newest transcript, and a rig on a real path has one folder as before. A pane folder that cannot be resolved (a path that does not exist, a symlink loop) logs one line and is read as spelled. There is one file a month, kept 90 days after its month; initech removes only its own rig's files. The folder is created (mode 0700) when it is missing. When it cannot be written, initech says so once at start and in its log, keeps running, writes nothing, and looks again each minute; once it can write, the intervals it held arrive with their original times. Two rigs with the same name on one machine do not share a file: `<rig>.owner` beside the files names the project folder that owns the name, and a second folder writes `<rig>-<six hex>-YYYY-MM.jsonl` instead. Window 1 writes the record, or the daemon running the agents; read it, never edit it. A dev build (any version that is not a plain release number; `2.49.0` and `v2.49.0` are release numbers, while an empty or hand-set version and a prerelease such as `2.50.0-rc1` are not) never writes under `~/.claude-accounts`: it writes the same files under `<rig>/.initech/records/`, whatever `HOME` is, and says so once on stderr at start: `dev build: session records go to <path>, not the account ledger`. The same test decides whether a command that changes a live session (send, restart, stop and the like) is refused unless it carries `--allow-dev-delivery`; the refusal names the version it read. Files left under `.initech/session-beads-*` from earlier versions are no longer written or read. The format is in the spec under Session-bead record.

In `initech status`, a suspended agent shows Alive `no` and Status `suspended`; an agent that was stopped or whose process has exited shows Alive `no` and Status `stopped`. The header counts them the same way: `Session: demo (7 agents, 2 suspended, 1 stopped)`, where the first number is every agent the table lists and a count of zero is left out.

`initech status` and `status --json` report work inside the current pane. Initech deliberately does not query Claude's background service, so an empty pane can read `idle` even while its previous conversation runs there. The `background` state below describes jobs inside the pane.

In every layout, Initech marks Claude Code idle when the turn ends and the input box returns to rest. A new or resumed pane with no current turn also reads idle once its empty input box stays at rest for two seconds. Work from a previous process cannot keep it busy. A local command such as `/clear`, a manual compaction or an interruption can leave the pane at rest. Automatic compaction preserves the current turn. A new request, an open tool call, a spinner above the input box or an interrupt hint (even `esc to …`) keeps the pane running. A resize, redraw or idle notification alone does not start work.

Claude’s `Try "…"` suggestion counts as an empty box. The `Press up to edit queued messages` hint counts as work, even when clipped or wrapped. A slash command that immediately returns local output, such as `/mcp`, restores the preceding turn’s state. A running tool stays running. A skill that starts work keeps the pane active.

When Initech cannot establish the activity of a Claude Code pane, it reports `running`. After one minute without enough evidence, `initech status` adds `[activity evidence missing for 1m]` beside that state. The warning clears when the evidence returns. A dialog still reads `waiting`. For an unrecognized local command with no explicit `agent_type`, activity follows terminal output and becomes idle after two quiet seconds. Set `agent_type: claude-code` on a wrapper that launches Claude Code to use its turn and screen signals.

A quiet Claude Code pane reads `background` while a shell, monitor or background agent has an open job. Initech matches each confirmed launch to its end notice by job ID across all conversation files written since the current process started. For a compact launch record without a timestamp, Initech uses the matching tool call’s first position in the conversation. Replaying an older launch cannot reopen it. Changing the tile width, hiding the pane or using `/clear` keeps the same jobs. Restarting Claude starts a new list. Until a conversation is available, the pane uses the footer reading. Once the list is known, a cut footer cannot clear a running job and a stale footer cannot reopen a finished one.

`initech status`, `initech patrol` and the Agents panel show the open jobs and the oldest job’s age. A successful `TaskStop` closes the named job of any kind, even if no end notice follows. A monitor also closes when its launch timeout elapses. Initech uses Claude’s returned timeout, then the requested `timeout_ms`, then Claude’s five-minute default.

While a shell or monitor is open, Initech checks the process tree once a second. When the number of shell processes matches the list, their start times supply the shell ages. Otherwise it uses confirmed launch times. If Claude stays alive with no job shell for 30 seconds of consecutive readings, Initech closes the outstanding shells and monitors and reports `background end notice missing, no job shell for 30s` until their end notices arrive or Claude restarts. An unavailable process tree cannot close a job. A background agent runs inside Claude and stays on the list until an end notice, a successful `TaskStop` or a restart.

The `background` counts in `status --json` describe the footer itself. An incomplete count such as `· 2` leaves the unread kinds null. Running, waiting, pending input, suspended and stopped states take precedence over background. Every window shows the same state. `initech patrol --active` keeps a background agent even when its screen is quiet. A background agent counts as working wherever initech decides working versus idle: it keeps its place in the live focus and live list splits, ranks in live mode as an agent producing output does, turns the top view's title green and marks its pane's ribbon with a dim `[bg 4m]` tag giving the job's age, which clears when the job ends. It does not get the running tint, which marks output, cannot be suspended by hand (suspending would stop its job) and is never auto-suspended. Its pane shows new output at most four times a second while the output keeps coming, and its last output as soon as it stops. Agents hosted by a cross-machine daemon do not report background work.

An agent whose pane is quiet but whose input box holds text that was not sent (a message whose Enter was not taken, a half-typed line, a paste waiting) is in the state `pending input`: the pane ribbon carries `[pending input]`, the overlay row a yellow dot, and `initech status` and the `initech patrol` header print `pending input`. Only the first row of the input box counts. Claude Code’s own hints, even when wrapped or cut off at the edge, leave the box empty. Nothing is pending while a dialog or picker is open. It outranks background, and neither the memory policy nor `initech suspend` parks it, since the text would be lost. When `initech send` delivers a message and the box then holds other text (your own draft, put back after the send), it says so: `delivered to <agent>; the box still holds other text: "<line>"`. A pane another window or machine runs does not show pending.

An agent whose context is at or above 85% is flagged to compact soon: `initech status` prints `ctx 91%, compact soon` (the figure as read) after the state, the `initech patrol` header prints the same after the state, and the pane ribbon carries a yellow `[ctx 91%, compact soon]` tag after the state tags, before the bead. The figure is the one `status --json` reports as `context_percent`, read once a second: the status line's, or where the status line does not show it (a narrow pane, a dialog over it), the session transcript's. The threshold applies to that figure whichever source gave it. A figure read from the session transcript uses initech's table of context windows, 1,000,000 tokens for every model it has measured, so on an account whose window for a model is smaller the figure reads low, and the flag with it; where the status line shows its own figure, the status line's stands, and when the two differ by more than one point the TUI log says so. Below 85, or when no figure is known, there is no flag, and it goes at the next reading below 85, as after a compaction. The flag is not shown for an agent that is not running. A ribbon too narrow for the tag cuts it at the pane's edge and keeps the agent's name. A pane that another window runs carries no tag in this window; `initech status` and `initech patrol` still flag it. `status --json` has no flag of its own: `context_percent` carries the number.

`initech status` ends a running Claude agent's row with the model and effort it really runs, such as `claude-opus-5-6 high`. When they differ from what `initech.yaml` gave the agent, the row says so in yellow: `[runs claude-opus-4-8 high, initech.yaml gives claude-opus-5-6 high]`. Initech reads both from the agent's own conversation file, never from its screen, so a hidden or narrow pane reads the same as any other. What `initech.yaml` gives is the `--model` and `--effort` the agent was last started with: an edit to the file counts from the agent's next start. Settings files and environment variables are not consulted. The same model written with a provider prefix, a date or `[1m]` is no difference.

Super gets one line for each change: when a Claude agent runs a model or effort other than the one it was given, when that changes again, and when it goes back. The line reads `[from initech] <agent> runs claude-opus-5-5 high; initech.yaml gives it claude-opus-5-6 high. initech changed nothing.` When Claude Code recorded that it made the switch itself, for example after its safeguards flagged a message, the line says `was switched by Claude Code` and quotes the first sentence of its notice. A line without those words claims no cause: somebody may have used `/model`. A different effort is reported once it is still there in the agent's next turn. A restarted agent that still differs gives one new line. Initech only reports. It never sets a model or an effort back.

Whatever Initech cannot read cleanly is `not known`, and is never reported as a change. The row then gives the reason, such as `model not known: no record yet`. An agent whose file names an alias (`opus`) or no model is compared with nothing, so its row shows what it runs and the alias: `claude-opus-5-6 high (initech.yaml: opus)`. The one exception is a switch Claude Code recorded itself, which names both models: that is reported for every Claude agent. Initech counts a conversation only when Claude Code's own session file for the agent's process names it, and only what the agent's own terminal session wrote there, so a `claude` the agent starts in its folder is never taken for the agent, not even a `claude -p --continue` that adds to the agent's conversation. If many agents read `no usable session file for its process`, that file has changed and this check is not working. The same holds for many agents that work and read `no reply from its own terminal session`. An agent run by an `initech serve` daemon is counted, logged and shown in the status of its own machine, but no line is sent for it.

An agent stopped on a Claude Code dialog reads `waiting` in `initech status`, the overlay and the needs-input list. A permission prompt or a question is announced by Claude Code itself and chimes. Claude Code's "Teach auto mode about your environment?" dialog is not announced, so initech recognises it on screen within a second and lists it without a chime, with that question as its preview; the row clears when the dialog closes. Its rm safety prompt ("Dangerous rm operation on statically-unresolvable target", which Claude Code blocks itself after a two-minute countdown) is announced only about ten seconds in; initech recognises it on screen within a second, so the agent reads waiting, not running, from the start, with "Dangerous rm operation: do you want to proceed?" as its preview; it chimes once Claude Code announces it, and the row clears when it is answered or blocks itself. Once such a prompt, with its countdown, has stayed on screen for three seconds, initech sends super one message, `[from initech] <agent> is at a prompt it cannot pass alone: Do you want to proceed? Its screen gives the reason: "<reason>". Claude Code blocks it in <M:SS>. Answer it: initech keystroke <agent> y (or n), or tell <agent> to rewrite the command.`, with the time left as the screen shows it and the reason quoted from the agent's screen as printable text, at most 160 characters. Only a prompt with its two answers under the question counts. It sends once per prompt (a new prompt sends again; one answered within the three seconds sends nothing), only to the one pane named super in this initech, and never for super's own prompt or for a prompt without a countdown. initech never answers the prompt and never types into the agent's pane for it. Only dialogs initech knows by their words are recognised this way.

Claude Code's `/model` picker appears as `model picker` without a chime. A fullscreen picker cut off above the choices reads `unreadable`. An inline picker can appear idle if its heading scrolls out of view. Enlarge the pane to see the heading and choices. The waiting row clears when the picker closes.

The top edge of every pane is a plain line in every state; nothing moves along it. A pane with a bead carries its effort's pace on that line, such as `ini-wra 2/4 · 1/h · 0 stuck`: the effort's beads closed of all of them, closed per hour over the last six hours, and the stuck ones (in the rig's working chain, `in_progress` and `status.custom` up to `qa_passed`, with no move for the rig's `beads.stuck_after`, one hour by default, and the owner idle, waiting or pending, where a move is a status change, a comment or a commit, and a parent's move is the newest of its own and any descendant's; the header and the overlay learn of a comment at the next bead poll, and when a bead crosses the value they read its comments and the commits that name it once (when the comments cannot be read, again a minute later), so a move made before initech started or a commit alone counts too; that read asks the first role's clone as it stands, without fetching), then `· 1 blocked` when beads are blocked: a bead in `blocked` or `waiting_on_nelson` counts as blocked and never as stuck, then `· 1 waiting` when beads sit in `waiting` past the same value with an idle owner or no holder, then `· 1 idle` when an `in_progress` bead's owner pane has been idle for the rig's `beads.idle_after`, twenty minutes by default, whatever the bead's moves, with each such owner and how long after it on the overlay's effort row (`· idle eng3 23m`). A bead has three readings, each its own count: stuck (the bead has not moved and its owner is quiet), over (a waiting bead whose wait has ended) and idle owner (the pane is quiet, not the bead). A bead can be stuck and idle-owner at once and is listed under both; a waiting bead is never idle-owner. The idle time is the pane's own, from its last activity change, so only panes this initech runs give it; an owner on another machine reads nothing here. Initech sends the owner's [configured lead](#what-a-trained-fleet-sets) one line, `[from initech] <agent> idle <N>m on ▶ <id>; check on it`, through the send path with its usual holds, once per bead per idle spell: nothing more while the pane stays idle, and a new line only after it was active and went idle again. Without a lead, super gets the line. If the lead is missing, suspended, stopped or has more than one local pane, super gets the same line with the reason appended, for example `(lead1 is suspended)`. Initech takes no action on the idle pane. Waiting is a calm count, never stuck and never blocked. Where a waiting bead names what it waits on (another bead, a tag, a run or a date; see `initech progress`), initech judges it in the bead poll: the other bead from the poll itself, a date from the clock, a tag with one `git ls-remote` on the rig's first repo and a run with one `gh run view`. It checks a tag at most once a minute and a run at most once every 180 seconds. The app service, windows and command share each run’s answer and never ask again once it completes. A wait that is over counts in the waiting count whatever the bead's age, adds ` · 1 over` in red to the line, and sends super one line, `[from initech] ☾ <id> waits on <target>: <event>; move it on`, through the send path with its usual holds, once per bead and target; it is sent again only when the bead waits on a new target. Each line is recorded on the bead itself, in its metadata as `wait_over_sent: <target>` (one `bd update` when the line goes out, cleared when the bead waits on a new target), so a window 1 that restarts sends no line a second time. initech never moves the bead; whoever reads the line does. A `deferred` bead is left out of every count. It is recomputed once a minute from the bead poll, reads `(stale)` after it when bd stops answering, and is not there when the pane has no bead. `initech progress` gives the full read. A running pane is marked by its green square, its title and its tint, a background pane by its ribbon tag, a suspended or dead one by its ribbon tag.

`initech status` reads bd for its Bead column: each agent bd names as assignee of a bead in progress, ready for QA or in QA shows that bead and its status (a bead at QA passed has no holder to show). When bd names more than one bead for an agent, the one its ribbon shows comes first, the bead last named with `initech bead`, else the most recently updated, so the column and the ribbon lead with the same bead. When an agent's ribbon shows a bead bd does not give that agent, or nothing while bd gives it one, the column shows bd's answer followed by `ribbon: <ids>` (`ribbon: -` for an empty ribbon), so a stale ribbon is visible. A ribbon on one of several beads the agent holds agrees with bd and adds nothing, and so does any ribbon while bd has not answered, when the stale mark shows instead. With `INITECH_SOCKET` pointing at another project's initech, the `Session:` header names the project behind that socket, not the project of the folder you ran it from; an initech too old to say which project it serves leaves the folder's name. The Bead column then shows the beads of the project behind the socket, read from that project's own folder, never yours; an initech too old to say where its project lives shows `(bd: unknown project)` there instead, as does a project whose folder is not on this machine. An `INITECH_SOCKET` that names your own project's socket, as every agent's does, counts as no override.


If a Claude Code pane’s fully readable footer and its conversation file disagree about the number of open background jobs for more than five seconds, `initech status` shows one warning beside that seat, such as `[background jobs disagree (footer 1, job list 0)]`. Use `initech peek <agent>` to check the pane. The warning clears when the totals agree. A hidden pane, a cut or unreadable job count, or an unavailable job list clears the warning and restarts the five-second hold on the next disagreement. The warning does not change the seat’s state or whether it can be suspended.

#### status --json

For Codex, Initech reads the spinner and elapsed time just above the input box. Any heading counts, including `Waiting for background terminal`. If the pane cuts off the heading before the time appears, Initech keeps the previous state. A queued message or the `esc to interrupt` shortcut can also show that the turn is running. Once the turn ends, an empty input box reads `idle` immediately. Quoted status lines in the conversation don’t count.

`initech status --json` prints a JSON array to stdout, one object per agent, and nothing else; errors and notes go to stderr. It exits 0 when the TUI answered. Every object has the keys below except the optional `activity_warning`. **A value initech did not read is `null`, never a guess.**

| Key | Value |
|-----|-------|
| `role` | The agent's name. |
| `host` | The peer it runs on; empty for a local agent. |
| `state` | `running`, `idle`, `pending` (text sits unsent in the input box), `background` (quiet, with background work under way; see `background_age_sec`), `waiting` (a dialog is waiting on the operator), `suspended`, or `stopped` (stopped or its process exited); `null` for any other state, such as an agent on another machine. |
| `activity_warning` | The warning text for missing activity evidence, a missing background end notice, or differing job counts such as `background jobs disagree (footer 1, job list 0)`. Multiple warnings are separated by ` · `. Initech omits this key when there is no warning. |
| `asleep_by_idleness_since`, `stays_awake` | When `resource.idle_suspend` put the agent to sleep (RFC 3339), and why it left an idle one awake past its time, in the words of [Sleep by idleness](#sleep-by-idleness). `null` when they do not apply; `state` stays `suspended` or `idle`. |
| `alive`, `visible` | Whether its process is running, and whether its pane is shown. |
| `engine` | The engine the agent runs: `claude`, `codex`, `opencode`, `grok` or `agy` (Antigravity). `null` when initech does not know: a command that is none of these, such as a wrapper script, an agent on another machine, or an older window that did not say. |
| `model_check` | What a Claude agent runs beside what `initech.yaml` gave it. `model` and `effort` each have `given` (as the file writes it, an alias included), `running` (as the conversation file writes it) and `state`: `same`, `differs` or `not known`. A `not known` also has `reason`, such as `initech.yaml names an alias`, `no record yet`, `no usable session file for its process`, `no reply from its own terminal session`, `not running`, `not a Claude seat` or `not reported by this initech` (an older one, or an agent another process runs). `reports` counts the changes reported since the agent's process started; the TUI log keeps one entry for each, with how the line to super went. |
| `beads` | The bead ids bd names the agent as holding, read the way the table's Bead column reads them and in its order, the bead on the agent's ribbon first, so the two agree (`[]` when none). When the project has beads turned off, or bd gives no answer, the ids on the agent's ribbon stand in; `null` then from an initech too old to report the ribbon. |
| `bead_note` | The words of work dispatched with no bead, or empty. |
| `draft` | The unsent text as Claude Code, Codex or agy shows it, or `""` for an empty box or a placeholder. Displayed rows are joined with newlines, so a soft wrap looks like a typed newline. A collapsed paste stays collapsed. A divider in the status line alone leaves the draft unchanged. If a newer box is cut off, the value is `null` even when an earlier box is still visible. Other cases where initech cannot read the whole box also give `null`, including a scrolled box, a dialog or banner, a stopped, suspended or remote pane, an older window, and agents without a draft reader such as Grok Build and OpenCode. For Claude Code the version does not matter. A text gives `null` when it fills the box to the height where Claude Code starts to scroll (half the pane's rows less five, at least three), because part of it may be hidden, and when it is longer than 20 rows. A suggestion or hint that Claude Code draws faint in an empty box gives `""`; faint and normal text together give `null`. When a Claude Code version shows an idle agent with an input box initech does not recognize, the window's log says so once for that version, with the pane's size and none of its text. The status read never logs the draft. |
| `context_percent` | For Grok Build, the whole percent used from the complete ratio in its top status line, rounded down. For example, `29k / 256k` gives `11`. An absent or clipped ratio gives `null`. For Claude Code, the status line or its session transcript supplies this value. |
| `background` | `shells`, `monitors`, `tasks`: the background shells and monitors Claude Code counts under the input box, and the background agents it lists there. `0` when Claude shows its mode line with none, including a mode line cut off in a narrow pane while it shows its `(shift+tab to cycle)` hint, which Claude draws only when there is no background work; `null` when no mode line is on screen, or a count is cut off at the pane's edge. |
| `banner` | The pane shows `none`, `permission_prompt`, `trust_prompt`, `picker` (a question with options), `model picker` (Claude Code's `/model`), `login`, or `unknown` (an unrecognised dialog, including the usage-limit banner). For Codex and Antigravity an approval of a command, or of a tool of an MCP server, is `permission_prompt`, a folder trust question and Codex's question about new or changed hooks ("Hooks need review") `trust_prompt`, and any other dialog `picker`. A question an agent quotes in its conversation is none. A pane that shows only the top of the picker reads `unreadable` and stays `waiting`. |
| `banner_age_sec` | How long the dialog has held the pane's messages; `null` when none is holding them. |
| `queued_count` | Messages waiting for a dialog or do-not-disturb. For Grok Build this includes all local holds. For Codex and agy this includes all local holds plus the native queued items visible on screen. |
| `background_age_sec` | The age of the oldest running job in seconds when `state` is `background`, otherwise `null`. Initech uses the process start or confirmed launch time, falling back to the first footer observation when no conversation is available. |
| `account` | `user` and `model`: from the status line when it shows them, otherwise `user` from `cla`'s active account and `model` from the session transcript. For a Codex agent `model` is the one its last turn ran on, such as `gpt-6.3-astra`; `user` is `null` for an agent of another engine whose own status line names none, since `cla`'s account is Claude's. |
| `dnd` | `true` while the agent is in do-not-disturb, `false` when it is not; `null` for an agent another machine runs, or from an initech too old to report it. |
| `dnd_age_sec` | How long the agent has been in do-not-disturb; `null` unless `dnd` is `true`. |
| `strip` | The agent's list strip: its items exactly as the agent set them, in its order, with no `▶`, wrapping or `+N more` (at most 10 items of at most 300 characters). `[]` when the agent has none (a Codex pane always); `null` when initech did not read it: a window too old to send strips, or an agent on another machine whose list this window does not hold. |

For Claude Code, `context_percent` and `account` come from the status line the `cla statusline` command draws, read by the shape of each segment, not its place: the context is the first segment that is a whole percent, including when Claude cuts the line right after it (`10% │…`, `10%…`) but not inside it (`1…`), the account name the segment just before it, and the model the nearest segment before that which names a model (Haiku, Sonnet, Opus, Fable or Claude and a version). Any other segment, such as the `⎇ branch` the line starts with in a git folder, is skipped. What the status line does not show (Claude cuts it below about 40 columns, so a pane in a full grid shows little of it, and a dialog hides it) comes from sources that do not depend on the pane's width: the context from the last reply in the agent's Claude session transcript, the tokens that reply was sent (input, cache creation and cache read) as a whole percent of the model's context window, rounded down, which is how the status line computes it; the model from that reply's model, named as the status line names it but without a suffix such as `(1M context)`, so a narrow pane and a wide pane of one session report the same context and account name, and the same model up to that suffix; and the account name from `cla`'s record of the active account (`~/.claude-accounts/state.json`, its `active` field only). The status line stays first for each field it shows. The account name is the host's active `cla` profile, the name the status line prints, not the account a long-running agent's process signed in with: an agent started before a switch reads the new name from both sources. The transcript gives no context or model before the session's first reply, after a compaction until the next reply, after `/clear` until the new session's first reply, and for a model initech has not measured (it knows Opus 5.5, Sonnet 5.5, Fable 5.1 and Haiku 5.5, each with a 1,000,000-token window); a subagent's replies are not the agent's context. Where neither source answers, the field is `null`, never a guess. When the status line and the transcript both give a context and differ by more than one point, the status line's figure is reported and the TUI log says so once per agent and model, naming both figures. A pane with any other status line, or none, and no transcript answer reports them as `null`. When the running initech is too old to read its panes (started before status --json existed, as after an upgrade without a restart), every screen field reads `null` and `initech status --json` also prints `older initech running; restart it for status detail` on stderr; the JSON and the exit code are unchanged. A stopped agent has no live screen readings. Grok Build uses only its top status line for context and never falls back to a Claude transcript or account.

### Toast Notifications

Toasts appear in the bottom-right and auto-dismiss after 10 seconds. Delivery reports stay in the event log. The sending command prints its own result.

- **Green**: Agent completed a bead (detected `ready_for_qa` transition)
- **Blue**: Agent claimed a new bead
- **Yellow**: Agent stalled (no output for 10+ minutes with bead assigned)
- **Red**: Agent stuck in error loop (3+ consecutive tool failures)
- **Gray**: Agent idle with ready beads in backlog (work is available but nobody's doing it)

### The Event Log

Press backtick, type `log` or `events`. This shows the last 60 minutes of detected events in a scrollable list. Useful when you step away and come back: "what happened while I was gone?"

### Live Focus Split

Option+Shift+F holds the focused agent on the left and shows the working or waiting agents on the right: running, quiet with a background shell, monitor or task, or waiting on you at a permission prompt. An agent whose prompt is answered leaves once its ten-second hold is over, like one that stops working. A pinned agent stays on the right whatever it is doing, except while it is suspended; it comes back when it wakes, still pinned.

In the Agents panel, pressing `p` on an unpinned agent always pins it in this split. If every slot in the grid you came from is pinned, the new pin gets the next unused number beyond that grid. This works even if you entered the split from a static layout.

Each time you enter Live, pins beyond the grid move into free slots, lowest pin number first. This happens when you leave a split for Live, choose a Live preset, press Shift+Option+1–7, set a grid with Option+L, run `live`, or restart into Live. Pins that still have no slot keep their numbers and never displace another pin.

On a fixed Live grid, the bar names waiting pins once per entry, for example `<agent> is pinned with no free live slot; it shows when one is free`. Automatic Live expands to show every pin and issues no such warning. In Live itself, a new pin with no free slot is still refused with `all live slots are pinned`.

When exactly one agent shows on the right, the two panes share the width equally; with two or more on the right, the left agent keeps its 40% column and the others share the rest, as in the Focus split. The widths follow the count as agents start and stop, with no key.

Both splits survive a restart of initech. Restarted from the live split, initech opens in the live split with the same agent on the left and the agents working now on the right; restarted from the plain Focus split (Option+f), it opens in the Focus split with the same agent on the left and every other agent on the right. Either way the second press goes back to the layout you were in before the split. If that agent is no longer in `initech.yaml`, or is hidden, initech opens in the layout underneath instead and logs a warning naming the agent. Leaving a split before the restart opens the layout underneath, as before. A second window starts without a split. In both splits the mouse wheel over a pane on the right does nothing, so the sides never swap; over the agent on the left it scrolls that agent. A click on a right-side pane still moves it to the left.

### Live List Split

Option+Shift+L (or `list` in the command bar) holds the focused agent on the left and shows the working or waiting agents on the right in a grid whose shape no number of agents changes: four boxes across and three rows until you set another. The same agents qualify as in the live focus split: working agents, agents waiting at a permission prompt and pinned agents, a pinned agent leaving while it is suspended, with the same one-change-per-second rule and ten-second hold. They fill the boxes in the Agents panel's order, left to right and top to bottom, so the grid reads like a list. When an agent stops, the agents after it move up a box to close the gap; when one starts, it takes its place in that order. A cell with no agent stays empty.

When more agents are working than there are boxes, the agents already in a box keep it and the others wait; when a box frees, the first waiting agent in the panel's order takes it. A pinned agent always gets a box, and a pin made here is never refused for lack of a live slot, as in the live focus split.

Inside the split, `grid CxR` sets the shape: C columns and R rows, each from 1 to 6. Any other value leaves the grid as it is and the command bar says why. Pressing Option+Shift+L again goes back to the layout you were in before. From the Focus split or the live focus split it keeps the agent on the left, and pressing it again goes back to the layout from before the first split. Option+Shift+F inside it switches to the live focus split on the same agent; Option+f inside it does nothing. Like the other splits it survives a restart with the same agent on the left and the same shape. The mouse wheel over a box on the right does nothing; over the agent on the left it scrolls that agent.

### Second Windows

Setting `window_listen` in `initech.yaml` (for example `window_listen: "127.0.0.1:7500"`) lets window 1 serve more windows; `initech --window 2` opens one. Windows authenticate to window 1 with a token. When `initech.yaml` sets `token`, every window uses it. Otherwise window 1 generates a new token each time it starts and writes it to `.initech/window-token`, readable only by you (mode 0600); a window on the same machine reads it from there, and window 1 removes it when it exits. Window 1 refuses any connection without the right token. Never share or copy that file: whoever holds the token can read every agent's screen and type into it. Start window 1 first; a second window started before it shows "window 1 is not running here" and connects on its own once window 1 is up, including after a restart of window 1.

Every window shows the same agents. An agent that window 1 restarts, starts, wakes or adds keeps working in every window: it appears in each one and streams there, and keys and sends from any window reach the new process, whichever way it was restarted (`initech restart`, `initech start`, the command bar or the `top` overlay). An agent added or restarted while a second window is attached appears there under its own name, and what you type into its pane reaches that agent and no other. If window 1's announcement of a new agent never arrives, the second window shows no pane for it rather than a pane wired to another agent. An agent window 1 removes leaves every window, and a send to it from any window fails with "not found". The agent screen a window or a connected machine can ask for is capped at 300 rows and 1000 columns; a larger request is clamped to that and logged once.

Hiding an agent is one setting for every window, and window 1 keeps it. A hidden agent that works or holds a bead keeps its row in the agents box, marked `[h]`, with its dot; an idle hidden agent with no bead has no row and so no dot. Whenever any agent is hidden, the agents box's last line says how many, how many of them are idle with no bead and which (`+N` for names past the box's width), and the way back: in a second window, `4 hidden, 2 of them idle (eng4, eng5): show them from the main window's Agents panel (Option+a there)`; in window 1, its own Agents panel (Option+a). The idle ones are those `initech status --json` reports idle that hold no bead. In the Agents panel, Space on an agent shows it again. A second window whose agents are all hidden also says so in the middle of the window, with the same count and the same way back.

### Cross-Machine Daemon

`initech serve` runs a headless daemon that another machine's initech connects to. Its token is full access to every agent's terminal on that machine. The first run creates the token, stores it in `.initech/token` (mode 0600) and prints it once, in a snippet to paste into the other machine's `initech.yaml`. Later starts print where the token is stored, never its value, so a daemon run under a supervisor does not write the key into its log on every restart. `initech serve --show-token` prints the token again. `--token` still sets one for a run but is deprecated, and initech never echoes its value. Never use it in a shared shell, because other users can read command lines and shell history.

Once connected, address an agent on the other machine as `host:agent`. `initech send host:agent "..."` and `initech interrupt host:agent` (Escape, or Ctrl+C with `--hard`) act on that machine's agent, never on a local agent of the same name, and report what that machine answered: a send it rejects, or one that fails on the way, prints "not delivered" with the reason and exits non-zero; an interrupt it cannot carry out prints "not interrupted" with the reason, and is never typed as text instead. `initech suspend` and `initech resume` work only on this machine's agents: `host:agent` is refused with "not supported on a remote agent", so run them on that machine. A `host` that names this machine works as a plain agent name. Typing into a remote pane works for every agent on that machine, including agents the daemon started for a pushed configuration or a reload; before v2.30.1 those agents only showed output.

An agent the daemon hosts holds and reports messages the same way a local one does. A message that arrives while a dialog is open waits, and goes once the dialog closes: `initech send host:agent` answers `deferred to host:agent`, as a local send does, and exits 0. A send to a remote agent that is stopped or has exited is refused with the same reason a local one gets; one still starting is held, as a local one is. When a message is held, released, or cannot be delivered (the process exited, a dialog stayed open for 10 minutes, or a withheld Enter ran out of time), the connected initech records the report in its event log under `host:agent`. The daemon logs it too. A report raised while no initech is connected is in the daemon's log only. The agent's running or idle state follows its output: `initech status` on that machine reports it, and a stop gives a busy agent the same grace to finish as a local one gets.

An agent running on the other machine sends with `initech send` like any agent. Every pane `initech serve` starts carries the serve's socket and the agent's own name, including agents your initech pushes to it. A name that machine does not run, such as `super`, goes through the serve to your initech, the one that pushed the sending agent, and the sender hears your initech's answer in the same words as a local send (`delivered to super`, `deferred to super`, `not delivered to super: <why>`). If your initech is not connected, the send is not delivered and says so, and it is not kept to send later. Only an agent the serve started can send this way: any other process on that machine is refused with `only an agent this serve started can send to another machine through it`. `initech send host:agent` there works as before.

A remote agent's pane takes the size of its tile here and resizes with it: a layout change or a terminal resize reaches the agent on the other machine, so its text wraps at the tile's width. A size the other machine refuses or does not answer logs one line, `viewer resize not applied`, in this machine's log. An agent has one terminal size, so two initech windows or machines viewing the same remote agent at different sizes cannot both be right: the last one to resize sets the size, and the other wraps wrong until it resizes or the first leaves. When a viewer leaves, the other machine gives the agent back the size of the viewer that remains. The other machine must run a release that does this; an older one keeps the departed viewer's size until the remaining tile next changes.

A remote's `roles:` list narrows what this initech pushes and shows, never what that machine runs. On connect, this initech starts each listed role there and shows only those agents. It stops only an agent this initech itself pushed there and no longer lists. Every other agent keeps running, untouched, and the log names each one `left running: not pushed by this initech`: one that machine started from its own config, one another initech pushed, and every agent if that machine runs an initech too old to report who pushed what. An agent the list leaves out has no pane here, so `initech send host:agent` and a stop from here answer `agent "<name>" not found on peer "<host>"`; list it to reach it. With no `roles:` list, every agent on that machine is shown, and nothing is pushed or stopped. An initech older than this rule, connecting with a list, still stops what it does not list, so upgrade every initech that shares a machine.

A remote can be added or removed while initech runs, with no restart. Window 1 re-reads `initech.yaml` whenever it changes, once the file has held still for half a second, and applies only its `remotes:` block. A remote added there connects, gets its `roles:` pushed as at start, and its agents appear in the Agents panel as they arrive; one that does not answer shows as connecting and keeps retrying, as at start. A remote removed detaches: its agents leave the panel and the layout, and the event log says `<name> left the remotes (N agents detached; their mail stays on the peer)`. Nothing on that machine is stopped or suspended, and any mail it holds for its agents stays there. A remote whose `addr` or `token` changes is detached and connected again under the same name, the old connection closed before the new one opens; a change to its `roles:` or `root:` takes effect at the next start. A file that does not parse or validate changes nothing: the running remotes stay as they are, and the error, never a value from the file, is logged once. Only window 1 reloads; a `--window` viewer follows window 1.

`initech remote add <name> --addr <host:port>` writes the remote into `initech.yaml`, keeping every other key and comment, and tells window 1 to re-read it at once; `initech remote remove <name>` takes it out the same way. `--roles a,b` is the remote's `roles:` list; without it, nothing is pushed and the remote shows every agent it runs. The token is never taken on the command line: `--token` is refused, because a typed token stays in your shell history and the process list. Pass `--token-file <file>`, a file only you can read (mode 0600, checked on macOS and Linux; read once), or leave it off to be asked for the token at the terminal with nothing echoed; Enter alone, or no terminal to ask on, leaves the remote using the project's `token`. initech never prints the token. With no initech running, the commands still edit the file, and the next start reads it.

### Upgrading with Rigs Running

**The first time you upgrade to a release with window copies, restart every window and `initech serve` right away.** Older processes still depend on the installed file. Removing it while they run can make macOS deny access to files on the Desktop across all rigs.

On macOS each release window, including a second window and `initech serve`, runs from `~/Library/Application Support/initech/versions/<version>-<short hash>/initech`. Windows on the same build share a verified copy. A start removes older copies only when it can take an exclusive lock on them. Each running window holds a shared lock until it exits, even if it crashes. The newest release stays available. Development builds and short commands such as `send`, `peek` and `status` run where they started.

If the copy cannot be made, verified or started, the window keeps running from the installed file. The log and the rig’s super pane receive “this window runs from the installed file; restart it right after an upgrade”. Restart that window immediately after each upgrade. Other running windows still need a restart to use the new version.

`brew upgrade initech` removes `/opt/homebrew/bin/initech` before it builds the new version, so while it runs every agent's `initech send`, `peek` and `deliver` fails, and a hung brew leaves them failing. On a Mac with rigs running, the fleet upgrades through `scripts/release/brew_upgrade_bounded.sh`, not bare `brew upgrade`: brew only downloads and checks the tarball, the script builds the new version beside the old one and runs it to prove it, then renames the link over, so the link never goes away. A second run at the same time refuses. A brew call past its time bound is stopped, and the link stays on the old version. `--prune` also removes old versions from the Cellar, keeping the installed one, the previous one and any a running initech started from. On any other Mac, `brew upgrade initech` is the way to upgrade. A running rig stays on the version it started with until it restarts.

## Key Commands Quick Reference

These are the commands you'll use most. The full list is in the README.

| What you want | How |
|---------------|-----|
| Open command bar | Backtick (`` ` ``) |
| Switch between panes | Alt+Left / Alt+Right, or click |
| Pin or unpin the rig panel | Alt+s, or `panel` |
| Rig panel taller or shorter | Alt+= / Alt+- |
| Full-screen one pane | Alt+1 or `focus <name>` |
| Back to grid | Alt+2, Alt+3, or `grid` |
| Working agents in a fixed grid, panel order | Shift+Alt+L or `list` (then `grid CxR` for its shape) |
| Zoom focused pane | Alt+z |
| Toggle do-not-disturb on the focused pane | Option+h (Alt+h) |
| Ctrl+z in a pane | Ignored: nothing reaches the agent (zoom is Alt+z) |
| See what everyone is doing | `patrol` in command bar |
| Process table (memory, PIDs) | `top` or `ps` |
| Restart a stuck agent | `restart` or `r` |
| Check event history | `log` or `events` |
| Quit | Alt+q or `quit` (requires confirmation) |
| Read what an agent said and ran, from its session | `initech last <agent>` in a shell |
| See the mean context per model call | `initech ctx all --since 1h` in a shell |
| Add or remove another machine, no restart | `initech remote add <name> --addr <host:port>`, `initech remote remove <name>` (Cross-Machine Daemon) |
| Set the list strip at the bottom of your own pane (agents) | `initech strip '<item>' ...`, `--stdin`, `--clear` |
| See what every agent waits for (main window) | Option+T (Alt+t) opens and closes it, or `watches` |
| Hand a wait to initech, with a reason and a deadline (agents) | `initech watch set ... --why '<line>' --until <time>`, `initech watch list [--agent <name> \| --all]`, `initech watch cancel <id>` |

### Suspend and resume

`initech suspend <agent>` parks an idle agent and frees its process. Immediately before parking a Claude pane, both manual and memory-pressure suspension check the job list and the current footer. Either source showing a job prevents suspension. A busy screen lock also prevents suspension if Initech cannot check the footer. A Codex agent whose screen shows background terminals running is refused too: they would end with its process. So is an agent with unsent words in its input box, which would be gone. A refused command exits with an error and leaves the pane running. Wake it with `initech resume <agent>`, a message or a keystroke in its pane. The keystroke only wakes the agent. Queued messages stay with the agent. The `resume` command waits up to 45 seconds for the wake response.

Give each Codex seat its own folder. On wake, Initech asks Codex for the most recently updated interactive CLI conversation in that exact folder and resumes it by ID. It keeps the role’s model, effort, sandbox and approval settings. A newer `codex exec` run, review or subagent does not take over. Codex may ask you to confirm folder access. Initech leaves that question for you.

- If the conversation continues, or Codex reports no conversation in that folder, `resume` exits 0. An empty folder starts a new session.
- If the lookup fails, takes more than five seconds, or Codex exits while resuming, Initech starts a new session and `resume` exits 1. The message reads `<agent> is awake with a new session: its earlier conversation could not be continued (<reason>); re-dispatch its bead`. The seat is already awake. Send it its assignment again. On an automatic wake, super gets the same notice once and the waking message still goes to the seat.
- If Codex stays alive but shows neither a prompt nor a dialog within the 30-second startup wait, Initech leaves it running. The lookup, launch and any fallback share those 30 seconds. The command exits 2 and says `<agent> is awake, but initech could not confirm its conversation came back; peek <agent>`. Use `initech peek <agent>` to check it.

This applies to a direct interactive `codex` command. Wrappers, explicit subcommands and commands that select another working directory keep their own behavior. Restart and whole-rig startup run the configured command, so a plain Codex seat starts fresh. An agent already suspended at shutdown stays parked until it wakes. Claude Code still follows its configured `--continue` setting.

### Sleep by idleness

With `resource.idle_suspend` in `initech.yaml`, an idle agent is suspended by itself. It is the same sleep as `initech suspend`: a message, a keystroke in its pane or `initech resume <agent>` wakes it, its conversation resumes, and messages sent meanwhile arrive in order.

```yaml
resource:
  idle_suspend: 30m
```

The value is a duration of at least `10m`; anything else fails the load with its line. It counts from the next start of the window, needs no `auto_suspend` and changes nothing about it. An agent's time starts when its turn has ended, its input box is empty and nothing runs behind it; a message, a key in its pane, a new entry in its conversation, a wake and the end of do-not-disturb start it anew. A bead in its name does not keep it awake: it waits for somebody, and a message wakes it.

An agent past its time stays awake while one of these holds, and `initech status` names the first: `idle [stays awake: background work]`. An agent with a bead shows the bead's status in place of `idle`.

| Reason | Meaning |
|--------|---------|
| `protected` | Marked with `P` in the Agents panel or by `initech protect <agent>`. |
| `super` | The agent named `super` never sleeps by idleness, protected or not. |
| `in focus` | It is the focused pane. Only the focus in window 1 counts. |
| `in do-not-disturb` | A wake would end its do-not-disturb. |
| `a message not in yet` | A message is held for it, is being typed, or stands unsent in its box. |
| `unsent words in its box` | Its input box holds a draft; it would be gone with the process. |
| `background work` | A shell, monitor, task or subagent, or a Codex background terminal, still runs. It would end with the process and is not started again, so such an agent is never put to sleep. |
| `a timer of its own` | A Claude agent set a cron or a self-paced loop. It does not fire while the agent sleeps. A cron counts until the agent deletes it, also a one-time one that has already fired. |
| `its timers cannot be read`, `its conversation cannot be read`, `its footer cannot be read`, `its processes cannot be read` | A fact that must be known is not. For Codex, the free input box and the rows above it must be in view. |
| `woken again soon, waits until 15:10` | It was woken within the set time after it fell asleep. It then waits twice as long the next time, at most four times as long. |
| `its conversation would not come back` | A Claude command without `--continue` or `--resume`, a Codex command behind a wrapper, or a Codex conversation that is not found. |
| `initech cannot put grok to sleep` | Only Claude Code and Codex agents are put to sleep. |

A watch or a schedule kept by initech needs nothing: it lives in the window, and its line wakes the agent. A watch set with `--hold-if-asleep` keeps its line until the agent wakes, also when idleness put it to sleep. Leave the flag off when the line should wake it. A sleeping agent gives up its place under the machine ceiling: when the Mac is full, a message to it waits until there is room. Agents of `initech serve` are not put to sleep by idleness.

`initech status` shows `suspended, asleep by idleness since 14:02`; every other sleep stays `suspended`. The event log and `initech.log` say who was put to sleep, and once per reason why an agent stays awake. After a restart of the window a sleeping agent reads `suspended`: the reason is not kept.

`initech protect <agent>` keeps an agent from being put to sleep by itself, under memory pressure or by idleness; `--off` takes that away, and without a name it lists who is protected. It is the mark `P` sets in the Agents panel. `initech suspend` still works on a protected agent. An unknown agent or one on another machine exits 1; beside an older initech the command exits 2.

### initech last

`initech last <agent> [-n N]` prints the agent's newest N entries (20 by default, at most 200) from its newest Claude Code session transcript or its Codex, Grok or Antigravity conversation, oldest first, as plain text: each entry is its time, its kind (`agent`, `nelson`, `message from <agent>`, `tool`) and its text; a reply keeps its footer lines, and a tool run is its one line and its input and result, cut to 4 KB. It reads the transcript through the reader the app's conversation route uses, so it prints exactly what the app shows: the same entries left out, and a malformed line skipped and counted in a last line `skipped <n> malformed line`. The transcript is the one the pane list names for the agent, also under a rig reached through a symlink. An agent with no transcript prints `no transcript for <agent>` and exits 1; for an agent whose conversation initech cannot read (OpenCode, or a Codex, Grok or Antigravity agent whose file it cannot find) it says so, names `initech peek <agent>` for its screen, and exits 1; an agent on another machine (`host:agent`, or a pane the list shows as remote) is refused, since only this machine's agents are read; `-n` outside 1 to 200 is refused. A tool result can carry whatever the agent saw, secrets included, so treat the output as you would the agent's pane.

### initech ctx

`initech ctx all --since 1h` shows how many tokens each model call carried on average over the last hour. Choose local agents by name (`eng1,eng2`), quoted glob (`'eng*'`, `'qa*'`) or `all`. This reads the current project's Claude Code transcripts, including earlier sessions and subagent calls. The rig can be stopped. Codex, agy and other non-Claude panes show `not reported`.

Like the pane journal, `ctx` looks for Claude's session folder under both the configured working path and its real path. Claude replaces each character outside `A–Z`, `a–z` and `0–9` with a dash, so `my_rig.v2` becomes `my-rig-v2`. If neither folder exists and the rig has a session record for that agent, `ctx` names the agent on stderr and exits 1 without printing a report. An agent with no recorded session and no folder shows `0 calls`, as does an agent with a folder but no calls in the window.

`--until` defaults to now. Give `--since` a positive duration such as `30m` or `2h` back from that end, or give an absolute time. Either time accepts RFC 3339 or today's local `HH:MM`. For example, `initech ctx 'qa*' --since 09:00 --until 10:00` includes 09:00 and excludes 10:00. The report prints the window and each row's first and last observed calls in UTC.

Each row counts a message ID once, at the time of its last usage record. Context is input plus cache creation plus cache reads. Output tokens are excluded. The mean, latest and peak are in tokens. The group mean divides the total by the number of distinct calls across all selected agents. If two agents share a transcript or one has a copy, the group uses the latest usage for each ID across both agents. Each call carries equal weight regardless of the gap before the next call. A row with `0 calls` shows dashes in the token columns.

Compactions count explicit transcript boundaries. When a marker is missing, a drop from above 10,000 tokens to 10,000 or fewer in the same session file counts as one compaction. A restart never counts as a drop. The command neither compacts agents nor reports cost, quota points or what the context contains.

The first read scans complete lines in each matching file. Later reads resume at the last complete line after checking the file's identity and the bytes at that position. The disposable index under `initech/ctx` in the user cache holds transcript paths, file checks, offsets, timestamps, message ID digests, token counts and compaction markers. The directory is private (0700) and its files are private (0600). A missing, stale or damaged index is rebuilt. The next run removes indexes for deleted transcripts. A read or write failure stops the command with an error and no partial report.

### initech strip

`initech strip '<item>' '<item>' ...` replaces the whole list strip of the pane of the agent that runs it, in the order given; there is no way to set another agent's strip. initech knows the pane by the processes the command runs in, and, when it runs outside them (a Claude Code session moved to the background), by the pane key initech puts in every pane's environment; a call from another rig's or another window's pane is refused, key or no key, with one line and exit 1. `initech strip --stdin` reads one item per non-empty line, and clears the strip when there is none; `initech strip --clear` clears it. Each item is trimmed at its ends, and may be at most 300 characters; a list holds at most 10 items; a tab or newline inside an item is refused. A call with no items and neither flag is refused, so an empty shell variable never wipes a list, and so is a call from outside an agent's pane. A call from a process outside the pane it names is refused too, so only the pane's own agent sets its list. A Codex pane cannot set a strip yet: Codex runs commands outside its pane's processes, so initech cannot tell the call comes from that pane, and the call is refused with a line saying so. Every refusal exits 1 with one line and leaves the list as it was. The list is kept in `.initech/strip.yaml` (mode 0600; `.initech/strip-serve.yaml` on a machine running `initech serve`) and survives a restart of the pane and of the rig; removing the agent removes its list. A file that does not parse, or has another version, is renamed to `strip.yaml.bad-<time>` and no strip shows until one is set again. Nothing else reads the list: `initech status`, `peek` and beads do not show it.

### initech watch

A watch is a wait initech keeps for an agent: a condition, a reason and a deadline. `initech watch set` takes one condition, or none for a plain deadline:

- `--bead <id> --status <status>`: the bead reaches that status, one bd knows.
- `--bead <id> --comment-by <agent>`: a comment on the bead by that author, after the watch was set.
- `--bead <id> --stale` fires when the named bead turns stale, whoever holds it. The command refuses a bead that is already stale.
- `--mine --stale` checks all beads assigned to you at each poll, including assignments you take later. You can set it with no beads. It uses one watch slot. After the watch ID, the command lists any of your beads already stale. They count only if they move and turn stale again.
- `--to <agent> --receipt <id> --delivered`: your held send to that agent, named by the receipt its held line printed, is delivered.
- `--to <agent> --receipt <id> --held-for <duration>`: that send is still held after the duration, which must be shorter than `--until`.

For example, `initech watch set --mine --stale --why 'check progress' --until 2h` watches for the next two hours. The watch uses the rig panel's stale rule. Only an `in_progress` bead can turn stale. A status change, comment or commit on the bead or any descendant restarts the clock. When the stale window elapses, the panel and watches check the bead and its descendants for comments and commits, even after a restart or while the owner is busy. They share the result until the next crossing. The watch fires once, at the first poll that finds a bead that turned stale after you set the watch and by its deadline. One line names all such beads and gives the rig's `beads.stuck_after` window (20 minutes by default). Set the watch again to keep watching.

If a fresh poll shows that no watched bead turned stale by the deadline, the owner gets `watch <id> ended: no watched bead turned stale by <time>`. The list and the watches window show `ended, nothing stale`. Super gets no missed-watch notice. If bd has still not answered ten minutes after the deadline, the usual MISSED notice goes to the owner and super.

If you roll back to a build without stale watches, it keeps waiting watches in the file without checking them. That build reads a saved `ended, nothing stale` result as MISSED and can notify super.

Only a held send has a receipt to name. `--why` is the line you get back: one line, at most 200 characters, written so it makes sense after you have been cleared. `--until` is the deadline in local time: a duration (`45m`, `2h`), a clock time today (`14:30`; a time already past is refused, never moved to tomorrow) or an RFC 3339 time. `--hold-if-asleep` holds the line while you are suspended instead of waking you. `set` prints the watch's id (`w12`); ids are never reused. The owner is the agent whose pane runs the command, worked out from the connection, so `set` and `cancel` run from inside an agent's pane.

Every refusal exits 1 with one line and sets nothing: no `--why`, no `--until`, a deadline already past, a half or double condition (`--bead` without one of `--status`, `--comment-by` or `--stale`, `--mine` without `--stale`, `--stale` without exactly one of `--bead <id>` and `--mine`, `--to` without `--receipt`, both a bead and a send condition), a bead condition in a rig without bd, a bead bd does not know (checked once window 1 has read its beads, seconds after a start), a status that is not a bead status, a bead already in that status, a comment you would write yourself, a send to yourself, no held send with that receipt to that agent, a send that is not yours, a watch over the [per-agent waiting limit](#the-machine-ceiling) (20 by default), the same condition you already wait for, another agent's watch on `cancel`, and running `set` or `cancel` outside an agent's pane (known as for `initech strip`; an agent initech cannot tell is refused with why, never taken for the operator) or in a window that keeps no watches (a second window, `initech serve`). Against an initech without watches, every subcommand prints `older initech running; restart it for watches` and exits 2.

`initech watch list` shows your watches with the id, state, deadline, condition (for a send, `my send to <agent> (<receipt>)`) and reason. It names other agents whose watches share the check and shows `wakes` when the line will wake the owner from suspension.

With [`leads: {eng1: lead1}`](#what-a-trained-fleet-sets), `lead1` can run `initech watch list --agent eng1` before parking `eng1`. The list shows only `eng1`'s watches, with the owner on each row. A lead can read watches only for agents it leads directly. Super and the operator outside any pane can use `--agent <name>` for one local agent or `--all` for the whole rig. Use one flag at a time. If an older window refuses the lead or returns other owners, restart the rig on the updated version.

Only the owner can withdraw a waiting watch with `initech watch cancel <id>`. Cancellation sends nothing. `initech clear` and `initech restart` keep the agent's watches and report how many, for example `kept 2 watches for eng1`.

A send can leave the queue without proof that it went in. A `--delivered` or `--held-for` watch still waiting then ends **MISSED**. The list and the watches window show `missed, unconfirmed` when Initech could not tell what happened, or `missed, unchecked` when the pane has no delivery check. The owner gets one line with the outcome first, for example `MISSED: your send to build ended unconfirmed: no composer visible; peek build (check reply)`. Setting a watch after either outcome gives the same explanation and exits 1. Check the pane before sending again.

A message that stands in the box keeps its receipt held until it goes in or Initech gives up. When it goes in late, the same receipt changes to typed, and a `--delivered` watch still waiting fires then. A watch that already ended never sends a second line.

A watch ends once: FIRED when its condition came true by the deadline, MISSED for a condition other than `--stale` when what initech reads after the deadline shows it did not (while bd cannot be read the watch keeps waiting, until 10 minutes past its deadline: then it is MISSED with `could not tell: bd did not answer since <time>`, super is told, and it is not judged again when bd answers), or at once when the send it watches was withdrawn, dropped, unconfirmed or unchecked, and CANCELLED when you withdraw it. A plain deadline only fires, at the deadline. For a status watch, the time the status came is the time bd last changed the bead (for `closed`, the time it closed), since bd keeps no time for a status change itself: window 1 reads the beads every 10 seconds and fires the watch at the first read that shows the status, but if no read saw it before the deadline (window 1 or bd was down) and the bead was changed again after the deadline, the watch reads MISSED though the status came in time.

Apart from the quiet ending for `--stale`, a watch's ending reaches its owner as one line, `[from initech, watch <id>] FIRED: <why> (<what happened>)` or `MISSED: ...`, with `late: ` before the reason when it ended while initech was down; endings due to one owner together go in one message, one line each. The line is held mail with a receipt, delivered like any message: an owner at its prompt gets it at once; one mid-turn, typing, at a dialog or in do-not-disturb gets it at its next stop; a suspended owner is woken for it, unless the watch was set with `--hold-if-asleep` or the Mac is at its ceiling; an owner whose pane is still starting gets it once the pane is ready, and the line is never refused; an owner that is stopped or has exited keeps it held until it runs again, and initech never starts an agent to deliver a line. An owner no longer in the rig: the line goes to super, naming who set it. An unconfirmed send tells the owner's super once, like other MISSED endings. Unchecked and withdrawn sends skip that alert. When super sets the watch, the owner's line is the only one. A notification still held after 30 minutes tells super once, and a dropped notification tells super why. If the notification itself ends unconfirmed or unchecked, the list shows `line unconfirmed` or `line unchecked`. Initech neither resends it nor alerts super about it. Later proof clears that label. Each line goes out exactly once, including across a stop of window 1 at any point between the ending and the typing.

### The Watches Modal

Option+T (Alt+t), or `watches` in the command bar, opens what every agent waits for, and Option+T closes it again; it opens in the main window only, and a second window says so in one line. Its title line counts the waiting watches, the endings of the last hour that were delivered, sent to super, dropped, unconfirmed, unchecked or cancelled (a missed one included; a held or starting one is listed but not counted), and, in red, the watches that missed their deadline. Two groups follow. **waiting**, nearest deadline first, shows each watch's owner, what it waits for (a bead by its state icon, id and title, as the last bead poll saw it; the id alone when the poll has not), its reason, its age and its deadline (`in 8m`, or `at 12:00 PM` for a watch that waits for a time only). **ended in the last hour** lists the missed watches, then the fired ones, then the cancelled ones, each most recent first: a fired watch has a green check, a missed one is red, and a cancelled one is dim with `×`. A watch that ended with nothing stale has a green check alongside the fired watches and adds nothing to the missed count. An ending still waiting for its line to go out stays in this group whatever its age. The deadline cell shows the notification's state, including `· unconfirmed` or `· unchecked` when delivery is uncertain. Other marks are `· held` (not yet handed, or handed and held, by do-not-disturb, typing, a dialog or sleep), `· starting` (its owner's pane is coming up), `· to super` (its owner was gone) or `· dropped` (initech dropped the held line, which will not arrive; Enter gives the reason). The modal is read-only: ↑↓ move, Enter shows the whole line, the condition, when the watch was set, how it ended and where its line is, and Esc closes the box, then the modal; Option+T closes the modal from the box too. An agent cancels its own watch with `initech watch cancel`.

### The Top Modal

`top` (or `ps`) opens a process table. Press `r` to restart, `k` to kill. Arrow keys to navigate. To protect, pin or hide an agent, use the Agents panel (`P`, `p`, space).

## The iPhone and iPad App

### Blockers

Blockers is one list per running rig, in two kinds.

**Waiting on you** is each rig's beads in `waiting_on_nelson`, read with `bd list` once a minute. An item is the bead's title and drops off when the bead leaves that status. Agents' reply footers are not read for it. Tapping an item opens its assignee's pane.

**Stuck** lists each pane that cannot act, with the reason:
- an open permission prompt, trust prompt, picker, login screen or unknown dialog. Claude Code’s model picker shows `model picker open` or, when only the top fits, `dialog unreadable`.
- waiting at a prompt, or text left unsent in its input box;
- idle while it owns a bead in the rig's working chain that has not moved for the rig's `beads.stuck_after`, one hour by default;
- a QA pane idle while its rig has a bead in `ready_for_qa`, or one in `in_qa` that is unassigned or assigned to it.

A rig with nothing in either kind shows as one quiet row.

The list reloads on every feed event that can change it: a pane state, a waiting item, a stuck pane, the service's `blockers` event, a reset, or a reply in a `super` pane. Other transcript lines do not reload it. The Blockers and Progress buttons on the Panes screen open each view as a sheet; tapping an item opens its pane and closes the sheet. With no rig running it reads "No rig is running."

### Progress

Progress shows the report of `initech progress --json` for each effort in flight in every running rig, as the service last ran it (every five minutes); the view reads it on open, every five minutes after, and on a pull to refresh. Each effort shows the counts the command prints: closed of total and the number closed in the window, beads an engineer worked and beads that were writing or review only, the engineers on it, each bead past open with its stage, owner, `AC n/m` and commits landed, the critical path, the stuck beads, each bead quiet for the rig's `beads.stuck_after` or more with what it waits on, and the beads in `waiting` past that value with the first line of the latest comment. It shows no time at all: no finish time, no estimate, no actual, and no clock time of a close. With no effort in flight it reads "No effort is in flight."

### Pairing and Unlocking

Install the app from TestFlight on the iPhone or iPad. On first open it asks for the pairing code: run `initech app-serve token` on the Mac and scan the QR code it shows, or paste the pairing link it prints (`initech://pair?host=<address>&port=<port>&token=<token>&fp=<fingerprint>`). The app keeps the pairing in the keychain of that device only. It talks to the service over HTTPS and accepts only the certificate whose SHA-256 matches `fp`; any other certificate is refused before a request, and so the token, is sent. A new token issued on the Mac makes the service refuse the old one; on a refused token or certificate the app says which and asks to pair again. A Mac that does not answer reads as that, and home shows no line about pins until the list has loaded. Each request checks the pin itself; a TLS challenge other than the server's certificate gets the system's default handling. When the app ends a connection itself it says why: a certificate that is not the paired one, or a handshake that brought none. A read cancelled because its screen went away or reloaded shows nothing; a pane's conversation is then read once more. Each pin decision and each failed request (its route and the raw error) go to the same device log as shown errors, in the category `service`; never the token.

The app locks behind Face ID (or the device passcode) on every open and every return from the background; a device with neither set stays locked.

Every error the app shows is also written to the device log under the subsystem `co.nmelo.initech`, one category per screen, with the error's domain and code; read it in Console with the device connected, or for a simulator with `xcrun simctl spawn <device> log show --predicate 'subsystem == "co.nmelo.initech"' --last 5m`. An entry never carries the error's words, a pane name, the token or a URL with it, a pane's text, a message body or a bead title. About, at the bottom of home, shows the version, the build number and the commit the build was made from, as `0.1.0 (1) 1a2b3c4`; a build whose commit could not be read shows `unknown` in its place.

### Pushes

On the first open after pairing the app asks once whether it may send notifications; it never asks again, and Settings changes the answer. With notifications allowed, every launch registers the device with the Mac (`PUT /v1/devices`), once per launch, and again if iOS gives the device a new token; unlocking after the app was in the background is the same launch. With notifications off, home shows "Pushes are off" with an Open Settings button, and the app registers nothing. If the Mac refuses the registration, home shows one line with the Mac's words, and the app tries again at the next launch. Pairing again first removes the device from the Mac's list (`DELETE /v1/devices/<token>`, one attempt). An app installed from TestFlight or the App Store gets pushes from a service on Apple's production server, the default; a build installed from Xcode gets them only from a service whose `apns` block says `sandbox`.

A push shows its title, `initech: <rig>`, and one more word: the pane's name for a stuck pane, or the bead's id for a bead that waits on you. The app shows nothing else from a push; a bead's title comes from the Waiting on you list the Mac serves. Tapping a pane's push opens that pane, or home with one line saying the pane is no longer running. Tapping a bead's push opens Blockers at that rig, scrolled to the bead's row while it still waits on you; once it has left that state, the list shows as it stands. Tapping a push with neither opens home. While the app is open, a push for the pane on screen shows no banner and the pane refreshes, as does a bead's push while Blockers is open; any other push shows its banner, and home refreshes.

### Home

Home lists the panes you pinned, in your order, each with the name you gave it, its state (working, idle, waiting at a prompt, pending input, or its banner), its context percentage, the bead it holds and the newest item it has waiting on you, until that item leaves the Blockers list. It updates live from the service's feed. A pinned pane whose rig stopped or that no longer exists stays in the list, greyed. With nothing pinned, home shows one line pointing to Rigs.

**Rigs** lists every running rig with the panes you have not pinned; the pin button pins one. Swipe a pinned row to rename or unpin it; Edit reorders. The pinned list is stored on the Mac, so every paired device shows the same list. On iPad, the pinned list is a sidebar beside the open pane, and Edit and Done leave that pane open at the place you were reading.

### A Pane

A pane opens as its conversation, read from the pane's Claude Code transcript: the agent's replies as text with the footer lines (`▶`) at the bottom of each reply, each tool run as one line that expands on tap, your messages on the right. It opens on the newest entry, and Show older messages at the top reads the next older page, until the transcript's start. At the bottom, the conversation follows new entries; scrolled back, it keeps your place, and a line at the bottom edge says what arrived below ("new below", or "3 new below"). Tapping the line, or scrolling to the bottom, goes to the newest entry and clears it. A message you send always takes you to the bottom. A pane with nothing in its transcript yet says so.

What you type in the box goes into the pane through the send path, as `initech send` would type it, and the message shows the verdict in the send path's own words: delivered, deferred because a dialog is open (it goes when the dialog closes), sent but not confirmed, or not delivered (with why).

Below the box, the key strip sends Enter, Esc, Ctrl-C, `y` or `n` into the pane as a single operator keystroke, and shows the result under it. Delivered means the key reached the pane, not that it did anything: on Claude's numbered permission prompt, Enter says Yes and Esc says No, and `y`, `n` and Ctrl-C do nothing there; `y` and `n` are for Codex approvals and plain yes/no questions. At Claude's folder trust prompt Enter, Esc and Ctrl-C are refused, and the result says why: any of them could end the agent, so that prompt is answered in the pane itself. While the pane is at a dialog or banner, or waiting or pending, its last screen lines show above the input box, so you can read the prompt you are answering, and the strip says which keys act.

### The App Service

The app talks to `initech app-serve`, a service on the Mac. It listens on one address only: this Mac's Tailscale address by default (`--listen tailnet`, the release setting; the address on the interface that also holds Tailscale's `fd7a:115c:a1e0::/48` address, since a `100.64.0.0/10` address alone can be carrier NAT on the LAN), or, with `--listen local-network`, the Mac's private LAN address, for the build phase while Tailscale is stopped. It never listens on all interfaces or on loopback, and with no Tailscale address it does not start; its port is 7392 unless `--port` says otherwise. It finds rigs by scanning each `--projects` folder (by default the folder holding the rig it was started from) for `<folder>/*/initech.yaml`; a rig is running when its initech answers on its socket.

It serves HTTPS only (TLS 1.3) with its own self-signed certificate, `~/.config/initech/app-serve/cert.pem` (key mode 0600), made by the first `initech app-serve token` and kept across re-pairing; the app trusts the service only when its certificate's SHA-256 equals the pin in the pairing link. Every request carries the device token as `Authorization: Bearer <token>`; a request without it or with another one is refused with 401 and no body. `initech app-serve token` issues the token and prints it once, inside the pairing link `initech://pair?host=<address>&port=<port>&token=<token>&fp=<pin>`; only the token's SHA-256 is stored, in `~/.config/initech/app-serve/token.sha256` (mode 0600). The command also draws the link as a QR code for the phone. Issuing a new token takes effect at once, with no restart, and revokes the device paired before; before any token is issued the service runs and refuses every request.

macOS guards `~/Desktop` from programs launchd starts: run that way, the service cannot read rigs under it until it is allowed to. A folder's read has five seconds to answer; one that has not is skipped and reported once, and read again when its read returns, while rigs in the other folders are served. A folder that is refused or missing is reported once with its error. Until the first scan finishes, `/v1/rigs`, `/v1/status` and `/v1/conversation` answer 503 with the error `the rig scan has not finished`, and a poll still going after 30 seconds is logged once. Started from a terminal, the service has the terminal's access. Release binaries for macOS are signed with the operator's Developer ID, under the fixed identifier `com.neblihq.initech` of team K7Z8YKVA8G, and notarised, so macOS asks once whether initech may read the Desktop folder and keeps the answer across upgrades; a build from source is not signed that way, and macOS asks again for each one.

`GET /v1/rigs` lists every rig the scan found and whether it is running. `GET /v1/status` (and `GET /v1/status/<rig>`) gives, for every running rig, the objects `initech status --json` prints on it, including `strip` and `draft` unchanged, each with `screen`: the pane's last 20 screen lines while its banner is set and not `none` or it is waiting or pending, else null. A rig's status is read at most once every five seconds; the service makes no bd or git call on a timer.

`GET /v1/feed` is the change feed, as server-sent events (`id:`, `event:`, `data:` with a JSON object). Every 30 seconds, and no faster, the service reads each running rig's pane list from its initech (no bd or git) and sends a `pane_state` event for each pane whose state or banner changed (`rig`, `pane`, `from`, `to`, `banner`) and a `stuck` event once when a pane comes to a dialog or banner or starts waiting or pending (`rig`, `pane`, `reason`); the first read of a rig only sets what later reads compare against. A subscriber that reconnects with the last id it saw (the `Last-Event-ID` header, or `?since=<id>`) gets every event after it from the last ten minutes; one whose id is older than that, or of an earlier run of the service, gets a `reset` event first and reloads; one with no id starts from now. An idle stream carries a comment line every 15 seconds. A stream ends when its token stops being the current one, within those 15 seconds, so a revoked device stops receiving. Twice a second the service looks at each pane's transcript (a file stat, no bd or git) and sends a `transcript` event (`rig`, `pane`, `message`, in the shape below) for each new message, so a new entry reaches the feed within a second; a pane first seen starts at the end of its transcript. When a pane moves to another conversation, the feed gets what was written in it since then: all of a new one, and none of the history of a resumed one. A `taken_back` event (`rig`, `pane`, `ids`) names messages that are no longer in the conversation of a Claude Code, Grok or Antigravity pane, by the ids the page and the feed gave them, at most 500 in one event. It comes with the message that takes their place: just before it, or within a second after it; for Grok at the rewind itself. An app that does not know the event skips it, and shows the conversation right when the pane is opened anew. A `pane_text` event (`rig`, `pane`, `strip`, `draft`) says that a pane's list strip or the text left unsent in its box changed, on a quiet pane too: both are whole, in the shape `GET /v1/status` gives them, and `null` when not read. While at least one device is on the feed the service asks each rig's window every two seconds whose changed, so a pane has at most one such event in two seconds and the last one holds the latest text; with nobody on the feed it asks nothing. For a window too old to answer, the 30-second read compares them instead. The first answer of a rig only sets what later ones compare against. Neither text is written to a log.

`GET /v1/conversation/<rig>/<pane>` is a pane's conversation, read from the newest Claude Code session transcript of that pane (the file its initech names in the pane list; for an initech too old to name one, the newest under that pane's folder in `~/.claude/projects`), or, for a Codex, Grok or Antigravity agent, from its own conversation, below. An agent of another engine is never given a Claude transcript, though a Claude agent once ran in its folder. It answers one page, `{"session", "messages", "start_reached", "before", "skipped_lines"}`, oldest first: the newest page, or with `?before=<n>` the page before that one, with `?limit=<n>` messages (50 by default, at most 200); paging back with each page's `before` reaches the transcript start, where `start_reached` is true. `before` is a JSON integer on every page, a cursor the app passes back as given; it is 0 on the page that reaches the start, where the app stops paging, since `?before=0` asks for the newest page again. A message is `{"id", "at", "kind", "text"}`: kind `agent` is a reply, with `footer` holding the `▶` lines of its last paragraph; `nelson` is what the operator typed or pasted into the pane, while the agent was mid-turn too; `message` is a message another agent sent, an entry that starts `[from <sender>]`, with `from` holding the sender: any text up to the closing bracket on the entry's first line, at most 160 characters, such as `eng1`, `super of <rig>` or `initech, watch w3` (an entry whose bracket does not close on its first line, or holds nothing or more than that, is the operator's); `tool` is one tool run, whose `text` is its one line (the tool and what it ran on) and whose `tool.detail` is its input and result, cut to 4 KB. `system` is a line of initech's own about the page, and `screen` is the pane's screen as text; both are only on the page of an agent whose conversation initech cannot read, below. These six are every kind the service sends; the app shows an entry of a kind it does not know as plain text and skips one it cannot read, so the rest of the page still shows. Thinking, system reminders, background task notices, slash-command echoes, the compaction summary, subagents' lines and Claude Code's own records are left out, and so is what was taken back in Claude Code: a message withdrawn with Escape before the answer, or the turns a rewind went back over. Claude Code writes nothing down at that moment, so these go when the next message is sent. A message that was only interrupted stays, so does one that was sent and lost, and in doubt a message is shown: always when a Claude Code too old to mark the place wrote it. A malformed line is left out and counted in `skipped_lines`; a pane with no transcript is an empty page at the start. An agent whose conversation initech cannot read (OpenCode, and a Codex, Grok or Antigravity agent whose file it cannot find) has one page of two entries, at the start: `system`, `initech cannot read this agent's conversation. This is its screen at 14:05; open the pane again for a newer one.` with the Mac's time, and `screen`, up to 60 lines of its screen. Both keep the same `id` at every read, and neither is sent on the feed, so the screen is a picture of that minute. With no screen to read there is only the `system` line, which says so.

A Codex agent's conversation is the file its own Codex process holds open, `~/.codex/sessions/<yyyy>/<mm>/<dd>/rollout-<time>-<id>.jsonl`. Its window finds it with one `lsof` for all Codex, Grok and Antigravity agents together (`/proc` on Linux), at most once a minute while nothing changes and again when an agent's state changes; while the file of a running agent is not known, at most every five seconds. It opens a file only by that exact place and name, and never another file of Codex's folder. The page shows what was typed, the replies, each command with its output (as a `Bash` tool run, `not run: declined` when it was refused), each file changed (`Edit`, `Write` for a new one, with what changed), each web search and what it found, each picture looked at, each tool of an MCP server and its answer, and each subagent started; thinking, compaction and Codex's own text are left out, and an entry of a type initech does not know is left out and counted in `skipped_lines`. A subagent's conversation and a headless `codex exec` are never shown as the agent's. A forked conversation goes on into the one it was forked from. Known limits: after `/clear` or `/resume` the page stays on the conversation before until the next message is typed; an agent that has said nothing has an empty page; and a conversation in a `CODEX_HOME` of its own, a compressed or archived one, and every Codex conversation on Windows show the screen. A stopped agent keeps the conversation it had; when its window was restarted since, initech asks Codex for it the first time the conversation is opened, up to five seconds.

A Grok agent's conversation is the folder in which its own Grok process holds `events.jsonl` open, `~/.grok/sessions/<the agent's folder, encoded>/<id>/`, found by the same `lsof`. Initech opens two files of it, `updates.jsonl`, the conversation, and `summary.json`, for its kind and model, and never another file of Grok's folder. The page shows what was typed, the replies and each tool run with its result: commands as `Bash` with their exit code when it is not 0, files as `Read`, `Edit` and `Write`, web searches as `WebSearch` with the addresses found, todo lists as `TodoWrite`, subagents as `Agent`, and any other tool under Grok's own name for it. A refused command says so, and one stopped before its result reads `cut off`. Thinking, plans, hooks and compaction are left out, and so are the turns a `/rewind` took back. A forked conversation holds all of the one it came from. A subagent's conversation is never shown as the agent's. Known limits: after `/resume` the page stays on the conversation before until the next message is typed; an agent that has said nothing has an empty page; a conversation in a `GROK_HOME` of its own or with an id chosen by whoever started it, and every Grok conversation on Windows, show the screen; and a stopped agent keeps the conversation it had until its window is restarted, and shows the screen after that.

An Antigravity (`agy`) agent's conversation is the one whose lock, `~/.gemini/antigravity-cli/presence/<id>.lock`, its own process holds, found by the same `lsof`. Initech opens one file of it, `brain/<id>/.system_generated/logs/transcript_full.jsonl`, and never another file of that folder, where the sign-in and the prompts of every project lie too. The page shows what was typed, the replies and each tool run with its result: commands as `Bash`, files as `Read`, `Edit` and `Write`, web searches as `WebSearch`, subagents as `Agent`, and any other tool under agy's own name for it. A refused command shows agy's words for it, and a stopped one reads `cut off`. Notes the system gives the agent and the summary of a compaction are left out. agy marks no rewind, so the page shows the turns it took back until the next message is sent, and then leaves them out. After `/clear` and `/resume` the page follows without waiting for a message, within about a minute. An agent that has said nothing has an empty page, and a subagent's conversation is never shown as the agent's. A conversation under another home folder and every one on Windows show the screen; a stopped agent keeps the conversation it had until its window is restarted, and shows the screen after that.

`GET /v1/blockers` is the list the Blockers view shows, per running rig: `{"rig", "waiting": [{"bead", "pane", "text", "recommendation"}], "stuck": [{"pane", "reason"}], "quiet"}`. A waiting entry is a bead in `waiting_on_nelson`: `bead` is its id, `pane` its assignee, `text` its title, and `recommendation` is empty. The service reads `bd list --status waiting_on_nelson --json` in each running rig once a minute: one bd call per rig, and its only timed bd call besides the five-minute progress run. A stuck entry comes from the last pane read. Each read that changes the list sends a `blockers` event carrying it. A bead newly in the status sends a `waiting_item` event, `{"rig", "bead", "title", "pane", "text"}`; the first read after the service starts only sets what later reads compare against.

`GET /v1/progress` is the latest progress run, a list of the objects `initech progress --json` prints, one per running rig and effort with a bead in progress (`in_progress`, `ready_for_qa` or `in_qa`) or in `waiting`, `[]` before the first run; it never starts a read. The service reads it every five minutes, the first time when it starts, over six hours of commits and closes. All of a rig's reports in a run come from one read of its beads and their comments, so a rig whose beads cannot be read has none in that run. Reports for different efforts share the progress command’s saved commits and CI run checks. `GET /v1/progress/<rig>` is that rig's part of the run; with `?prefix=<p>` it is one report, read on request at most once every five seconds when the run did not include it.

`PUT /v1/devices` with `{"token": "<hex APNs device token>"}` registers a device for pushes and answers `{"devices": <count>}`; the app sends it on every launch, and a token already registered changes nothing. `DELETE /v1/devices/<token>` removes one; an unknown token is 404. The set is stored in `~/.config/initech/app-serve/devices.json` (mode 0600) as `{"devices": [{"token", "added"}]}`, at most 10 devices. A token that is not hex or is over 200 characters, an eleventh device, or a body with any other field is refused with 400 `{"verdict": "refused", "words"}`, and the stored set stands.

**Pushes.** The service sends Apple pushes to every registered device: one when a bead enters `waiting_on_nelson` in a running rig, at the next once-a-minute bd read, and one when a pane gets stuck (a dialog or banner, waiting, or pending). A bead pushes again only after it leaves the status and comes back; a pane only after it has recovered and gets stuck again; a recovery pushes nothing. A push carries the title `initech: <rig>` and, as its body, the bead id or the pane name, nothing else: never a bead's title, a message or any transcript text. A restart pushes nothing for what is already there: the first read of a rig after the service starts is its baseline, so a bead already waiting and a pane already stuck are not pushed until they leave and come back. Quiet beads are listed in the app and never pushed. The settings are the `apns` block of whichever rig's `initech.yaml` holds one (`key_path`, `key_id`, `team_id`, `topic`, and `environment`, which is `production` unless it says `sandbox`); the key at `key_path` must be mode 0600. With no block, two rigs holding different blocks, or a key that cannot be used, the service says so in one line and looks again after every poll, so a rig it could not read at first (a folder waiting on a macOS permission) turns pushes on as soon as a poll reads it; it then says once where pushes go. Nothing that happened while pushes were off is pushed, and once on, pushes keep their settings until the next start. Apple rejecting a device (410, or 400 `BadDeviceToken`) unregisters it, logged once. Any other failure is logged once an hour per device and never retried. With no device registered nothing is sent, and that is logged once an hour.

`GET /v1/pins` is the pinned list, `[{"rig", "pane", "name", "order"}]` in `order`, `[]` when nothing is pinned; `PUT /v1/pins` with the whole list replaces it. Both answer with an `ETag` header, the version of the list, and `Cache-Control: no-store`. A `PUT` with that version in an `If-Match` header is stored only while the list is still that one; otherwise it is refused with 412, `{"error": "the pins changed on another device; read them again"}`, and the stored list stands, so a save made from an old copy never erases a pin made on another device. A `PUT` without `If-Match`, as an app that knows no versions sends it, always replaces the list. The version is a digest of the list, the same after a restart of the service. The list is stored on the Mac, in `~/.config/initech/app-serve/pins.json` (mode 0600), so every paired device shows the same one. A list with a pin missing its rig or pane, the same pane twice, a name over 80 characters, more than 200 pins or a field the service does not know is refused with 400, and the stored list stands.

`POST /v1/keys/<rig>/<pane>` takes one operator key. Send `{"key": "enter"}` or choose `esc`, `ctrl-c`, `y` or `n`. A key can answer an open dialog and passes through do-not-disturb. A suspended pane stays parked and refuses the key. On Claude's numbered permission prompt, Enter chooses Yes and Esc chooses No. At Claude's folder trust prompt the app refuses Enter, Esc and Ctrl-C. The keys `y` and `n` reach that prompt and have no effect.

HTTP 200 returns `{"verdict": ..., "words": ...}` with `delivered` or `not_delivered` and the result line. For example, Enter at the default folder trust selection returns `not_delivered` with `not delivered to <pane>: the folder trust prompt is up and Enter would choose No, exit; open the pane to answer it`. Requests rejected before a key is attempted return `{"verdict": "refused", "words": ...}`. HTTP 400 means the key is outside the app's five names or the body is not a JSON object. HTTP 404 means the rig is down or has no such pane.

`POST /v1/send/<rig>/<pane>` with `{"text": "..."}` types the message into the pane exactly as `initech send` does, as you, and presses Enter once (`"enter": false` leaves it in the box, as `--no-enter`). The answer carries the send's line, word for word, and its verdict: `delivered`, also when the agent took the message into its running task; `held` while initech or the agent's own queue still has it; `deferred` when a dialog is open (the message waits and goes in when it closes); `unchecked` or `unconfirmed` when initech could not tell; `not_delivered`, which includes a slash command to a Claude Code pane that would paste rather than run (longer than 800 characters, or more than 3 lines), refused with the words `initech send` prints. Do-not-disturb does not hold it: the companion signs in as you. An empty text is refused with 400 and nothing is sent.

`initech app-serve install` runs the service under launchd, which is its watchdog: it starts the service at login and ten seconds after it dies. It writes `~/Library/LaunchAgents/com.initech.app-serve.plist` and starts it with `launchctl bootstrap` in your login session; stdout and stderr go to `~/Library/Logs/initech/app-serve.log`, which is not rotated. The log is readable by its owner alone: install creates it 0600 in a 0700 folder before launchd starts the job, and the service sets it back to 0600 when it starts if it finds it wider, saying so in the log once. The job runs a copy of the binary at one fixed path, `~/Library/Application Support/initech/app-serve/initech` (0755, in a 0700 folder), kept current by the service itself and by initech's first run of each new release; it is also the stable path for your own launchd jobs (see A Stable initech Path for launchd Jobs). Install makes it from the file the path you ran resolves to (found through PATH when you ran it by name), checks it is byte-identical and, for a signed build, that it verifies and carries the same identifier and team, and keeps the path you ran in the job as `--source`. A source it cannot read or a copy that does not check out refuses the install with the reason, and nothing else is written. macOS keys the Desktop grant to a program by its real path, and a Homebrew build's real path names its version, so the copy is what lets the grant be given once: the release that first moves the job to the copy asks once more, and no upgrade after it asks again. When an upgrade moves `--source` to a new build, the service notices within a minute, copies and checks the new build over its copy (the path holds the old build or the new, never neither), says so in the log in one line naming the old and new build, lets requests in flight finish for up to five seconds and exits, and launchd starts the new build ten seconds later, and pushes nothing for a bead already waiting or a pane already stuck. A copy that fails is logged once, the service keeps running the build it has and tries again each minute, and `--notify` hears of it at most once an hour. A copy found behind `--source` at start (an upgrade while the service was not running) is replaced at the first minute the same way. Started by its own path rather than a link (a dev build), it says once at start that an upgrade does not restart it. It carries the `--listen`, `--port`, `--projects` and `--notify` you give, and your shell's `PATH`, since launchd's own has no `/opt/homebrew/bin` and the service runs `bd`; a tool that moves later needs `install` again. launchd starts jobs in `/`, so `--projects` defaults, at install time, to the folder holding the rig you are in, and is written out in full; with no rig found and no `--projects`, with `PATH` unset, or with no token issued yet (`run initech app-serve token first`), nothing is written. `--listen tailnet` is not refused while Tailscale is stopped: with no tailnet address the service stays up and waits for one, trying again after 2 seconds and doubling the wait up to a minute, and listens on nothing meanwhile, never on another address. The log gets one line when the wait starts (`no tailnet address on this Mac; waiting for Tailscale`) and the `listening on` line when it binds, nothing per try, and `--notify` hears of the wait at most once an hour. The same wait follows when the tailnet address goes away while the service runs: the connections open on it end, and the service binds again in the same process when the address returns. While it waits, the app cannot reach the Mac. Running it again with the same settings looks once whether launchd has the job: loaded, it prints `already installed` and changes nothing; not loaded, it starts the job it finds. New settings stop the old job and wait, up to ten seconds, for launchd to let it go before starting the new one; a job still loaded after that is named with the command to stop it, and the new one is not started. If starting the job fails, the job file and the copy stay, the message says the service is not running and gives the `launchctl bootstrap` command to run by hand, and `initech app-serve install` again starts it too. `initech app-serve uninstall` stops the service and removes the job and its copy, keeping the token, the certificate and the log; with nothing installed it says so.

`install` warns when `--projects`, the binary or a `PATH` entry is under `~/Desktop`, `~/Documents` or `~/Downloads`, the folders macOS guards for launchd jobs, and goes on. Install the unit from a signed release: the first time the service reads a rig under one of those folders, macOS shows its dialog once, and once it is answered Yes, later releases keep the access. A rig folder that does not answer, is refused or is missing is also sent to `--notify` as `initech app-serve cannot read <folder>: <why>`; the macOS reason is added only for a folder under one of those three.

`--notify <command>` runs after an unclean exit (a crash, or `kill -9`) with one argument, `initech app-serve restarted after an unclean exit`, bounded at ten seconds; if it fails, the log says so once and the service still starts. It runs at most once an hour for each kind of message, so a crash loop does not repeat the restart notice and that notice never silences a folder notice; the log records every restart. It runs with the `PATH` written at install. A plain `kill`, a logout and `uninstall` are clean exits and notify nothing, though launchd starts a killed service again. The marker of a run in progress is `~/.config/initech/app-serve/running`, written once the service is listening; neither it, the notify lines nor the log holds the token. A dev build under launchd has no `--allow-dev-delivery`, so its send and key routes refuse.

`initech app-serve token` prints the pairing link once as text and as a QR code of the same link in half-block characters, black on white whatever the terminal's colours, at most 57 columns wide: widen the pane if it wraps.

### A Stable initech Path for launchd Jobs

A launchd job of yours that runs initech (a watcher that runs `initech status`, `initech send` or `initech peek` on a timer) runs it from `~/Library/Application Support/initech/app-serve/initech`, not from `/opt/homebrew/bin/initech`. macOS keys a privacy grant such as the Desktop folder to a program that is not an app bundle by its real path, with a requirement on its signing identity. The Homebrew link resolves to a path that names the version, so a job run through it is a new program to macOS at every upgrade and asks again. The path above never changes, so the grant is given once and holds across upgrades.

initech keeps that file current itself. On the first run of a new release build through the Homebrew link, any initech command copies the build there, checks the copy (the same bytes and, for a signed build, a signature that verifies with the same identifier and team as the copy already there), and renames it into place, so the path always holds a whole build. A stamp beside it, `version-<X.Y.Z>`, records the version, so every later run costs one look at that stamp and nothing else. The app service, when installed, runs from the same file and refreshes it too when it sees a new build; the two never write it at the same moment. A dev build, a build run by its own path, and the copy itself never write it. A refresh that fails keeps the build already there and writes one line to `refresh.log` in the same folder, never to the command's own output; the next run tries again.

To point a job at it, make the first entry of its `ProgramArguments` that path, or call that path from the job's script instead of `initech` on `PATH`. The first run of the job after the change asks for the grant once; after that, no upgrade asks again. `initech app-serve uninstall` removes the file and its folder; the next initech command run through the link puts it back at the same path, and its grant still holds. A copy deleted by hand, with its stamp left beside it, comes back at the next release or with `initech app-serve install`.

## Configuration

Rig settings live in `initech.yaml` at the project root and are read at startup. The [machine ceiling and watch limit](#the-machine-ceiling) live in `machine.yaml`.

### Agent types and Grok Build

Initech runs Claude Code by default. It also supports Codex, OpenCode and generic commands. Antigravity (`agy`) and Grok Build (`grok`) have their own screen readers under the generic type.

```yaml
role_overrides:
  builder:
    command: [grok, --continue]
```

Use the exact executable name `grok` or `grok.exe`, with or without a path. To set environment variables, use `command: [env, "LANG=C", grok, --continue]`. Initech looks past leading `NAME=value` assignments. A wrapper named `my-grok-wrapper` or a command with `grok` as an argument does not select the reader. An explicit `agent_type` wins. Omit it or set it to `generic` for Grok.

An older Initech without this reader accepts the same command. With the type omitted it applies Claude Code checks and may report an unconfirmed send even when Grok took it. With `agent_type: generic` it sends without checking delivery. Neither configuration protects Grok's folder trust prompt or reads its context on that version.

### High-context reminder

`dispatch_context_warn_percent: 80` turns on the reminder described under Dispatching with assign: a new bead for an agent at or above 80% context tells the dispatcher to clear or restart it first. It takes a whole number from 1 to 100; 0 or no key leaves it off. Any other value (over 100, negative, a fraction, a word) fails the config load with one line naming the key and the value.

### Typing hold

When an agent sends a message to a pane you are typing in, the message waits until you pause,
so your draft is not stashed and restored mid-word. A message that submits first types the stash
key (Ctrl+S) to keep your draft, and the stash key is typed only into a terminal in raw mode, as
Claude Code's is: a pane in cooked mode (a shell, or an agent still starting) gets the message
without it, because there Ctrl+S stops the pane's output. While a message waits, the pane's ribbon
shows a ✉ mark. Messages to the same pane go one after another, in the order they arrived.
The sender's `initech send` returns once the message is actually delivered.

| Key | Default | Meaning |
|-----|---------|---------|
| `typing_hold_quiet_s` | `4` | Seconds without typing in that pane before a waiting message goes. `0` skips this pause. |
| `typing_hold_max_s` | `30` | The longest a message waits; then it goes even if you are still typing. Must be at least `typing_hold_quiet_s`. |

```yaml
typing_hold_quiet_s: 3
typing_hold_max_s: 20
```

A value that is negative, not a whole number, or a max below the quiet time is ignored: that
key uses its default (a max below the quiet time becomes the quiet time if the default is still
shorter) and the log names the key and the value. Your own pastes never wait for a typing pause.

While Initech types a message into a pane, your keys and pastes from any window or the app
wait for that message. Once Initech confirms Enter or the send ends for any other reason,
including failure, your input follows in the order it arrived. This includes Esc, Ctrl+C,
Enter, Shift+Enter, clicks, wheel events and focus reports. Other panes stay responsive.
Keys and pastes count as typing as soon as they arrive, so the next message waits for your
next pause. Mouse and focus events do not count as typing. Even with `typing_hold_quiet_s`
set to zero, your input waits during the send itself. When replaying a standalone Esc,
Initech waits 120 ms before the next key so the two keys stay separate. For example,
Esc followed by `b` would otherwise become Alt+B. An intentional Alt+B stays one shortcut.

In a Codex pane, Initech keeps Enter at least 350 ms behind the last text it replays.
If you press Enter 100 ms after that text reaches Codex, it waits the remaining 250 ms.
Other keys go through as usual. This lets Enter submit your words instead of adding a
line to a paste. A line break inside a paste stays part of the paste.

In Claude Code, if the message never appears in the box, Initech withholds Enter and releases
your input after waiting 1.5 seconds for the text, up to 4.5 seconds under load. Once your
keys reach the pane, a later redraw of that message cannot trigger the withheld Enter.
If the text appears in time, Initech allows 0.5 seconds for the paste to finish, then up to
1 second to confirm each Enter (at most two attempts). The first 0.2 seconds after Enter
allow a stashed draft to return before your keys follow it.

For Codex, Antigravity and Grok Build, Initech waits up to 1 second for the pasted text
to appear, then up to 1 second to confirm Enter. Codex can retry Enter once, with another
1 second to confirm it. If an Antigravity paste opens its slash menu, Initech allows up
to 1 second for the menu to close and another second to confirm removal of the draft.
Each stalled send write has its own 2-second limit.

For a send to an agent on another machine, the sending machine sizes its wait from its own
`typing_hold_max_s`, so give both machines the same value.

### Do-not-disturb

Press Option+h (Alt+h) to hold messages for the focused pane until you turn the hold off.
In a split the key acts on the focused side. It also works on a suspended pane without
waking it. The command bar shows `dnd on, until off` for one second. Press the key again
to release held messages for delivery in arrival order, just as `initech dnd off` does.
The bar shows `dnd off, N held released`, or `dnd off` when the queue held none.
For a pane owned by another window or machine, run `initech dnd` there.

An agent in the middle of a step can run `initech dnd on` in its own pane. Until its turn
ends (the pane stops running), or it runs `initech dnd off`, messages other agents send it wait in the pane's message queue instead of
being typed into its input box, and each sender sees
`held: <agent> is in do-not-disturb (<age>, <N> messages ahead) (receipt <id>)` with exit 0: how long the
agent has been in it (45s, 12m, 1h) and how many messages wait ahead of this one. `initech
status` shows `dnd <age>` after the agent's state, and so does the `initech patrol` header, with how it ends when it does not end at turn end: `dnd 12m until off`, or `dnd 12m until 15:30` for a timer;
`initech deliver` and `initech assign` print the held line and succeed. On screen, the pane's ribbon carries `dnd` after the agent's name, after the held-mail mark when there is one, and `dnd (N)` while it holds N messages: everything do-not-disturb holds back from the pane, the agent's own queued messages included, the same number `initech status` reports as `queued_count` and a held send counts as `N messages ahead`; mail held while you type keeps its own mark and is not counted. A narrow tile drops the word before the number (`(3)`), and only then shortens the badge, to keep the mark visible. The Agents overlay row reads `· dnd <age>` after the state word and the held count (`idle · 2 held · dnd 5m`); the agent stays in the column its state puts it in. Both go at the next draw once do-not-disturb ends. `dnd off` delivers them in the order they arrived, one at a time, through the
normal path. `initech dnd on --for 30m` holds through the end of the turn until the timer runs
out instead; a timer can be any length. `initech dnd on --until-off` holds through every turn end, with no timer, until `initech dnd off` (or super breaks it); `--for` and `--until-off` together is an error. A second `dnd on` never shortens a hold in force: a plain one keeps a timer or an until-off, `--for` replaces either with its timer, and `--until-off` replaces a timer; the reply names what is in force (until your turn ends, until <time>, or until off). Against a running initech too old to know `--until-off`, or one that caps `--for` at an hour, the command prints one line saying so and when the hold will really end. If a held message cannot be delivered, the event log shows how long it waited. The held-mail limit (below) refuses a new one with how the hold ends: `send again after its turn ends`, `after do-not-disturb ends at 15:30`, or `after initech dnd off`.

Every `initech send` to the pane is held, whether or not it runs inside a pane, and so are the reports `initech assign` and `initech deliver` send: a script in a plain shell, such as a commit watcher, waits like an agent, with the same held line, queue, limit and release. What goes straight in is your own hand: typing and pastes into the pane, and a send from the web companion, which signs in as you. To break through on purpose, run `initech send --urgent` from super or from a terminal outside any pane: it goes straight in and leaves `urgent from super broke do-not-disturb on <agent>` (or `urgent from outside a pane ...`) in the log and the event log; `--urgent` from any other agent is refused. A message initech sends itself, `[from initech] ...`, goes to super through the same path and is held like any agent's message. Do-not-disturb trusts the sender's word, which is `INITECH_AGENT`: an agent that clears it reads as you. It is a courtesy between agents, not a security wall. To take a pane out yourself, run
`initech dnd --agent <agent> off`. The flag itself is not saved: restarting initech, restarting the agent or waking a suspended one clears it. The messages it held are kept across a restart of initech (see Held mail across a restart). An initech
started before this command existed answers `older initech running; restart it for
do-not-disturb` (exit 2).

An agent reads and clears what is held for its own pane without ending do-not-disturb. `initech dnd list` shows
every held message whole, oldest first, with its sender, its time, what it waits for and its receipt; the last line
is the command that clears just these. `initech dnd clear --through <receipt>` clears everything in that list up to
the receipt named, `initech dnd clear <receipt> [<receipt>...]` only what it names. The answer is
`cleared <N> messages for <agent>, not typed; <M> still held; do-not-disturb stays on`. A cleared message is never
typed, also not after a restart. Only a message the agent's list has shown can be cleared: one that came after it
stays held, and after a restart the list has to be read again. When one of the messages named cannot be cleared, or
the held file cannot be written, nothing is cleared, and one line says why (exit 1). A message being typed at that
moment is shown, marked `being typed, cannot be cleared`. The messages a Codex or Antigravity agent has queued
itself are not in the list. Both commands work on the caller's own pane only, by `INITECH_AGENT`, without `--agent`,
and in the running initech only: a restart ends do-not-disturb and types what is still held, so clear first. An
older initech answers `older initech running; it knows dnd list and clear after a restart, and a restart types what
is held` (exit 2).

The sender of a cleared message gets no line, because the agent has read it whole in its list. If he asks with
`--withdraw`, or a watch of his waits for the message, he is told `<agent> read it in its held list and cleared it
at <time>; it was not typed`. The same words sent again are a new message. A watch line cleared this way counts as
delivered.


### The held-mail limit

An agent holds at most 500 messages, or 1 MiB of message text, whichever comes first, across all local holds, including do-not-disturb, suspension, an open dialog, a pane that is not reading input, and messages sent with `--after`. At the limit a new message is refused and nothing it holds is dropped: the sender gets one line, `not delivered to <agent>: <agent> is holding 500 messages (its limit); do not retry in a loop: send again after <when>` (or `1 MiB of messages`), and exit 1. `<when>` is `it resumes` for a suspended agent, `its dialog closes`, `it reads its input again`, or how its do-not-disturb ends. Nothing in initech retries a refused message. A send that wakes a suspended agent answers once the agent is up, `queued for <agent>, woken: delivered in order now that it is up (<N> ahead)` with exit 0, and the messages ahead of it, then it, are typed after the answer, so no send waits on the length of a queue.

### Held mail across a restart

A held message, including a Codex, agy or Grok Build message held with `--after`, survives a restart of window 1, an upgrade's stop and start, and a crash. Window 1 writes every held message to `.initech/held.yaml` (readable only by you, 0600) whenever a queue changes, and reads it back at start before it takes a new send: each message goes back to its agent in the order it arrived, ahead of anything new. Do-not-disturb does not survive the restart, so its messages are delivered as `initech dnd off` delivers them; a suspended agent's messages wait for its wake; dialog messages wait for the dialog, their ten minutes counted from the restart; a message held for a Codex, agy or Grok Build draft gets its five minutes counted from the restart. A Codex pane that never shows its composer gets one minute from the time the pane starts. `initech serve` keeps its own file, `.initech/held-serve.yaml`. The log names counts and agents, never a message's words.

When initech cannot keep a message it says so, never silently. A message that was being typed when initech stopped is not typed again; its sender gets `[from initech] the message to <agent> held since <time> may or may not have arrived`. A message to an agent that no longer exists: `held message to <agent> since <time> was not delivered: <agent> no longer exists`. More held for one agent than the held-mail limit takes: the oldest are kept and the sender of each other one is told `held message to <agent> since <time> was not delivered: <agent> is holding 500 messages (its limit); do not retry in a loop: send again after it has typed what it holds` (or `1 MiB of messages`). A held file that does not parse is renamed to `held.yaml.bad-<time>`, never deleted, and super is told. If the file cannot be written (disk full, permissions), the log says so once, and when window 1 exits it prints one line per agent with held mail, its count and senders, that could not be kept. Lines owed to an agent go to its pane through the send path; yours appear as a notice in window 1; anyone else's go to super. An older initech does not read the file: after a downgrade, held mail is lost as it was before, and the file waits for the next newer start.
### Watches across a restart

Window 1 keeps every watch in `.initech/watches.yaml` (readable only by you, 0600), written whole on every change and read at start before the first bead poll; a second window and `initech serve` keep none. A watch stays waiting across a restart of its agent's pane and of window 1: clearing or restarting a pane never removes its watches. An ending that came while window 1 was down (a deadline that passed, or a condition that became true) is marked late at the next start.

An agent can hold 20 waiting watches by default. The [machine setting `watches.max_waiting_per_owner`](#the-machine-ceiling) changes that limit for each agent. Ended watches do not count. A reason is one line of at most 200 characters. An ended watch stays listed for one hour from delivery or cancellation. For a line sent to super, dropped, unconfirmed or unchecked, the hour starts when Initech handed it off.

A restart preserves the watch's recorded outcome. Completed send receipts live in memory. A watch still waiting on a receipt that is missing after restart ends MISSED at its deadline and asks you to peek at the pane. An older Initech reads an uncertain notification as dropped and leaves it alone. Its watch list can still show `delivered` in the condition column for a missed watch. That word names what the watch waited for. The state remains `missed`. An older peer can still report an unconfirmed send as typed. A newer window cannot recover proof from that answer.

Every ending is written to the file before its line goes out, so a crash neither loses an ending nor delivers it twice; while the file cannot be written, endings wait, and after five minutes the rig's super is told once, naming the file. A file that does not parse, has another version, or holds a malformed watch is set aside as `watches.yaml.bad-<time>`, never deleted, super is told in one line, and window 1 starts with no watches. A watch whose condition this initech does not know is kept and listed, and never ends by a guess.

### Damaged state files

Window 1 keeps the rig's state in `.initech/`: the layout, the agents that are hidden, protected, suspended or pinned, which window shows which group, and the list strips. Each is written whole, and a newer save is never replaced by an older one. When one of these files does not parse, window 1 renames it `<name>.bad-<time>` (kept, never deleted), writes one log line naming it, and starts that part empty: the layout on its defaults, nothing hidden, every group in window 1, no strips. The pane key (`.initech/pane-key`, a secret never printed) is replaced with a new one, so agent sessions already moved to Claude Code's background need a restart to be known by key again. A layout file with one bad field is repaired instead and keeps the rest. A file window 1 cannot read at all, or cannot move aside, stays where it is, and that part refuses changes until the file is fixed or removed. A second window, or another initech on a shared machine, leaves a damaged file in place and refuses changes until window 1 starts. Watches and held mail keep their own rules: watches refuse to overwrite a file they cannot set aside, and held mail reports each message it could not keep.

### Schedules

A rig keeps its own schedule, and window 1 runs it whenever the rig is up: through restarts, and after the agent session that added a job has ended. A job delivers a message, or the output of a one-line command, to one pane. It can run once on a local date, repeat at a time of day or run on an interval.

| Command | What it does |
|---------|--------------|
| `initech cron add --to <pane> --at "YYYY-MM-DD HH:MM" --message "<text>"` | Runs once at that local date and time. Use a future minute on the rig's clock. |
| `initech cron add --to <pane> --at 09:30 --message "<text>"` | A job at a time of day. After the time, add `weekdays`, `weekends` or days like `mon,thu` (`--at "09:30 weekdays"`); without one it runs daily. |
| `initech cron add --to <pane> --every 15m --command "<line>"` | A job on an interval of a minute or more. |
| `initech cron add --to <pane> --every 5m --command "<line>" --quiet` | A quiet command job: a run that finds nothing delivers nothing (below). `--quiet` goes with `--command` only; with `--message` it is refused. |
| `initech cron list` | Every job: its owner, id, pane, when, next run, last run and what it does. A quiet job reads `quiet command: <line>`. |
| `initech cron remove <id>` | Removes a job. An agent removes its own; super removes any. |

`add` and `remove` run inside an agent's pane: initech works out the agent from the pane the command runs in, as for `initech strip` (its processes, or its pane key for a background session), so a job's owner is the agent that added it and only that agent, or super, can remove it. Outside an agent's pane, and on Windows, they are refused. A job of an agent that has since left stays listed and runs until super removes it.

For a one-shot, put the date and time in the same quoted argument. The same format works with `--command`. Window 1 uses the rig's local time at add and saves that instant. Changing time zones later does not move the send. In `cron list`, WHEN keeps the local time you entered and NEXT shows the time in the current zone. If the clocks go back, the first occurrence of a repeated minute counts. A minute skipped when the clocks go forward, the current minute and any past minute are refused with one line on stderr and exit 1, even with `--run-late`.

A restart before the scheduled minute leaves the job pending. If a one-shot is more than 15 minutes late, window 1 skips it unless you added `--run-late`. It logs the skip once and tells the owner, for example, `schedule o1 to qa1: not sent, 16m late, allowed 15m`. If the owner is gone or is not running, super gets the line instead.

`cron list` includes pending one-shots (`o1`, `o2`, …) alongside recurring jobs (`s1`, `s2`, …). Before sending, window 1 saves the recurring job's run time or removes the one-shot. If it cannot save the claim, it sends nothing. A skipped one-shot also leaves the list.

Read the last result of a recurring job in `cron list` and the result of a completed one-shot in `initech.log`. If a command failed, its result appears beside the delivery outcome.

| Result | What happened and who hears about it |
|--------|---------------------------------------|
| `delivered` | The agent accepted the message, took it into a running task or put it in its own queue. |
| `held: <reason>` | The send path holds the message. Nobody gets a warning now. If delivery later fails, the owner gets the usual report. |
| `not confirmed: <reason>` | The message may have arrived or may still be in the input box. The owner gets one line with the job, target, send time and reason. If the owner is the target, is gone or is not running, super gets the line instead. |
| `sent, no delivery check` | This agent type has no delivery check. Nobody gets a warning. |
| `not delivered: <reason>` | Super hears why. A one-shot also warns its owner. |

After an unconfirmed send, use `initech peek <agent>` before sending the message again. A recurring job warns once until a run confirms delivery, even across restarts. Each unconfirmed one-shot warns independently. When the send path withholds Enter, its later report is the only notice.

If the rig stops after claiming a one-shot and before recording its outcome, the next start logs the interruption and warns that delivery is unconfirmed. If the warning cannot be handed over, the rig keeps a receipt and tries the warning again at the next start. A stop before clearing the receipt can repeat the warning. The job itself never runs again.

A message arrives as `[from <owner>, schedule <id>] <text>`. A command runs in the rig root and is stopped at 30 seconds; its output, cut at 2 KB, arrives the same way with the command line and its exit code. Both go through the same path as `initech send`: it removes control characters from them as from any message (see Messages Not Arriving), so neither can type keys or repaint the pane; a dialog or do-not-disturb holds them like any other message; and a suspended agent wakes for them. A job never runs twice for one due time, even across a restart in the same minute, and never catches up: a time job takes only its newest due time, and an interval job its newest slot, counting from the later of its last run and the start.

A run more than 15 minutes late is skipped, whether initech was stopped or the Mac slept while it ran, so a rig started after hours down sends no burst of stale messages. For a recurring job, a skip is one entry however many runs it missed: nothing is delivered and super hears nothing, `initech cron list` shows the job's last run as `Thu 06:00 skipped: 9h late, allowed 15m (3 runs skipped)` until it next runs, and `initech.log` has one line. Quiet jobs show their skips too: quiet hides runs, not skips. A job that must still run late says so with `initech cron add --run-late`: it runs once, however many runs it missed, and its message says when it was due and how late it is. Without `--run-late`, which is every job stored before it existed, the skip is the default. A run late by 15 minutes or less goes as usual. An interval job's lateness counts from its first missed run, not its newest: after a 70-minute sleep an hourly job skips, though its newest run is only 10 minutes late, and then carries on from that run on its own rhythm. The 15 minutes is fixed; `initech cron list` shows `run late` before a job that has it. An add with `--run-late` never reports ok when the running initech cannot keep it: an older initech stores the job without it, so `initech cron add` removes that job again and prints one line, `not added: the running initech is older than --run-late and would store the job without it; restart initech on <version> or later and add it again`, exit 1. An older initech ignores `run_late` in the file, runs every late job once at the next start, and drops the field when it rewrites the file.

A quiet command job's run that exits 0 and prints nothing but whitespace (after the 2 KB cut) delivers nothing: nothing is typed into the pane, a suspended agent does not wake, and super hears nothing. For a recurring job, `initech cron list` shows its last run with `quiet: exit 0, no output`. For either kind of job, `initech.log` has one info line, `schedule <id>: quiet run, exit 0, no output`, with none of the command's output. Every other run of a quiet job delivers as it would without `--quiet`: any output, a non-zero exit even with no output, a command stopped at 30 seconds, and a command that did not run; a run due while initech was down follows the same rule. A job added without `--quiet` delivers every run. An add with `--quiet` never reports ok when the running initech cannot keep it quiet: an initech older than `--quiet` stores the job without it, so `initech cron add` removes that job again, prints nothing on stdout and one line on stderr, `not added: the running initech is older than --quiet and would deliver every run; restart initech on <version> or later and add it again`, and exits 1. A job due in the moment between that add and its removal can run once. If the removal fails, the line names the job and how to remove it (`initech cron remove <id>`), and the exit is still 1. An older initech also loads a schedule holding quiet jobs and delivers their every run, and rewrites the file without `quiet` after a job's first run, so after a downgrade quiet jobs must be added again.

Super also hears about a failed or stopped command. For a recurring delivery failure, super hears the job, owner and reason once until delivery is confirmed or the failure reason changes. The recurring schedule keeps the last failure reason in `told` and tracks the unconfirmed warning separately in `unconfirmed_told`. An older version can read the result text but drops the new flag when it rewrites the file, so the next unconfirmed run may warn again.

A one-shot receipt contains the job id, owner and target. For a skip it also records how late the job was (`skipped_late`). For an unconfirmed send whose warning could not be handed over, it keeps `sent_at` and `reason`. The receipt contains no command or message to replay.

Recurring jobs live in `.initech/schedule.yaml` and one-shots in `.initech/schedule-once.yaml`. Both files are readable by the rig's user only (0600). An older window 1 refuses dated adds and reads and rewrites only the recurring file. It leaves existing one-shots untouched and does not run them. When a version that supports one-shots starts again, the usual late rule applies. Use the commands to change either file. If a hand edit does not parse or names an unknown owner, window 1 tells super which file it refused and keeps the last good schedule running. The other file continues to load independently. Whoever can write either file can schedule a command, as with the operating system's crontab, so keep both files private. A job holds no secrets: a command that needs one reads it from where it is kept. Not built: retries, chaining, more than one line of command, a log per job, and editing a job (remove it and add it again).

### Usage data

initech sends one anonymous usage ping a day, so the maintainer knows how many installs there are and which versions they run. Window 1 sends it in the background after its first frame, at most once every 24 hours per install. A `--window` viewer, `initech serve` and the subcommands never send it. It carries exactly four things: a random install id, the initech version, the OS and the CPU architecture. It also asks PostHog not to derive a location from the request. It never carries names, paths, hostnames, roles, agent counts, project content or anything typed.

The install id is made once and kept in `~/.config/initech/install_id` (`%LOCALAPPDATA%\initech\install_id` on Windows), with the time of the last successful ping in `last_ping` next to it. A ping that fails is dropped without a message, never delays startup or exit, and is tried again at the next start.

To turn it off, set `telemetry: false` in `initech.yaml`, or set `DO_NOT_TRACK=1` in the environment; `DO_NOT_TRACK` wins over the file. Either one means no id file is made and nothing is sent.

### The machine ceiling

The machine ceiling applies across all rigs on one Mac. Before starting or waking an agent, initech checks the latest reading. It holds the wake if any of these limits is reached.

- The number of awake Claude sessions reaches the session limit.
- Reclaimable memory falls to or below the memory floor.
- On macOS, average CPU use reaches 90%. When CPU use is unavailable, the five-minute load must stay below the configured load limit.

The CPU limit is fixed. The machine owner can set the other three values in `~/Library/Application Support/initech/machine.yaml` on macOS or the `initech` folder in the user config folder on other systems. Test rigs can use `INITECH_MACHINE_DIR` to select a scratch folder while keeping their agents' home and login.

The first YAML document sets the ceiling. The optional second document sets the watch limit for each agent.

```yaml
ceiling:
  sessions: 40        # awake Claude sessions, across every rig
  free_memory_gb: 8   # reclaimable memory, in GB
  load: 30            # fallback 5-minute load when CPU is unreadable
---
watches:
  max_waiting_per_owner: 40
```

Keep the `---` separator on its own line. To change only the watch limit, use `ceiling: {}` as the first document. Only releases that support the watch limit read the second document. Earlier releases read the first document and keep their limit of 20.

Each rig reads the file at startup and once a minute. `watches.max_waiting_per_owner` takes a whole number above zero and defaults to 20 when omitted. Lowering the limit keeps existing watches. An agent at or above the limit must drop below it before setting another watch. With the example above, the 41st watch fails with `an agent holds at most 40 waiting watches (machine.yaml, watches.max_waiting_per_owner)` and exit code 1.

Initech ignores empty or comments-only documents at the end of the file. A trailing `---` keeps the ceiling and any watch limit you set. To restore the default limit of 20, comment out the entire `watches` block, including the `watches:` line.

An invalid second document or a setting in a later document fails the whole read. The log names the file, key and line once, and both the ceiling and watch limit keep their last good values or their defaults on first load.

The default ceiling is 40 sessions, load 30 and free memory of the lower of 8 GB and 20% of total memory. Each omitted key keeps its default. The session count must be a whole number above zero. An unknown ceiling key or invalid number in the first document also fails the whole read. The log names the key once, such as `ceiling.sessions`, and the same fallback applies to both documents.

The machine owner edits the file by hand. No rig can set or raise the ceiling. A `ceiling:` key in a rig's `initech.yaml` fails that rig's load.

A Claude process that initech started in an agent pane counts as awake while it is alive and unsuspended. This includes background and idle agents, agents waiting on dialogs and agents with pending input. Suspended agents, dead agents, empty panes, plain shells and outside Claude sessions do not count. Agents started by `initech serve` are outside the ceiling.

Window 1 of each rig writes its awake count, process ID and timestamp once a minute to `~/Library/Application Support/initech/fleet/<rig>.json` (folder mode 0700, file mode 0600). Every window sums the counts once a minute, skipping files at least three minutes old and those whose process has exited. Between readings, each window also counts the starts it admits.

Free memory means memory the system can hand out now. On macOS it includes free, inactive and speculative pages from `vm_stat`. On Linux initech reads `MemAvailable`. An unreadable measure cannot engage the ceiling. The window logs a read error once until the measure recovers.

On macOS, launch and `initech status` without a cached reading use a two-second CPU average. After launch, each window measures whole-machine CPU use in the background over the full minute between readings. It averages 60 consecutive one-second intervals from `iostat` and discards the initial row covering the time since boot. A wake uses the latest completed reading. A short spike only holds a wake if the average reaches 90%.

While CPU use is available, the five-minute load is for information only. If the CPU command fails, runs more than three seconds past its measurement window or returns an incomplete or invalid sample, initech uses the load limit. Other platforms also use that limit. A load at or above the limit then holds a wake. The refusal includes the load, the limit and `CPU unreadable`. If both readings are missing, the session and memory limits still apply.

The ceiling clears after a full minute with every active measure back within its limit. During that minute the pane, status and command reply show when the hold began to clear and when starts can resume. A typical message reads `not started: the ceiling is clearing: every figure under since 14:01 (28/40 sessions, 11.0 GB free over the 8 GB floor, CPU 19% over 60 s, limit 90%); starts again after one minute under, at 14:02`.

The ceiling applies to `initech start`, `initech resume`, `initech restart`, the restart command, `initech add`, wakes from messages, keystrokes and the agents grid, and the rig's own launch. The window still opens. An agent refused at launch stays parked until a later wake. A refusal leaves running processes untouched, including the agent a restart would replace.

The pane shows the reason across its bottom rows and `[ceiling]` on its ribbon. The same reason appears on the agent's row in `initech status`. The measure that held the wake comes first, as in `not started: the Mac is at its ceiling: CPU 93% over 60 s at or over 90% (0 awake sessions, 28.2 GB free, load 12)`. The initial reading says `over 2 s`. Other reasons include `6.1 GB free at or under 8 GB` and `41 awake sessions at or over 40`. A refused command exits non-zero with the same words. Retry a refused start once the ceiling clears.

Only the coordinator role named `super` can start, resume, restart or wake over the ceiling. Its session still counts toward the limit. Each exempt start logs the measure over its limit, for example `[ceiling] super started over the ceiling (CPU 93%/90%)`. A different coordinator role or a name such as `super2` follows the usual limits.

A message to a suspended agent at the ceiling is held, not lost. It waits on the agent's queue and the sender hears `deferred to <agent> — the Mac is at its ceiling; will wake and deliver when it is under (receipt <id>)`, exit 0. When the ceiling clears, initech wakes the agents holding such messages one at a time, each through the ceiling again, and delivers each message once.

`initech status` prints the fleet line after the agent table, for example `fleet 41 awake · 6.1 GB free · swap 2.3 GB · load 34 · CPU 19% over 60 s · ceiling 40 / 8 GB (default) / 90% CPU`. The line turns red and ends in `· at the ceiling` while the gate is engaged. It uses window 1's latest reading when available. The memory floor names its source as `default`, a share such as `20% of 16 GB`, or `machine.yaml`. When CPU is unavailable the line omits it and shows the fallback load limit. Swap use is informational.

In `initech status --json --numbers`, `numbers.fleet` includes `awake`, `free_gb`, `swap_gb` and `load` (null when unreadable), `ceiling` (including `free_memory_source` and the configured fallback `load`), `at_ceiling` and `line`. The CPU average appears in `line` when available. The overlay's rig row ends with the fleet count, such as `· fleet 31 awake`.

There is no override from a rig or a flag, no per-rig share of the ceiling, and no stopping or suspending agents to get under it.

## Troubleshooting

### Agent Not Responding

1. Check the overlay. Is the dot green (active) or gray (idle)?
2. If gray: the agent is at a prompt. Send a message: `initech send <agent> "status?"`.
3. If green but no visible progress: it might be in a long tool execution. Wait 2-3 minutes.
4. If still stuck: `initech peek <agent>` to see the last output. Look for error messages or permission prompts. `initech peek <agent> -n 50` returns the agent's last 50 lines whatever its pane's height: when the screen holds fewer, the lines above it come from the pane's scrollback, in order. When it returns fewer lines than asked, it says why on stderr, with stdout and the exit code unchanged: a pane showing a full-screen program (an editor, a pager) is read as its screen only (`pane is <rows> rows; peek reads the screen only`), and a pane whose whole output is shorter says so (`peek returned <k> of <n> lines: all the pane keeps (up to 10000 lines of history)`).
5. Last resort: restart via backtick -> `restart` (when focused on that pane) or `initech restart <agent>` from another terminal.

### An Agent Stopped Reading Its Input

An agent whose process stops reading its input cannot take keys or messages, and it wedges only its own pane: the rest of the window keeps moving. The first key, paste or message that cannot go in brings one notice, `<agent> stopped reading its input; keys and messages to it are not going in`, and from then on what you type at that pane is dropped, with no further notice. When the agent reads again the pane takes input again, with no notice.

A message sent to it waits at most two seconds. If none of the message had gone in, `initech send` answers `deferred to <agent> — the pane is not reading its input; will deliver when it does (receipt <id>)` (exit 0), and the message goes in once the agent reads again. If part of it had, `initech send` answers `could not confirm delivery to <agent>: the pane stopped reading its input while this message was being written; it will not be sent again, because a resend could duplicate it if the agent resumes; peek the pane` (exit 2): the rest may still arrive if the agent resumes, so look at the pane before sending it again. Suspending or restarting the pane works as usual.

### Agent Crashed (Red Dot / [dead])

The process exited. Common causes:
- Claude hit a context limit and exited
- A permission was denied and Claude stopped
- Out of memory (check `top` for RSS values)

Restart from the `top` modal (select agent, press `r`) or via the command bar (`restart`). Claude's `--continue` flag skips sessions still running in Claude's background service. Either restart runs in the background, so the window keeps moving while it happens. A notice tells you if the restart fails.

### TUI Crash

If the TUI itself crashes:
1. Check `.initech/crash.log` for panic stack traces and render watchdog dumps. While the screen is frozen the watchdog writes one dump past ten seconds, then at most one every five minutes, each saying how long the freeze has lasted. Past 20 MB the file moves to `crash.log.1`, replacing the previous one, and a new `crash.log` starts
2. Check `.initech/stderr.log` for native crash output
3. Check `.initech/initech.log` for application-level errors

If there's a stale socket: `rm .initech/initech.sock` and relaunch.

### A Secondary Window Looks Frozen (Multi-Monitor)

If a secondary window (`initech --window N`) hangs — the terminal stops
repainting but the process is still alive — its monitor keeps showing agent
output frozen at the moment it wedged, while still *looking* live. This is the
one display state that can briefly misrepresent liveness, so it is worth
knowing the bound.

**A wedged window is detected and folded back within ~12 seconds** (worst
case; the same fold-back notice as a window that crashed). Its agents
reappear in window 1 automatically — they never stop running, and they do not
stay invisible.

A window that hangs only briefly — a heavy render, a slow moment — is *not*
folded back: transient stalls shorter than about 7 seconds are tolerated, so
a busy-but-healthy window keeps its agents.

If the wedged window later recovers, just rerun `initech --window N`. It
reattaches through the ordinary path and its previous split is restored; there
is no wedge-specific recovery step.

A window that is closed or killed outright is detected immediately (single
render cycle) — the ~12s bound applies only to the alive-but-unresponsive
case, where nothing about the connection signals a problem and the only
evidence is a missed keepalive.

### Compacting an Agent

`initech compact eng1 "keep the bead id and the failing test"` types `/compact keep the bead id and the failing test` into eng1 through the same path as `initech send`, then watches eng1's context figure (the `context_percent` of `status --json`) for two minutes. When it drops you see `compacted: 82% -> 14%` and exit 0. With nothing after the name it types a plain `/compact`. A keep text that would make the command longer than 800 characters, or more than 3 lines, is refused before anything is typed with `not compacted: a slash command of <n> characters would paste, not run; Claude takes a command of at most 800` (or `... of <n> lines ..., at most 3 lines`), exit 1, and nothing is watched: Claude would take the command as pasted text and never compact. `sent; no drop seen in 2m` (exit 2) means the message went in but the figure did not fall, often because the agent was mid-turn: Claude compacts when the turn ends, so check it with `initech status` later. `sent; context figure unknown here` (exit 2) means neither the pane's status line nor its session transcript gave a figure. In a narrow pane the figure after a compaction comes from the agent's next reply, so the drop shows once the agent has replied; until then the watch keeps waiting. An agent can compact itself: run from its own pane it returns at once with `queued for your pane; compaction runs when this turn ends`. A send that is held or refused prints the send's own line, and nothing is watched. Codex, OpenCode and generic agents have no `/compact` and are refused with nothing typed (exit 1), and so is an agent on another machine, whose type this window does not know: run `initech compact` on that machine.

### Pressing keys in another pane

Use `initech keystroke eng1 enter` to press Enter in a pane. A call takes one to eight key names in order. Use `enter`, `esc`, `ctrl-c`, `y`, `n`, `up`, `down`, `left`, `right`, `tab`, `space`, `backspace` or a digit from `0` through `9`. A bad name or a ninth key rejects the whole call before anything is typed.

**From a terminal or script** with no agent identity, the keys act as yours. They reach whatever is on screen, including a draft or a permission prompt. Check the pane first. At Claude Code's folder trust prompt only `y` and `n` go through, and neither answers it. Open the pane to decide.

**From another rig**, point `INITECH_SOCKET` at the receiving rig. An agent can press keys in a plain box, including Enter on an empty box, an unsent message or an edited draft. It cannot answer a dialog, even if its name is super. The receiving rig uses the sender name for do-not-disturb. Use at most 255 letters, digits, underscores or hyphens for that name. During a send, keys from a terminal, script or another rig wait their turn without starting a typing pause. Once one reaches the pane, an earlier draft no longer counts as untouched and initech cancels any outstanding automatic Enter.

**From this rig**, any agent can press Enter on a plain input box that still shows exactly the unsubmitted message initech left there. In Claude Code, Antigravity, Codex and Grok Build, a word or path can wrap across rows. Each original line break must still fall at a row boundary, and blank lines and indentation must match. An empty box, a partial message or an edited draft is refused. The Enter counts like one of initech's own: the receipt is complete once the message is seen to leave the box, and while it still stands there the key can be pressed again.

This rig's super can also run `initech keystroke eng1 down down enter` when Claude Code shows **This session belongs to another account** with **Exit Claude Code** selected and the copy option two rows below it. The command reads the complete dialog before each key. Only `up`, `down` and Enter on `Copy to <login> and continue` for the current login work. Enter on **Exit Claude Code** or **Change login** fails even if the choices have moved. Agents in this rig get no other keys. Menus, pickers, folder trust, tool approvals, permissions, login changes, purchases and usage credits stay yours.

A local agent's key fails during a send, while you are typing, if the screen is unreadable, if a selection changes unexpectedly or if output fails to settle for 150 milliseconds within one second. More than 20 keys from one local sender to the same pane in 10 seconds blocks that sender there for a minute. No key wakes a suspended pane. Do-not-disturb lets your keys through. Either rig's super can use `--urgent` to pass do-not-disturb. The same screen checks still apply.

The receiving window identifies a local agent by its process even if it unsets `INITECH_AGENT`. If the process has left its pane or the process lookup fails, a matching local pane key still identifies the agent. Otherwise the window uses the sender name. An agent that leaves its pane and drops both its name and its key looks like a terminal. An agent in another rig that drops its name also looks like a terminal, even while it is still in its pane. The log records failed process lookups. For `host:agent` the machine running the agent checks its own screen. Older windows and peers understand the original five single keys. Update both ends for new keys and sequences.

**The app and companion** keep their five single keys, `enter`, `esc`, `ctrl-c`, `y` and `n`. An updated app service can still press all five keys in an older window. An app key waits its turn with your other [input](#typing-hold) and starts the typing pause. The trust check runs when the key is about to go in. At Claude Code's folder trust prompt Enter could exit or trust the folder. Esc exits and two presses of Ctrl-C can also exit. Your keys go through on an unreadable screen. At a Codex, Antigravity or Grok Build folder trust prompt, or when that screen cannot be read, agent keys are refused and your keys go through.

`key enter delivered to eng1` means the key reached the terminal. A refusal stops the sequence and exits with status 1. The error reports any keys already written, for example `not delivered to eng1: 1 of 3 keys went in; down was refused: the screen or selection changed unexpectedly`. The log records the sender, source (local pane, terminal or script, other rig, or app), target, validated key names, result and screen kinds before and after each attempted key. Screen text stays out of the log. A rate limit logs once per cooldown.

### Agent Lost Context (Post-Compaction)

Claude Code compacts conversation history when approaching context limits. Agents may lose working memory of what they were doing. Signs: agent asks "what should I work on?" when they have an active bead.

Recovery: `initech send <agent> "You were working on <bead-id>. Run bd show <bead-id> and continue from your last DONE comment."` The bead's PLAN and DONE comments provide recovery context.

### Messages Not Arriving

`initech send` waits until initech has seen what became of the message, usually within two seconds for an agent at its prompt. Codex can take about three seconds when it waits for a draft and retries Enter. It then prints one line and exits with its status:

- `delivered to <agent>` (exit 0): the message was seen in the agent's input box and the box cleared.
  In a short pane, where Claude Code scrolls a long message inside the box and the box's bottom edge
  falls below the pane, the end of the message still in view counts as seen.
  A `--no-enter` send submits nothing and also reads delivered. A send that wakes a Codex, agy or Grok Build pane gets a hold receipt while the input box starts.
- Every line for a message initech holds instead of typing ends with ` (receipt <id>)`, whatever held it: do-not-disturb, the wake of a suspended agent (`queued for <agent>, woken: delivered in order now that it is up (<N> ahead) (receipt <id>)`), the machine ceiling, a dialog, `--after`, or a pane that is not reading its input. A message that initech typed and still has to submit also has a receipt. A send that was answered at once has none. A held send keeps its receipt when released, whatever its final outcome. The receipt names that one message: `initech send <agent> --withdraw <id>` removes it before it is typed, and only its sender can. A receipt for mail still waiting to be typed survives a restart of window 1 with the message it names. A message that stands in the box is tracked in memory in the receiving session.
- `not delivered to <agent>: <reason>` (exit 1): the message could not be typed, or the submitted text remains in the composer. Claude and Codex may retry Enter once while the original draft is still visible.
- `not delivered to <agent>: a slash command of <n> characters would paste, not run; Claude takes a
  command of at most 800` or `not delivered to <agent>: a slash command of <n> lines would paste, not
  run; Claude takes a command of at most 3 lines` (exit 1): Claude Code collapses a message longer
  than 800 characters, or of more than 3 lines, into a `[Pasted text #N]` block, and a pasted block is
  sent as text, never run as a command. So a message to a Claude Code agent that begins with `/` and
  is over either limit is refused before anything is typed, before a dialog or do-not-disturb could
  hold it. A command of up to 3 lines and 800 characters is typed and runs. Plain text of any length
  is typed as before (Claude reads a pasted block), and Codex, OpenCode and generic agents are not
  checked.
- `not submitted: too short to prove it is ours; your text is in <agent>'s box, peek <agent>`
  (exit 1) means the initial paste did not echo in time and the message has fewer than 12 non-space
  characters. Initech cannot safely identify it later. It presses no key and starts no watch.
- `held: your text is in <agent>'s box, not submitted yet; ...` or `held: typed to <agent>, not seen
  yet; ...` (exit 0) means initech typed the message and goes on with it: it presses Enter by the rules
  under "Use `initech send <agent> --after`" below, on Claude Code as on the other agents. Do not send
  it again. The next message to that agent waits behind it. If the message goes in, the receipt and the
  event log say so and no line is sent; nor is one when the agent read it in its held list and cleared it. If it does not, its sender gets one line,
  `[from initech] your message to <agent> (receipt <id>): not submitted: <reason>`, which says whether
  it is safe to send it again. A sender whose agent runs on another machine gets no line; the answer
  says so, and a failure is in the event log. For Claude Code the event log adds what initech could not read and the
  Claude Code version its reading was measured against.
- A Claude Code box can hold a text its sender was told is not submitted. Later messages go past it,
  as they go past a draft of yours, and it stays his to submit with `initech keystroke <agent> enter`.
- `could not confirm delivery to <agent>: <reason>; peek the pane` (exit 2) means the outcome
  could not be read, for example after Enter. Check the pane before sending again.
- `not delivered to <agent>: <agent> is <n> rows tall, too short to confirm a long message; widen or raise
  it, or send at most <w> characters on one line (a longer text: write it to a file and send its path)`
  (exit 1) applies if the terminal itself is under 6 rows. A tile with fewer than ten content rows normally has a 40-row terminal. At that height Claude Code draws
  no row of a box that holds a long text, so a message longer than one box row (the pane's width less 4
  characters, on one line) is refused before anything is typed; a message nobody waits on, such as held
  mail, tells its sender the same. A message that fits one box row types as before. The notice never goes into the agent that did
  not get the message: when it would (initech's own line to super, or an agent's message to itself),
  the operator gets a notice and the log records it. A running initech older than the command answers with `older initech
  running; restart it for delivery verdicts`; an agent on a machine running an older initech, with
  `older initech on <host>`.
- Claude Code, Codex, and generic panes launched with the `agy` executable have delivery checks. When a role omits `agent_type`, the `codex` and `agy` executables select their own readers. Initech checks for the pasted text in the composer before pressing Enter. A new user message above the emptied composer confirms delivery. On Codex and agy, Initech compares the visible text with the sent message after rendering Markdown and collapsing whitespace. A complete short message can match exactly. A partial preview must match from the start for at least 16 Unicode characters after normalization. The display’s trailing ellipsis and keyboard hint do not count toward that minimum. A message taller than agy's input box scrolls it, and agy shows `> ↑ N more lines` on the prompt row: Initech reads the rows under that marker as the end of the sent text, including a long word (such as a path) that agy split across rows or whose start is hidden above them. If the text is still in agy’s box after Enter, the send answers `not delivered to <agent>: Enter not taken; the text is still in the composer` and exits 1. If the proof is incomplete, the send exits 2 and saves the screen beside the log.
- In Codex and Antigravity, a wide character such as 🙂 or 日 takes two terminal cells. Initech counts it once in the input box and in the new turn. A space beside it still counts. Both tools leave the last column empty. A wide character wraps when only one text cell remains. If text extends into the reserved column or Initech cannot verify a joined emoji such as a family or a flag, it leaves the text in the box without pressing Enter. The command prints `not submitted: your text is in <agent>'s box` and exits 1. Check the box before sending again.
- Grok Build waits for an idle seat with an empty input box, with or without `--after`. At folder trust, status shows `waiting` and `trust_prompt`. At command approval, status shows `waiting` and `permission_prompt`. Only the operator can answer. A clipped question holds sends and blocks agent keys even when the choices are missing.
- Grok reads a leading `/` as a command. Initech refuses the message before typing, including on release from a hold. It exits 1 with `not delivered: the message starts with /, which Grok reads as a command; put a word before it`. Because `initech clear builder` sends `/clear`, it prints that refusal for `builder`, reports `1 agent(s) could not be cleared` and exits 1.
- Initech pastes once and checks the Grok draft before pressing Enter. A complete draft must match. Emoji and CJK characters can occupy two terminal cells. The second cell adds no space to the text. If the box scrolls, all visible text must match the end of the message, with at least 12 characters visible. If Grok folds the paste, the entire draft must be a single label such as `[Pasted: 5 lines]` with the right line count. A five-line file or heredoc ending in a newline still counts as five lines. A second final newline adds a blank sixth line. Initech preserves both the text and its line breaks when pasting. The box must have started empty and no operator key may have reached it during the paste. If a menu opens or the draft cannot be verified, Initech withholds Enter, prints `not submitted: your text is in <agent>'s box` and exits 1.
- After one Enter, two consecutive readings of an empty Grok box confirm delivery (exit 0). In a short pane, an empty compact prompt directly below the working indicator also counts. A working pane always holds the next message. When the same draft is left in the box, or proof is missing after Enter, the answer is `held: ...` with a receipt (exit 0). Initech goes on with the message and presses Enter again by the rules under `--after` below. It does not report steering or native queue placement for Grok.
- Initech finds the Codex input box by its `›` prompt and the blank rows or horizontal lines around it. A custom status line, a wrapped or clipped footer and the `tab to queue message` hint all leave the same box. If your draft is already there, Initech leaves it alone. An idle pane holds the send with a receipt and reports `waiting for an empty input box`. A working pane refuses the send and suggests `--after`.
- When a long paste scrolls the Codex box, `↑` at the right edge of the prompt row marks the hidden start. Initech presses Enter only if the entire visible text matches the end of its paste, at least 12 characters are visible, the box started empty and no operator key reached the box during the paste. Without that evidence Initech withholds Enter.
- A Codex task can start or finish while Initech pastes. Initech presses Enter once the draft matches and uses the last readable state before Enter. A draft that pushes the status row off screen leaves that state unchanged. If the message remains in the box after the submission check, the answer is `held: your text is in <agent>'s box, not submitted yet; ...` with a receipt (exit 0). Initech goes on with the message and presses Enter again by the rules under `--after` below. Do not send it again.
- Once a Codex pane has shown its box, a send waits up to two seconds for an unreadable box to reappear. If it stays unreadable, the message is held with a receipt (`held for <agent>: its input box cannot be read just now`) and goes in by itself when the box can be read again. Nothing is typed before. In a narrow pane a long heading can push the timer of a working Codex off its row. The message then waits for the end of the turn, however long that takes. An `--urgent` send makes its own check without waiting behind that send.
- A starting or resuming Codex pane can take a minute to show its first box. During that minute a send is held with a receipt. If the box never appears, Initech removes the message and tells the sender `[from initech] the message to <agent> held since <time> was not delivered: Codex showed no composer during its first minute; send it again`. A new send while the box is still missing exits 1 with the same reason. Dialogs, do-not-disturb and `--after` keep their own holds.
- A send to a working Codex pane steers by default, including when a weekly-limit notice appears above the composer. `steered into <agent>'s running task` means the text appeared in the running turn. If the task ends during confirmation, two consecutive readings of the complete new matching turn above an empty input box confirm `delivered to <agent>` (exit 0). A clipped preview or the empty box alone leaves that result unconfirmed. Codex displays inline code without its surrounding backticks. Initech checks that rendered text in the user turn and checks the literal text in the input box. Under “Messages to be submitted after next tool call”, two consecutive readings of one new matching item above an empty composer confirm `queued by <agent>: runs at the next step of its running task, N ahead`. The count includes earlier items on that shelf and earlier Initech holds. Under “Queued follow-up inputs”, the receipt is `queued by <agent> behind its running task, N ahead`. Each confirmed outcome exits 0. Codex can receive one retry while the same draft remains visible.
- When the message scrolls out of view, Initech can still confirm that Codex took it. The whole draft must match immediately before Enter. Two consecutive checks must show an empty input box and a running timer, with no dialog, conflicting message or intervening operator key. From idle, the timer must have started since Enter. This includes a new turn reconnecting to the server. The reply is `delivered to <agent>` (exit 0).
- If the same Codex task keeps running, `taken by <agent>'s running task; its pane is too short to show the message` (exit 0) means Codex accepted the message but its placement is unclear. A queue heading can be all that fits. Initech never uses the timer alone to confirm a slash command, a partially visible draft or a second Enter. Without evidence the answer is `held: ...` with a receipt (exit 0), and Initech keeps looking. Its sender hears later only if the message failed or may not have arrived.
- An idle Antigravity (agy) pane receives a long message as one draft. Initech pastes up to 1,000 Unicode code points and 15 lines at a time, then presses Enter once when the visible draft matches. It confirms delivery when the box clears and the message appears as a new user turn. A label such as `[Pasted text #1 1500 chars]` counts as the message only alone, with exactly its count, in a box that was empty before a message pasted in one piece. In any other case, such as a label beside other text, Initech cannot tell whose paste it is. It withholds Enter, answers `held: ...` with a receipt (exit 0) and keeps looking. If the start of the new turn scrolls out of view after Enter, the answer is the same. Its sender hears later only if the message failed or may not have arrived. If a single character spans more than 1,000 code points, Initech exits 1 before typing.
- A working agy pane takes a message at its next task step. Initech pastes the whole body and sends Enter, including for a multi-line message. When the pane adds one matching native item after the existing entries, `queued by <agent>: runs at the next step of its running task, N ahead` exits 0. An earlier preview can expand when agy moves its keyboard hint to the newest item. If a clipped preview could identify two queue items, the answer is `held: ...` with a receipt (exit 0). If `initech send` refuses the message because the working pane's composer is unreadable or already contains a draft, it exits 1 before typing.
- Use `initech send <agent> --after <text>` to wait for an idle Codex or agy pane before pasting. If Codex starts working again after the paste, Initech still submits the matching draft. Codex can take it into the running task or queue it. A busy hold prints `held for <agent>: queued behind a running task, N ahead, nothing typed; it goes in when that ends. You hear only if it fails; do not send it again (receipt <id>)` and exits 0. The count includes visible native follow-ups and earlier Initech holds. Do-not-disturb also holds mail. A dialog prints `held: <agent> is at a dialog (<name>), <N> ahead, nothing typed; it goes in when that ends. You hear only if it fails; do not send it again`, with the receipt; a dialog Initech does not know by name prints no name. That includes a question Codex draws over its input box, such as `resume goal` after a wake: the box below it looks free and is not. Initech presses Enter only on the screen it has just read, so a dialog that opens while a message is being typed never gets that Enter. Held messages survive restart and enter the composer in arrival order. A draft holds the send until the box is empty. A message Initech has typed into a Claude Code, Codex, agy or Grok Build box stays its own until it is seen to leave: one drawn late, shown only as a label such as `[Pasted Content 1242 chars]`, or whose Enter the agent ignored gets another Enter, three in all and at least ten seconds apart, only while the box holds exactly that text, nobody has pressed a key there, and the agent has drawn something since the Enter before. An agent that draws nothing for a minute may be frozen: the sender is told that the text still stands there and can press the key with `initech keystroke <agent> enter`. An idle Codex or Grok Build can stay quite still, and then gets no Enter beyond those of the send itself: two on Codex, one on Grok Build. If the text goes in after that, one more line says so. Meanwhile the send answers `held`, exit 0, and asks not to send again; the next message waits behind it. Do-not-disturb holds that Enter too. After five minutes, ten at a dialog, Initech gives up. A message that waits is answered `nothing typed; it goes in when that ends. You hear only if it fails; do not send it again`. No news is good news: a message that goes in is on its receipt and in the event log, and no line is sent, whatever it waited for; for a confirmation set a watch on the receipt. A message that fails brings its sender one line with the receipt and the reason. For a sender with no pane in this rig (the app, a terminal, an agent that is gone) super gets it, and also when the line itself cannot reach its sender. Held mail that is given up, after ten minutes at a dialog or because the agent ended with it waiting, says that nothing was typed. Sending the same words again is safe: while the first message waits or stands in the box the second joins it, under the same receipt; if it was left in the box the resend is your own Enter on it; if it went in less than ten minutes ago after it had waited, the answer is `already submitted at <time>`, once, and sent again after that it is typed; if it may have arrived, the resend is refused once, and typed the next time. It joins a first message that is still on its way as well. This holds for your newest message to that agent only, so the same text after a different one is a new message. From a terminal or from another machine it holds only until the first message is in: initech cannot tell who asks, and types the same words again. An unreadable agy or Grok Build screen also holds the send. The placeholder hint reads as an empty box at every width, whole or cut off by a narrow tile. A message held for an input box that never reads empty ends after five minutes of unbroken waiting, counted at most from the latest start of initech: it is removed, never typed, and its sender gets one line, `[from initech] the message to <agent> held since <time> was not delivered: its input box never read empty; send it again`. One with no recorded sender is logged only. Mail held with `--after`, for a dialog, or by do-not-disturb keeps its own end. `initech interrupt` and `--hard` press keys and leave held mail as it is.
- When a send's own text opens agy's slash menu in an idle pane (a message that starts with `/`), Initech never presses Enter on the menu. It presses Esc once and, when the box then holds exactly the sent text, one Backspace per character. A box read empty answers `not delivered to <agent>: agy opened its slash menu and the highlighted command was not provably ours` and exits 1. Anything else exits 2 and saves the screen, with no further key. A send steered into a running turn never presses Esc, which would cancel the turn.
- Use `initech send <agent> --withdraw <id>` to remove your held message before typing begins. Success prints `withdrawn: <id>` and exits 0. If a Codex, agy or Grok Build pane is releasing the message, withdrawal waits for the write to finish. If the message returns to the queue, you can still withdraw it. A confirmed send answers `already typed, cannot withdraw`. This includes messages steered into a running task or accepted into the agent's native queue. A send that ended `unconfirmed` or `unchecked` answers with that state, the reason and the pane to peek at. A write alone cannot confirm delivery. A refused release answers `not delivered: the release was refused (<reason>), nothing to withdraw`. A second withdrawal answers `already withdrawn`.
- An unsuccessful withdrawal exits 1. Only the sender can withdraw a message or see its outcome, unless the message has no recorded sender. Initech keeps up to 1,000 completed receipts in memory, retaining any that waiting watches still need. A missing or expired receipt answers `unknown receipt`. If another delivery path has taken the message off the queue and still holds it, the reply says it is being released. The version 1 held-mail file stores the receipt with each new hold and can still release older entries without receipts. If initech quits or restarts while a message it typed stands in the box, the sender is told at the next start: `was not submitted` when no Enter was pressed, `may or may not have arrived` otherwise, and the message is never typed a second time. A message that had gone in without a word to its sender is remembered over the restart for the rest of its ten minutes, so the same words are still answered `already submitted`.
- Initech recognises the exact executable name `opencode` or `opencode.exe`, with or without a path. It looks past `env` and leading `NAME=value` assignments, as in `command: [env, "LANG=C", opencode, --standalone, --auto]`. An explicit `agent_type` wins. For a wrapper, set `agent_type: opencode`.
  Initech leaves existing drafts and dialogs alone, including the commands menu. An empty message exits 1 without typing. Initech sends a multiline message as one paste.
  It presses Enter once when the draft matches. If the box scrolls, all visible text must match the end of the message, with at least 12 characters visible.
  A label such as `[Pasted ~1 lines]` qualifies only if the box started empty, the label stands alone, the line count matches and no operator key reached the pane during the paste.
  If a repaint prevents a screen read, Initech checks again within the same one-second window. If it gets no reading before submission, it presses Enter once and reports unconfirmed (exit 2).
  Two consecutive readings of an empty box after Enter, with no intervening operator key, confirm delivery (exit 0). A missed read breaks that pair and Initech keeps checking until the window ends.
  If the draft stays in the box or a paste label fails those checks, the command prints `not submitted: your text is in <agent>'s box` and exits 1.
  If OpenCode keeps the complete message after Enter, a local agent can use `initech keystroke <agent> enter` once while that exact draft remains untouched. A paste label or a visible tail alone cannot authorise the key.
  If Initech cannot read the initial box, it still types and presses Enter unless it detects a dialog or an unverified paste label. An unreadable box or lost confirmation exits 2. Check the pane before sending again.
- Generic commands other than agy and Grok Build answer `sent to <agent>, unconfirmed: no delivery check for this agent type` and exit 0.
- Every command that sends a message reports it the way `initech send` does: `initech send`, `initech assign`, `initech start --bead`, `initech restart --bead`, `initech add --bead` and `initech clear`. A command never reports success over a message `initech send` would call a failure. The agent is still started, restarted or added, and an assigned bead stays claimed, because the text may already be in the box.

  | The message | Line | Exit |
  |-------------|------|------|
  | delivered, steered, taken, or queued by the agent | `delivered to <agent>`, `steered into <agent>'s running task`, `taken by <agent>'s running task; its pane is too short to show the message`, `queued by <agent>: ...` | 0 |
  | held (do-not-disturb, a starting agent, `--after`) | `held ...` with its receipt | 0 |
  | deferred (a dialog, a pane not reading its input) | `deferred to <agent> — ...` with its receipt | 0 |
  | unchecked (a generic pane other than agy or Grok Build) | `sent to <agent>, unconfirmed: no delivery check for this agent type` | 0 |
  | unconfirmed (initech could not tell) | `could not confirm delivery to <agent>: <reason>; peek the pane`; `assign` says `assigned <bead> to <agent>; the message was not confirmed submitted: <reason>; peek <agent> before resending` | 2 (`clear`: 1, after its count line) |
  | not delivered | `not delivered to <agent>: <reason>` or `not submitted: your text is in <agent>'s box` | 1 |

- `deferred to <agent> — target has a modal open; will deliver when it closes (receipt <id>)` (exit 0): see the dialog
  bullet below.

When checking a release that changes screen reading, compare every live Codex, agy and Grok Build pane with its state in `initech status --json` and the agents list. A Codex native follow-up contributes to the displayed queue count.

Before a message is typed, initech removes from it everything that could act as keys: ESC and every
control character other than tab and newline (a carriage return inside the message among them), DEL,
the C1 controls, invalid UTF-8, and whole escape sequences (CSI, OSC, DCS, SOS, PM and APC, so the
paste end `ESC[201~` too). An escape sequence with no end loses only its ESC. Tab, newline and every
printable character stay. This holds for every message, whoever sends it: a command, a schedule,
another window or machine, initech's own lines, and a paste from another window. A message that lost
characters is still typed, and its line says so: `delivered to <agent>; <n> control characters
removed` (a whole sequence counts as one), and every other answer above gains the same `; <n> control
characters removed`. A message that held nothing else is refused and nothing is typed: `not delivered
to <agent>: the message held only control characters (<n> removed)` (exit 1).

An agent on another machine, named `host:agent` or by a bare name that resolves there, gets the same
answers from that machine.

`initech clear <agent>` sends `/clear`. If it steers into a working Codex task, the command prints
`steered into <agent>'s running task`. If Codex or agy queues it for the next step, or Codex queues it behind
the running task, the command prints the queue position. For a dialog or do-not-disturb hold on either
agent, the command reports `held` with the reason and receipt.

Other commands that type into an agent (`assign`, `deliver`'s report, `add`, `restart`, `start`)
treat not delivered as a failure and every other answer as sent.
`assign <agent> -m` with no bead prints the send's line and exits as `initech send` does.

An agent whose process is not running gets
nothing typed: the send fails, exits non-zero and prints why, with the command that brings the agent
back. A stopped agent (after `initech stop`) reads `not delivered — agent not running: agent eng1 is
stopped; start it with initech start eng1`; one whose process ended on its own reads `...agent eng1
has exited; restart it with initech restart eng1`. A suspended agent is not refused: the send wakes it
and is delivered. Nor is an agent still starting: the send answers `held for <agent>: still starting, <N> ahead, nothing typed; it goes in when that ends. You hear only if it fails; do not send it again (receipt <id>)` and exits 0, and the message is typed once the pane is ready (when it goes quiet after starting, or 60 seconds after its start at the latest), in order behind earlier held mail, with every other hold still applying. `assign` to a starting agent claims the bead and holds its dispatch the same way. If the agent doesn't react:
- The message was delivered but the agent is mid-work and hasn't processed it
- The message appeared as text input but the agent needs Enter pressed (add `--enter` if not default)
- The agent's Claude session is in a state where it can't read terminal input (rare, restart fixes it)
- The agent has a permission prompt, a question or the Claude Code model picker open. Permission prompts include “Do you want to create w.txt?” and “Do you want to make this edit to w.txt?” in Write and Edit. initech defers the message, gives you a receipt, and delivers it when the dialog closes. The fullscreen model picker holds messages even when a short pane cuts off its navigation hints or choices. The inline picker holds messages while the `Select model` heading, the line above it and the selected option are visible. At 12, 16 or 20 columns by 30 rows, the heading can scroll out of view. The pane may then show `idle` and a send can paste text into the picker. Before sending, enlarge the pane or press Esc to close the picker without changing the model. An agent on another machine behaves the same way: the send says `deferred to host:agent`, and the event log lists its holds, releases and NOT delivered reports under `host:agent`. A dialog counts as open only when it is drawn where Claude draws a live one: below the transcript, in place of the input box. Dialog wording quoted in the transcript above an idle input box does not hold mail. A dialog that has closed (answered, or cancelled with `initech interrupt`), or one announced by the agent but never drawn, stops holding mail once the input box has sat at rest for 5 seconds after the announcement. initech finds the input box at any pane width, a narrow pane's shorter rules included, and with a named session's label on its top rule. A background shell, monitor, task or subagent is not a dialog: a send to an agent running one is delivered as to any working pane. Each change is logged at Info as `dialog latch raised`, `dialog latch corroborated` or `dialog latch cleared`, with what caused it.
- A held message that cannot be delivered (the agent's process exited, the agent was removed, or a dialog stayed open for 10 minutes, which ends all mail waiting for that agent, also mail held for another reason) is reported as `NOT delivered (...)` in the event log, with how long it waited. Re-send it.
- Restarting an agent (`initech restart <agent>`, or restart from the command bar or the `top` modal) carries the messages waiting for it to the new process, which receives them once it is ready; `initech restart` says how many it carried. If the new process cannot start, the messages stay where they were and are reported as stranded.

Claude's `Press up to edit queued messages` and `Try "…"` hints count as an empty box before
a paste, even when they wrap or Claude clips them with an ellipsis at the right edge.
With neither border visible, the first Enter can follow a change on the prompt row or
the appearance of the message across several rows. A dialog or operator input still blocks it.
While a border is being drawn, initech waits for the echo window to end before accepting
the message on its own in the visible input rows. If a border repaints after initech
has already recognized the message, the input rows must still match before it presses Enter.

A later Enter requires both borders, the message alone in the box and at least 12 visible
non-space characters. Initech ignores combining marks and zero-width spaces when matching
screen text and counting these characters. The message itself keeps them.
A scrolled box must show one continuous suffix through the last character, with at least 12
non-space characters visible and no draft before the paste. A collapsed paste must be the
only thing in the box, must be new, and must match the size rules below. Initech checks these
conditions before every Enter. It never presses Enter
into a dialog or after the operator has typed into the pane since the paste began.

While a message stands in the box, initech ignores an incomplete box or a prompt with no
borders. A previous turn can still be visible above the first border. In a complete
box, a `❯` quoted on a later row belongs to the message. Initech ignores prompt signs
and dividers in status lines below the complete box. Claude's own hints still count as empty.
Two views in a row of a box without the message end the wait: after an Enter it went in, without
one its sender is told. A message that never showed is looked for during the whole five minutes.
A message seen as a turn above the box went in too. If Claude had drawn no whole box when initech typed,
an older message with the same words can stand there from a resumed conversation. Only Claude's
conversation file proves the turn then, by its time; without it the end is `may or may not have arrived`.
While the box still holds the message it is not in, on any agent. A turn above it that may be this very
message stops further Enters, and after five minutes the sender hears that it is not submitted. An old
turn from a resumed conversation stops nothing: initech presses Enter on the message as usual.

A replacement pane carries the message on: a resumed Claude Code session keeps its draft. If the new
box stays without it for ten seconds, the sender is told and the next message goes in.

When Enter is pressed and initech can read no input box for ten seconds, later messages no longer
wait, once the pane has run for a minute: each is typed with one Enter, and its sender hears that it may or may not have arrived. A paste
of yours from another window never waits. The log line
`text in the box ended` names the receipt, the outcome, the reason and the Enters pressed.

After pressing Enter, initech counts a message as delivered only when it has seen the message in the
agent's input box, before or after the Enter (its text, or Claude's `[Pasted text #N +M lines]`
placeholder where M is the number of line breaks in the message, a trailing one included, or the bare
`[Pasted text #N]` Claude shows for a message with no line break longer than 800 characters), and then
seen it leave. When Claude scrolls a message taller than its input box inside the box, so only the end
shows, that end counts as the message's text if everything in the box is part of the message and it
holds at least 12 characters besides spaces. The box is read across all its rows, the same way at any
pane width and whether or not its top border carries the session's name. A message taller than the
box, which Claude Code shows from 2.1.326 on as its last rows under a `─── ↑ N more ───` rule with no
`❯` (on a named session `─── ↑ N more ─── <name> ─`, on one with a long title `─── ↑ N more  <title>… ─`), is read as the box as well, including when the pane is
so short that the box's bottom border falls below its last row, and a pane left with such text reads `pending input`. A box that only changed is not a sighting. The log line is `submitted: composer cleared`,
with how many milliseconds after the Enter the box was seen without the message, and what it showed;
because the message is usually seen during the wait before the Enter, that can read under 50, including
0. A box showing Claude's queued-message line or the operator's own restored draft counts as cleared; a
dialog on screen does not. When the message was never seen in the box (the screen before the Enter showed other text, as after a
resume or a resize), it still counts as sent when, from 200 ms after the Enter, two samples in a row show an
empty box with the message's first and last lines above it that the screen before the Enter did not show; the
log line is then `submitted: composer empty, our body above the prompt`. If the message is still there after one second, initech
presses Enter once more, but only on the very screen it has just read: not under a dialog, not after a key of
a person, and not while the screen moves. A message that begins with `/` can open a menu, so it gets this
second Enter only when the agent has drawn something since the first. A message that still stands in the box
is then answered `held: your text is in <agent>'s box, not submitted yet`, and initech goes on with it. If
initech could not recognise the message in the box at all (no input box on screen, a placeholder with a
different count, or other text only), it presses nothing and reports
`could not confirm delivery (...)` in the event log, with the reason. When the
reason is that the message was never seen in the box, it names how many readings initech took and the
first line of the box in the last reading before the Enter and the last after it (`no box`, `an empty
box`, or the line, cut to 60 characters). After an unconfirmed Enter, initech can still retry once for up to five minutes
if the box proves it holds only the original text and no dialog is open. A collapsed marker
alone is insufficient for this retry. Check the pane before re-sending.

A reading of the box counts only when the box's own rows, from the `❯` row through its bottom border,
read the same and in the same place before and after it; an answer streaming above the box, the spinner
and the hint rows below it never spoil a reading. The log line for a message initech could not confirm,
`submit outcome UNKNOWN: could not confirm`, counts what those readings saw:

- `samples_before` is the number of readings taken during the wait before the Enter.
- `samples_after` is the number taken after the Enter, a resend's included.
- `torn` is how many changed while being read and were skipped.
- `stable` is how many held still.
- `sighted` is how many of the stable readings showed the message in the box.
- `cols` and `rows` are the pane's terminal size as initech read it; the `submitted: composer cleared` and `SUBMIT NOT TAKEN` lines carry them too.
- `claude_code` is the Claude Code version the agent's own session transcript last named, or `unknown` before it names one; the same two lines carry it too.
- `capture` is the file holding the screen initech read at that moment, in `.initech/inject-captures/` beside the log (the folder readable only by you, like the log), one file per such message, the newest 20 kept. Empty when there is no log file. A message whose Enter initech held back is captured the same way: the `submit WITHHELD` line carries `cols`, `rows` and `capture` too, its file starts `withheld-` where an UNKNOWN's starts `unknown-`, and the newest 20 of each kind are kept.

## The Bead Workflow

Beads (`bd`) are the work tracking system. Every unit of work is a bead.

### Lifecycle

```
open -> in_progress -> ready_for_qa -> in_qa -> qa_passed -> closed
```

- **open**: Work is defined but nobody's started
- **in_progress**: An engineer claimed it and is working
- **ready_for_qa**: Engineer finished, pushed code, ready for QA verification
- **in_qa**: QA is actively testing
- **qa_passed**: QA verified, waiting for super to close
- **closed**: Done; super checked the evidence and closed it with `bd close`

`initech deliver` moves a bead one step along this chain and stops at `qa_passed`. It never closes a bead. Use `--to <agent>` to choose who gets the hand-off report. The [`leads` setting](#what-a-trained-fleet-sets) routes idle alerts.

Three side states sit beside the chain and are not steps: `blocked` (waiting on something named, such as another bead, a person, a release or a machine, with the wait in a comment), `deferred` (parked on purpose) and `waiting_on_nelson` (waiting on a decision, click or answer only you give, with the question in the latest comment). Any status added to bd's `status.custom` after `qa_passed` is a side state too. Set one with `bd update <id> --status blocked` (or `deferred`, `waiting_on_nelson`) and a comment; when the wait ends, move it back with `bd update <id> --status open` or `in_progress`. `initech deliver` on a bead in a side state writes nothing, sends no report and exits 1: `not delivered: <id> is blocked (<the latest comment's first line>); move it back to open or in_progress first`, or for `waiting_on_nelson`, `not delivered: <id> waits on Nelson (<first line>); super moves it when he answers`.

### What You Should See on Each Bead

Engineers are required to:
1. **Comment PLAN** before writing code (numbered steps, files, test approach)
2. **Write tests** alongside implementation
3. **Push to git** before marking ready_for_qa
4. **Comment DONE** with its evidence: each new test shown failing before the fix and passing after, proof the change runs from the real entry point, the skip count of every test suite cited, the code-review findings and what happened to each, and exact steps QA can run

If you see a bead marked `ready_for_qa` without a DONE comment, with a DONE that says only "tests pass", or without a pushed commit, send it back. QA can't verify work that isn't documented or isn't in the repo.

### Common bd Commands

```bash
bd ready            # Beads ready for work (no blockers)
bd list --status in_progress   # What's actively being worked on
bd show <id>        # Full bead details with comments
bd close <id>       # Close (super, on evidence it checked)
```

### Reading an Effort's Progress

`initech progress [<prefix>] [--hours N] [--stuck-after <duration>] [--json]` shows whether a multi-bead effort is moving and where it is held. `<prefix>` picks the effort by bead id (an epic's children, such as `ini-wra.`); without one it reads the whole rig. `--hours` is the window for commits and closes, six by default. `--stuck-after` is how long a bead may sit before it reads stuck, for this run: it wins over `beads.stuck_after` in `initech.yaml`, which wins over one hour, and the header and the JSON (`stuck_after`) name the value in effect. `--json` prints the same report as one JSON object instead of the table: `beads` (the rows, each with `ac_proven` and `ac_items`, null without a criteria section, and `commits`, null when no repo was read), `closed`, `total`, `stuck`, `blocked`, `worked_by_engineers`, `writing_review_only`, `stages`, `closed_recent` (every close in the window; the table lists the last eight), `critical_path`, `engineers`, `quiet` (each with its `wait`), `waiting`, `waiting_over`, `idle_after` and `idle_owner` (each with its `owner` and `idle_min`) and `notes`; an effort with no bead is a report with `total` 0 and empty lists. A `deferred` bead is in no row, count or list. It is read-only.

It prints, in this order:

- **A table of the beads past open and not closed**, sorted by stage (`no bead in flight` when there is none): the owner; `AC n/m`, the acceptance items proven out of the bullets under the bead's Acceptance Criteria heading (an engineer posts one comment per item, starting `AC <n> proven`; `-` when the bead has no such heading); the commits on main in the window whose subject names the bead as a word (`-` when initech.yaml lists no repos); and the last move, the newest of a status change, a comment or a commit, with who made it. A bead whose title starts with `Step ` is left out of the table.
- **The effort lines:** closed of total, split into beads an engineer worked and beads that were writing or review only, then the stuck and the blocked beads, counted as in the pane header (`; stuck 1, blocked 2`, then `, waiting 3` when there are any), with a `stuck:` line naming the stuck beads (`stuck_ids` in the JSON); a bead waiting on Nelson's answer reads `blocked (Nelson)` in the table; beads per stage; the beads closed in the window (the count and the last eight by title); the critical path, up to five open beads with the most beads waiting on them; and the engineers on it.
- **What each quiet bead waits on.** A bead in the rig's working chain (no side state: `waiting`, `waiting_for_release`, `blocked`, `waiting_on_nelson` and `deferred` are never here, whatever `status.custom` lists) with no move, its own or any descendant's (a parent whose children move is not quiet), for the stuck-after value or more reads `working, unrecorded` when its owner's pane is running or has background work (an engineer working with no comment or commit), `waiting on "<thing>"` when its last comment names what holds it (waiting on, blocked on, held for), and `stalled` otherwise.
- **The waiting beads.** Each bead the waiting count counts (`waiting` in the JSON), with its owner, `-` for none, the first line of its latest comment, and what it waits on. A bead states its wait in a comment that starts `WAIT:` (or `WAIT (who):`), such as `WAIT: ini-abc landing`; the newest such comment is the wait, and its target is the first of these in it, skipping the bead's own id: a bead id of the rig, a release tag `vN.N.N`, a GitHub run (`run:<id>` or an Actions run link) or `date:YYYY-MM-DD`. A stated wait with none of these is a wait initech cannot judge: it counts as waiting and is never over. `WAIT OVER:`, `WAIT added:`, `WAITING` and lower-case `wait:` are not a stated wait. A bead also waits on another bead through a bd dependency (`bd dep add <id> --blocked-by <other>`): dependencies added after its newest stated wait are judged with it, and older ones are not; with no stated wait, every dependency is judged. With neither, one metadata key: `bd update <id> --set-metadata wait_on=tag:<name>`, `run:<id>` or `date:<YYYY-MM-DD>`. initech judges the wait: over when every target is, the other bead closed, the tag in the rig's first repo, the run completed, or the day after the date begun, and the line to super names the target that ended last. An over wait reads `[OVER: <event>]`, such as `[OVER: tag v2.58.0 exists]`, counts in the waiting count whatever the bead's age, never reads stuck, and the counts line adds `(N over)` (`waiting_over` in the JSON). A waiting bead with no typed target, or a run GitHub does not know, reads `waits on unknown`. Each report checks a tag once. The app service, windows and command share each CI run’s status by repository and run ID for 180 seconds. A completed run stays complete. A check that fails leaves the wait open with a note.
- **The idle owners.** Under `owner idle <beads.idle_after> or more:`, each `in_progress` bead whose owner's pane has been idle that long, read as in the pane header, as `<id> <owner>: idle 23m`; the counts line adds `, owner idle N`. The idle time comes from the running initech's pane list, so with no initech answering, from an older initech that does not send it, or for an owner on another machine, nothing reads idle-owner.
- **Notes on anything it could not read.** One note covers agent panes it could not read because no initech is answering; then no quiet bead reads working. Another covers a fetch that ran out of time.

Initech reads comments with one SQL query on bd's `comments` table, or with `bd export` where bd refuses SQL (embedded mode). A read that takes over 30 seconds, returns over 64 MB or does not match the table is dropped whole, and `initech progress` then says `comments not read for N bead(s)`. It counts a bead there too when bd returns fewer of its comments than `bd list` counts.

The app service and `initech progress` share one copy of each repository’s commits in the user cache under `initech/repo`. It survives a restart. Deleting it costs a fresh read. Each repository is checked at most once every 180 seconds. Each report counts only commits in its own window. If the requested window reaches further back than the copy covers, the report says so until a check can read the older commits.

Initech asks `git ls-remote` for the tip of `main`. It can read that commit from any role’s `src` or the `product_repo` clone without moving their refs. Only the asking agent’s own matching clone gets a fetch, bounded at ten seconds. If that fetch times out and the tip and a saved answer are both unavailable, the report says when it uses that clone as it stands. When no clone can supply the history, initech asks GitHub with `gh api`, reusing the saved ETag so an unchanged first page needs no download. It reads further pages only for a changed tip or a longer window.

If GitHub refuses or times out, the report keeps the last answer with a note such as `commits as of 4:07 PM`, or says `commits not read` without one. Initech waits through any later retry or rate-limit reset time GitHub gives it. Times are Eastern. When bd does not answer, it prints one line and exits 1; a prefix that matches no bead prints one line. It never prints a finish time, an estimate or an actual.

## Tips

### Start Small

Your first session should have 3-4 agents (super, pm, eng1, qa1). Learn the rhythm before scaling to 8+. More agents means more coordination overhead.

### Let Super Drive

Resist the urge to send messages directly to engineers. Work through super. Super tracks who's doing what, prevents dispatch collisions, and applies QA routing. Direct messages to engineers bypass these safeguards.

The exception: when you're debugging a specific agent issue, direct `initech peek` and `initech send` are fine.

### Use Patrol, Not Individual Peeks

`patrol` in the command bar shows all agents' recent output in one scrollable view. It's much faster than peeking agents one by one, especially with 6+ agents.

### Watch for Idle-with-Backlog

A yellow dot in the overlay means an agent is idle but there are ready beads in the backlog. This is a dispatch opportunity. Tell super to check `bd ready` and assign work.

### Protect Critical Agents

If your rig puts agents to sleep by itself (`resource.auto_suspend` or `resource.idle_suspend`), protect the ones that must stay awake: `initech protect super`, or `P` in the Agents panel. Super and any agent mid-work on a P1 should be protected. A pin (`p`, or `pin <agent> <slot>` in the command bar) fixes a place in Live and protects nothing.

### The 15-Minute Rule

If an agent hasn't produced output in 15 minutes with a bead assigned, something is wrong. The stall detection fires a yellow toast, but don't wait for it. A quick `initech peek <agent>` tells you if they're stuck, waiting for input, or just in a long operation.

### Landing the Plane

At the end of a session, tell super: "landing the plane." Super will instruct all agents to commit, push, and update their bead status. Wait for confirmations before shutting down. This prevents lost work from agents that were mid-task.

`initech down` stops the session and prints `Session '<name>' stopped.`, naming the project the stopped initech serves, which it asks that initech before stopping it. With `INITECH_SOCKET` pointing at another project's initech, that is the other project, not the folder you ran it from; an initech too old to say which project it serves is named by its socket path instead.

### After a Crash

Relaunch `initech` after a crash. Agents configured with `--continue` try to resume the last eligible conversation. If the previous session is still running in Claude's background service, the pane may open empty. See [What Happens on Launch](#what-happens-on-launch).

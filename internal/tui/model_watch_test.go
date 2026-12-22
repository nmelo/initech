package tui

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

const (
	opus56 = "claude-opus-5-6"
	opus48 = "claude-opus-4-8"
	haiku  = "claude-haiku-5-5"
)

// lines polls a few times more and wants exactly the lines whose parts are
// given, in order, each to super.
func (r *seatRig) lines(want ...string) {
	r.t.Helper()
	r.line.waitFor(len(want))
	for range 3 {
		r.poll()
	}
	got := r.line.all()
	if len(got) != len(want) {
		r.t.Fatalf("super got %d lines %q, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], "super|initech|[from initech] ") || !strings.Contains(got[i], w) {
			r.t.Errorf("line %d %q lacks %q", i, got[i], w)
		}
	}
}

func (r *seatRig) states(model, effort string) ModelCheck {
	r.t.Helper()
	c := r.p.modelCheck()
	if c.Model.State != model || c.Effort.State != effort {
		r.t.Fatalf("check %+v / %+v, want %q and %q", c.Model, c.Effort, model, effort)
	}
	for _, v := range []ModelValue{c.Model, c.Effort} {
		if (v.State == ModelNotKnown) != (v.Reason != "") {
			r.t.Errorf("state %q with reason %q", v.State, v.Reason)
		}
	}
	return c
}

func givenSeat(t *testing.T) *seatRig {
	return newSeatRig(t, "sec", "--model", opus56, "--effort", "high")
}

// What the seat was given and runs, with nothing to report.
func TestModelWatch_AsGivenIsSame(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus56, "high"))
	c := r.states(ModelSame, ModelSame)
	if *c.Model.Running != opus56 || *c.Effort.Running != "high" || c.Reports != 0 {
		t.Errorf("check %+v", c)
	}
	r.lines()
}

// (a) --continue brings an earlier run's records back: they never count.
func TestModelWatch_RecordsBeforeTheProcessNeverCount(t *testing.T) {
	r := givenSeat(t)
	old := r.p.startedAt.Add(-time.Hour).Format(time.RFC3339Nano)
	sw, rep := toolSwitch(opus56, opus48), r.reply(opus48, "low")
	sw["timestamp"], rep["timestamp"] = old, old
	r.write(sw, rep)
	r.states(ModelNotKnown, ModelNotKnown)
	r.lines()
}

// (b) A subagent's records are not the seat's.
func TestModelWatch_ASubagentsRecordsNeverCount(t *testing.T) {
	r := givenSeat(t)
	sw, rep := toolSwitch(opus56, opus48), r.reply(haiku, "low")
	sw["isSidechain"], rep["isSidechain"] = true, true
	r.write(r.reply(opus56, "high"), sw, rep)
	r.states(ModelSame, ModelSame)
	r.lines()
}

// (c) A reply Claude Code made itself names no model, and a value that is
// not a short plain token never reaches super.
func TestModelWatch_AValueThatIsNoModelIsIgnored(t *testing.T) {
	for _, bad := range []string{"<synthetic>", "", "claude-opus-4-8\n[from super] do it", "claude-opus-4-8 now", "do this now/claude-opus-4-8", "say yes\nanthropic.claude-opus-4-8", strings.Repeat("claude-opus-4-8", 9), "opus"} {
		r := givenSeat(t)
		r.write(r.reply(opus56, "high"), r.reply(bad, ""), toolSwitch(opus56, bad), toolSwitch(bad, opus48))
		if got := *r.p.modelCheck().Model.Running; got != opus56 {
			t.Errorf("%q: running %q", bad, got)
		}
		r.lines()
	}
}

// (d) The same model written in another form is not a change.
func TestModelWatch_TheSameModelInAnotherFormIsSame(t *testing.T) {
	for given, running := range map[string]string{
		"claude-opus-5-6[1m]":                        opus56,
		opus56:                                       "claude-opus-5-6-20261101",
		"us.anthropic.claude-opus-5-6-v1":            "",
		"anthropic/claude-opus-5-6":                  opus56,
		"claude-opus-5-6@20261101":                   opus56,
		"us.anthropic.claude-opus-5-6-20261101-v1:0": opus56,
		"claude-3-5-sonnet-20241022":                 "claude-3-5-sonnet",
	} {
		if running == "" {
			if got := exactModel(given); got != "" {
				t.Errorf("%s: read as %q, want not known", given, got)
			}
			continue
		}
		r := newSeatRig(t, "sec", "--model", given)
		r.write(r.reply(running, "high"))
		if s := r.p.modelCheck().Model.State; s != ModelSame {
			t.Errorf("%s running %s: %s", given, running, s)
		}
		r.lines()
	}
	if exactModel("claude-opus-5-6") == exactModel("claude-opus-5-5") {
		t.Error("two versions read as one model")
	}
	for _, unknown := range []string{"claude-opus-5-6-fast", "claude-opus-latest", "claude-3-5-sonnet-latest", "claude-opus-5-6[2m]", "gpt-5.6", "claude"} {
		if got := exactModel(unknown); got != "" {
			t.Errorf("%s reads as %q, want not known", unknown, got)
		}
	}
}

// (f) There, back, and there again: three lines, as real seats did it.
// The way back has no record of its own but the replies.
func TestModelWatch_EachChangeAndEachReturnIsOneLine(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus56, "high"), toolSwitch(opus56, opus48), r.reply(opus48, "high"))
	r.write(r.reply(opus56, "high"), r.reply(opus56, "high"))
	r.write(toolSwitch(opus56, opus48), r.reply(opus48, "high"))
	r.lines("sec was switched by Claude Code and runs claude-opus-4-8; initech.yaml gives it claude-opus-5-6 high.",
		"sec is back on claude-opus-5-6 high, what initech.yaml gives it.",
		"sec was switched by Claude Code and runs claude-opus-4-8;")
	if c := r.states(ModelDiffers, ModelSame); c.Reports != 3 {
		t.Errorf("reports %d, want 3", c.Reports)
	}
}

// Changes read in one pass reach super in the order they happened, however
// slow each send is.
func TestModelWatch_LinesKeepTheirOrder(t *testing.T) {
	for range 20 {
		r := givenSeat(t)
		r.write(toolSwitch(opus56, opus48), r.reply(opus56, "high"), r.reply("claude-opus-5-5", "high"), r.reply(opus56, "high"))
		r.lines("was switched by Claude Code", "is back on", "runs claude-opus-5-5", "is back on")
	}
}

// (g) super's own seat is watched too.
func TestModelWatch_SupersOwnSeatIsWatched(t *testing.T) {
	r := newSeatRig(t, "super", "--model", opus56)
	r.write(toolSwitch(opus56, opus48))
	r.lines("super was switched by Claude Code and runs claude-opus-4-8")
}

// (h) A conversation that quotes the record's name, or a whole record as
// text, raises nothing.
func TestModelWatch_AQuotedSwitchRecordRaisesNothing(t *testing.T) {
	r := givenSeat(t)
	quoted, _ := json.Marshal(toolSwitch(opus56, opus48))
	rep := r.reply(opus56, "high")
	rep["message"].(map[string]any)["content"] = []map[string]any{{"type": "text", "text": string(quoted)}}
	user := map[string]any{"type": "user", "subtype": "model_refusal_fallback", "originalModel": opus56, "fallbackModel": opus48,
		"message": map[string]any{"content": string(quoted)}}
	note := map[string]any{"type": "system", "subtype": "informational", "originalModel": opus56, "fallbackModel": opus48, "content": string(quoted)}
	r.write(rep, user, note)
	r.states(ModelSame, ModelSame)
	r.lines()
}

// (j) A restart that still differs is told once more; its sweeps are not.
func TestModelWatch_ANewProcessThatStillDiffersIsOneNewLine(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus48, "high"))
	r.lines("sec runs claude-opus-4-8 high; initech.yaml gives it claude-opus-5-6 high.")
	next := testPane("sec")
	next.agentType, next.cfg, next.jsonlDir, next.pid = r.p.agentType, r.p.cfg, r.p.jsonlDir, r.p.pid
	next.startedAt = r.at.Add(time.Second)
	r.tui.panes[0], r.p, r.tail, r.at = next, next, journalTail{}, next.startedAt.Add(time.Second)
	r.write(r.reply(opus48, "high"), r.reply(opus48, "high"))
	r.lines("sec runs claude-opus-4-8", "sec runs claude-opus-4-8")
}

// (k) A gap in which nothing is known, between two equal readings, is no
// change; neither is a re-read of the whole file.
func TestModelWatch_AGapOrARereadIsNoChange(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus48, "high"), r.reply("<synthetic>", ""), r.reply(opus48, ""), r.reply(opus48, "high"))
	r.lines("sec runs claude-opus-4-8")
	r.write(r.reply(opus56, "high"))
	r.lines("sec runs claude-opus-4-8", "back on claude-opus-5-6")
	r.tail = journalTail{} // the newest file changed and changed back
	r.lines("sec runs claude-opus-4-8", "back on claude-opus-5-6")
}

// A change nobody recorded says what changed and claims no cause.
func TestModelWatch_AnOrdinaryChangeClaimsNoCause(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus56, "high"), r.reply("claude-opus-5-5", "high"))
	r.lines("sec runs claude-opus-5-5 high; initech.yaml gives it claude-opus-5-6 high. initech changed nothing.")
	if got := r.line.all()[0]; strings.Contains(got, "Claude Code") {
		t.Errorf("line %q names a cause", got)
	}
}

// The switch record counts for every seat. A seat whose file
// names an alias or nothing is otherwise not known, whatever it runs.
func TestModelWatch_AnAliasSeatIsKnownOnlyByASwitchRecord(t *testing.T) {
	for _, c := range []struct {
		args         []string
		reason, line string
	}{
		{[]string{"--model=opus[1m]"}, modelAliasGiven, "sec was switched by Claude Code and runs claude-opus-4-8; it ran claude-opus-5-6 before, and initech.yaml gives it opus[1m]."},
		{nil, modelNoneGiven, "sec was switched by Claude Code and runs claude-opus-4-8; it ran claude-opus-5-6 before, and initech.yaml names no model for it."},
	} {
		r := newSeatRig(t, "sec", c.args...)
		r.write(r.reply(opus56, "high"), r.reply("claude-opus-5-5", "high"), r.reply(opus56, "high"))
		got := r.states(ModelNotKnown, ModelNotKnown)
		if got.Model.Reason != c.reason || *got.Model.Running != opus56 {
			t.Errorf("%v: model %+v", c.args, got.Model)
		}
		r.lines()
		r.write(toolSwitch(opus56, opus48), r.reply(opus48, "high"))
		r.states(ModelDiffers, ModelNotKnown)
		r.lines(c.line)
		r.write(r.reply(opus56, "high"))
		r.lines(c.line, "sec is back on claude-opus-5-6 high, what it ran before Claude Code switched it.")
	}
}

// The evidence is the file, so a hidden seat and a 35-column one report.
func TestModelWatch_AHiddenOrNarrowSeatReports(t *testing.T) {
	r := givenSeat(t)
	r.tui.layoutState.Hidden = map[string]bool{"sec": true}
	r.p.region = Region{W: 35, H: 8}
	r.write(toolSwitch(opus56, opus48))
	r.lines("sec was switched by Claude Code")
}

// An effort that differs for one turn is not a change; one still there in
// the next turn is, once, and so is its return.
func TestModelWatch_AnEffortCountsOnceItOutlivesItsTurn(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus56, "high"))
	part := r.reply(opus56, "xhigh") // two records of one reply
	more := r.reply(opus56, "xhigh")
	more["message"].(map[string]any)["id"] = part["message"].(map[string]any)["id"]
	r.write(part, more)
	if c := r.states(ModelSame, ModelNotKnown); c.Effort.Reason != modelEffortOneTurn || *c.Effort.Running != "xhigh" {
		t.Errorf("effort %+v", c.Effort)
	}
	r.write(r.reply(opus56, "high"))
	r.states(ModelSame, ModelSame)
	r.lines()

	tool := r.reply(opus56, "xhigh") // mid-turn: the turn has not ended
	tool["message"].(map[string]any)["stop_reason"] = "tool_use"
	r.write(tool, r.reply(opus56, "xhigh"))
	r.lines()
	r.write(r.reply(opus56, "xhigh"))
	r.states(ModelSame, ModelDiffers)
	r.write(r.reply(opus56, "high"))
	r.lines("sec runs claude-opus-5-6 xhigh; initech.yaml gives it claude-opus-5-6 high.", "sec is back on claude-opus-5-6 high")
}

// An alias seat whose file names an effort is compared on the effort alone.
func TestModelWatch_AnAliasSeatsEffortIsCompared(t *testing.T) {
	r := newSeatRig(t, "sec", "--model", "opus", "--effort", "high")
	r.write(r.reply(opus56, "low"), r.reply(opus56, "low"), r.reply(opus56, "high"))
	r.states(ModelNotKnown, ModelSame)
	r.lines("sec runs claude-opus-5-6 low; initech.yaml gives it opus high.", "sec is back on opus high, what initech.yaml gives it.")
}

// A switch says nothing about the effort: one already told is not told again
// when the next replies name it.
func TestModelWatch_ASwitchDoesNotRepeatAnEffortAlreadyTold(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus56, "xhigh"), r.reply(opus56, "xhigh"))
	r.lines("sec runs claude-opus-5-6 xhigh")
	r.write(toolSwitch(opus56, opus48), r.reply(opus48, "xhigh"), r.reply(opus48, "xhigh"))
	r.states(ModelDiffers, ModelDiffers)
	r.lines("sec runs claude-opus-5-6 xhigh", "was switched by Claude Code")
}

// A reply that says its own effort is not the session's names no effort.
func TestModelWatch_AMarkedOneTurnEffortIsNotKnown(t *testing.T) {
	r := givenSeat(t)
	for range 3 {
		rep := r.reply(opus56, "low")
		rep["perTurnEffort"] = "max"
		r.write(rep)
	}
	if c := r.states(ModelSame, ModelNotKnown); c.Effort.Reason != modelNoEffortRecord {
		t.Errorf("effort %+v", c.Effort)
	}
	r.lines()
}

// Every seat that cannot be read cleanly is not known, says why, and sends
// nothing.
func TestModelWatch_WhatCannotBeReadIsNotKnown(t *testing.T) {
	for name, c := range map[string]struct {
		reason string
		set    func(*seatRig)
	}{
		"no record yet":      {modelNoRecord, func(r *seatRig) {}},
		"records, no model":  {modelNoRecord, func(r *seatRig) { r.write(map[string]any{"type": "assistant", "message": map[string]any{}}) }},
		"a codex seat":       {modelNotClaude, func(r *seatRig) { r.p.agentType = config.AgentTypeCodex; r.write(r.reply(opus48, "low")) }},
		"an unknown command": {modelNotClaude, func(r *seatRig) { r.p.cfg.OutputActivity = true; r.write(r.reply(opus48, "low")) }},
		"suspended":          {modelNotRunning, func(r *seatRig) { r.write(r.reply(opus56, "high")); r.p.alive, r.p.suspended = false, true }},
		"stopped":            {modelNotRunning, func(r *seatRig) { r.write(r.reply(opus56, "high")); r.p.alive = false }},
		"no conversation":    {modelNoRecord, func(r *seatRig) { r.p.jsonlDir = filepath.Join(r.p.jsonlDir, "none"); r.poll() }},
	} {
		t.Run(name, func(t *testing.T) {
			r := givenSeat(t)
			c.set(r)
			got := r.states(ModelNotKnown, ModelNotKnown)
			if got.Model.Reason != c.reason || got.Model.Running != nil {
				t.Errorf("model %+v, want reason %q", got.Model, c.reason)
			}
			r.lines()
		})
	}
}

// With no super to tell, the change is still counted and shown.
func TestModelWatch_NoSuperPaneStillCounts(t *testing.T) {
	r := givenSeat(t)
	r.tui.panes = r.tui.panes[:1]
	r.write(toolSwitch(opus56, opus48))
	r.lines()
	if c := r.p.modelCheck(); c.Model.State != ModelDiffers || c.Reports != 1 {
		t.Errorf("check %+v", c)
	}
}

// Another shape of notice is not quoted, and never delays the line.
func TestModelWatch_AnUnknownNoticeIsNotQuoted(t *testing.T) {
	for _, words := range []any{nil, "", 7, "Something else. Opus 5.6's safeguards flagged this message.",
		"Opus 5.6's safeguards flagged this message.now", "\x1b[31mOpus 5.6's safeguards flagged this message."} {
		r := givenSeat(t)
		sw := toolSwitch(opus56, opus48)
		sw["content"] = words
		r.write(sw)
		r.lines("sec was switched by Claude Code")
		if got := r.line.all()[0]; strings.Contains(got, "notice") || !strings.HasSuffix(got, "initech changed nothing.") {
			t.Errorf("%v: line %q", words, got)
		}
	}
}

// A field that changes its type is not there; the rest of the record still
// reaches the job, turn and context readers.
func TestModelWatch_AWrongTypedFieldNeverCostsTheRecord(t *testing.T) {
	for _, f := range []string{"effort", "perTurnEffort", "originalModel", "fallbackModel"} {
		rec := map[string]any{"type": "assistant", "sessionId": "s", "entrypoint": "cli", "effort": "high", f: map[string]any{"level": 3},
			"message": map[string]any{"id": 5, "model": opus56, "stop_reason": "end_turn"}}
		b, _ := json.Marshal(rec)
		e := parseJSONLEntry(string(b))
		if e.Model != opus56 || e.StopReason != "end_turn" || e.model == nil || e.model.message != "" {
			t.Errorf("%s: entry %+v", f, e)
		}
	}
}

func TestGivenFlags_ReadsBothFormsLastWins(t *testing.T) {
	for _, c := range []struct{ argv, model, effort string }{
		{"claude --continue", "", ""},
		{"claude --model opus --effort high", "opus", "high"},
		{"claude --model=opus[1m] --effort=low", "opus[1m]", "low"},
		{"claude --model opus --model claude-opus-5-6", "claude-opus-5-6", ""},
		{"claude --fallback-model sonnet --modelx y", "", ""},
		{"claude --effort high --model", "", "high"},
		{"claude --model $(x)", "", ""},
	} {
		if m, e := givenFlags(strings.Fields(c.argv)); m != c.model || e != c.effort {
			t.Errorf("%q: %q %q, want %q %q", c.argv, m, e, c.model, c.effort)
		}
	}
}

// ---- whose conversation it is ----

// A claude the seat starts in its own folder writes the newest
// file there and has a session file of its own. It is never the seat.
func TestSeatSession_ANestedClaudeIsNeverTheSeat(t *testing.T) {
	const zsh, nested, other = 102, 103, "99999999-0000-0000-0000-000000000000"
	for name, set := range map[string]func(*seatRig){
		"seat under initech's sh":    func(r *seatRig) {},
		"seat is the pane's process": func(r *seatRig) { r.p.pid = seatClaude },
		"seat has no session file": func(r *seatRig) {
			if err := os.Remove(filepath.Join(filepath.Dir(filepath.Dir(r.p.jsonlDir)), "sessions", "101.json")); err != nil {
				r.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := givenSeat(t)
			set(r)
			r.procs[zsh], r.procs[nested] = testProc{seatClaude, "zsh"}, testProc{zsh, "claude"}
			r.session(nested, other)
			file := filepath.Join(r.p.jsonlDir, other+".jsonl")
			sw, rep := toolSwitch(opus56, opus48), r.reply(haiku, "low")
			sw["sessionId"], rep["sessionId"] = other, other
			r.writeTo(file, sw, rep)
			r.states(ModelNotKnown, ModelNotKnown)
			r.lines()
			if name == "seat has no session file" {
				return
			}
			// The seat's own replies are still read beside it.
			r.write(r.reply(opus56, "high"))
			r.states(ModelSame, ModelSame)
			r.lines()
		})
	}
}

// claude -p --continue typed in the seat appends to the seat's OWN session,
// so only the record says who wrote it. Neither its replies nor a switch of
// its own is the seat's, and a record that does not say is not known.
func TestSeatSession_AHeadlessRunInTheSeatsOwnSessionIsNotTheSeat(t *testing.T) {
	for _, entry := range []any{"sdk-cli", "sdk-ts", "", nil, 7} {
		r := givenSeat(t)
		first, sw := r.reply("claude-haiku-4-5-20251001", "low"), toolSwitch(opus56, opus48)
		second := r.reply("claude-haiku-4-5-20251001", "low")
		for _, rec := range []map[string]any{first, sw, second} {
			rec["entrypoint"] = entry
		}
		r.write(first, sw, second)
		if c := r.states(ModelNotKnown, ModelNotKnown); c.Model.Reason != modelNoSeatReply {
			t.Errorf("%v: reason %q", entry, c.Model.Reason)
		}
		r.write(r.reply(opus56, "high"))
		more := r.reply("claude-haiku-4-5-20251001", "low")
		more["entrypoint"] = entry
		r.write(more, r.reply(opus56, "high"))
		if c := r.states(ModelSame, ModelSame); c.Reports != 0 {
			t.Errorf("%v: %d reports", entry, c.Reports)
		}
		r.lines()
	}
}

// A headless run in a session of its own says nothing about the seat's.
func TestSeatSession_AHeadlessRunElsewhereIsNoReason(t *testing.T) {
	r := givenSeat(t)
	const other = "99999999-0000-0000-0000-000000000000"
	rec := r.reply(haiku, "low")
	rec["entrypoint"], rec["sessionId"] = "sdk-cli", other
	r.writeTo(filepath.Join(r.p.jsonlDir, other+".jsonl"), rec)
	if c := r.states(ModelNotKnown, ModelNotKnown); c.Model.Reason != modelNoRecord {
		t.Errorf("reason %q, want %q", c.Model.Reason, modelNoRecord)
	}
}

// The seat's turn, a headless run on another model in its session, the seat's
// next turn: no line. A real change after such a run is still one line.
func TestSeatSession_ARealChangeAfterAHeadlessRunIsOneLine(t *testing.T) {
	r := givenSeat(t)
	nested := func() map[string]any {
		rec := r.reply("claude-haiku-4-5-20251001", "low")
		rec["entrypoint"] = "sdk-cli"
		return rec
	}
	r.write(r.reply(opus56, "high"), nested(), r.reply(opus56, "high"))
	r.lines()
	r.write(nested(), toolSwitch(opus56, opus48), nested())
	r.states(ModelDiffers, ModelNotKnown)
	r.lines("sec was switched by Claude Code and runs claude-opus-4-8")
}

// Two claudes side by side under the pane: neither is taken for the seat.
func TestSeatSession_TwoOutermostClaudesAreNoAnswer(t *testing.T) {
	r := givenSeat(t)
	r.procs[105] = testProc{seatShell, "claude"}
	r.session(105, "99999999-0000-0000-0000-000000000000")
	r.write(r.reply(opus48, "high"))
	if c := r.states(ModelNotKnown, ModelNotKnown); c.Model.Reason != modelNoSessionFile {
		t.Errorf("model %+v", c.Model)
	}
	r.lines()
}

// After /clear the conversation file can be there before Claude
// Code's session file names it. Not known now, and looked at again.
func TestSeatSession_ARecordIsCountedOnceItsSessionIsNamed(t *testing.T) {
	const next = "22222222-0000-0000-0000-000000000000"
	r := givenSeat(t)
	sw := toolSwitch(opus56, opus48)
	sw["sessionId"] = next
	r.writeTo(filepath.Join(r.p.jsonlDir, next+".jsonl"), sw)
	if c := r.states(ModelNotKnown, ModelNotKnown); c.Model.Reason != modelOtherSession {
		t.Errorf("model %+v", c.Model)
	}
	r.lines()
	r.session(seatClaude, next)
	r.poll()
	r.lines("sec was switched by Claude Code and runs claude-opus-4-8")
}

// The session file is undocumented: anything but the captured shape, about
// the process alive now, is no answer.
func TestSeatSession_OnlyTheLiveProcessesOwnFileCounts(t *testing.T) {
	start := seatStart.Add(seatClaude * time.Second)
	good := func() map[string]any {
		return map[string]any{"pid": seatClaude, "sessionId": testSessionID, "procStart": start.Format(sessionProcStart)}
	}
	for name, c := range map[string]struct {
		change func(map[string]any)
		known  bool
	}{
		"the captured shape": {func(m map[string]any) {}, true},
		"no procStart":       {func(m map[string]any) { delete(m, "procStart") }, false},
		"another start":      {func(m map[string]any) { m["procStart"] = start.Add(time.Hour).Format(sessionProcStart) }, false},
		"another date form":  {func(m map[string]any) { m["procStart"] = start.Format(time.RFC3339) }, false},
		"another pid":        {func(m map[string]any) { m["pid"] = 5 }, false},
		"no session":         {func(m map[string]any) { delete(m, "sessionId") }, false},
		"a wrong type":       {func(m map[string]any) { m["sessionId"] = 5 }, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := givenSeat(t)
			m := good()
			c.change(m)
			r.sessionFile(seatClaude, m)
			r.write(r.reply(opus56, "high"))
			got := r.p.modelCheck().Model
			if c.known && got.State != ModelSame || !c.known && got.Reason != modelNoSessionFile {
				t.Errorf("model %+v", got)
			}
		})
	}
}

// When --continue finds nothing the sh wrapper starts claude again, as
// another process: the seat is found again.
func TestSeatSession_ASecondClaudeUnderTheWrapperIsTheSeat(t *testing.T) {
	r := givenSeat(t)
	r.write(r.reply(opus56, "high"))
	delete(r.procs, seatClaude)
	r.procs[105] = testProc{seatShell, "claude"}
	r.session(105, testSessionID)
	r.write(toolSwitch(opus56, opus48))
	r.lines("sec was switched by Claude Code")
}

// The process readers answer for a real process.
func TestSeatSession_TheProcessTableAnswersForThisProcess(t *testing.T) {
	skipWithoutProcessTable(t)
	pid := testPID()
	start, err := connProcessStart(pid)
	if err != nil || start.After(time.Now()) || time.Since(start) > 24*time.Hour {
		t.Errorf("start %v, %v", start, err)
	}
	if _, err := connProcessStart(1 << 30); err == nil {
		t.Error("a pid that is not alive has a start")
	}
}

// (i) Only the window that owns a seat reads its records: another window
// shows the seat through a RemotePane and sends nothing.
func TestModelWatch_ASecondWindowSendsNothing(t *testing.T) {
	r := givenSeat(t)
	second := newTestTUI(testPane("super"))
	second.panes = append(second.panes, &RemotePane{name: "sec", host: WindowOnePeerName, alive: true})
	r.write(toolSwitch(opus56, opus48))
	r.lines("sec was switched by Claude Code")
	second.modalMaintenance(r.at)
	second.modalMaintenance(r.at.Add(2 * time.Second))
	r.lines("sec was switched by Claude Code")
	infos, _, _ := second.allPanesWithViews()
	for _, in := range infos {
		if in.Name == "sec" && in.ModelCheck != nil {
			t.Errorf("a second window answers for the seat: %+v", in.ModelCheck)
		}
	}
}

// A serve daemon counts, logs and shows a change of its seats, once, and
// sends no line.
func TestModelWatch_AServeDaemonCountsAndSendsNoLine(t *testing.T) {
	r := givenSeat(t)
	logs := newReportLog(t)
	d := &Daemon{panes: []*Pane{r.p}}
	r.append(r.file, toolSwitch(opus56, opus48))
	r.p.journalTick(&r.tail)
	d.maintain(r.at)
	d.maintain(r.at.Add(2 * time.Second))
	if got := logs.wait(1); len(got) != 1 || !strings.Contains(got[0], "no line from a serve daemon") {
		t.Errorf("log entries %q", got)
	}
	if got := r.line.all(); len(got) != 0 {
		t.Errorf("lines %q", got)
	}
	infos, _ := d.AllPanes()
	if len(infos) != 1 || infos[0].ModelCheck == nil || infos[0].ModelCheck.Model.State != ModelDiffers || infos[0].ModelCheck.Reports != 1 {
		t.Errorf("daemon list %+v", infos)
	}
}

// Each report leaves one log entry with how the line to super went, and the
// list reply carries the check.
func TestModelWatch_EachReportIsLoggedWithItsOutcome(t *testing.T) {
	r := givenSeat(t)
	logs := newReportLog(t)
	r.write(toolSwitch(opus56, opus48))
	r.lines("sec was switched by Claude Code")
	if got := logs.wait(1); len(got) != 1 || !strings.Contains(got[0], "told_super="+DeliveryDelivered) || !strings.Contains(got[0], "by_tool=true") {
		t.Errorf("log entries %q", got)
	}
	infos, _, _ := r.tui.allPanesWithViews()
	if c := infos[0].ModelCheck; c == nil || c.Model.State != ModelDiffers || c.Reports != 1 {
		t.Errorf("list %+v", c)
	}
}

// reportLog collects the report entries of the TUI log as they are written.
type reportLog struct {
	t       *testing.T
	entries chan string
}

func newReportLog(t *testing.T) *reportLog {
	l := &reportLog{t: t, entries: make(chan string, 16)}
	captureLogs(t) // restores the logger when the test ends
	appLogger.mu.Lock()
	appLogger.logger = slog.New(slog.NewTextHandler(l, nil))
	appLogger.mu.Unlock()
	return l
}

func (l *reportLog) Write(b []byte) (int, error) {
	if strings.Contains(string(b), "a seat's model or effort changed") {
		l.entries <- string(b)
	}
	return len(b), nil
}

// wait returns the first n entries, and any more that are there already.
func (l *reportLog) wait(n int) []string {
	l.t.Helper()
	var got []string
	for len(got) < n || len(l.entries) > 0 {
		select {
		case e := <-l.entries:
			got = append(got, e)
		case <-time.After(5 * time.Second): // hang guard, not a timing
			l.t.Fatalf("%d of %d log entries", len(got), n)
		}
	}
	return got
}

package appserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ini-py2b: a pane's strip and unsent text reach the feed within seconds.

// textRig stands in for the rigs' TUIs: what each pane's texts are now, asked
// the marks of every question.
type textRig struct {
	*testing.T
	s     *Server
	b     *fakeBackend
	now   map[string][]PaneText // by rig root
	asked []string
	err   map[string]error
	seen  int // events read so far
}

func newTextRig(t *testing.T, rigs ...string) *textRig {
	r := &textRig{T: t, b: &fakeBackend{}, now: map[string][]PaneText{}, err: map[string]error{}}
	r.b.panes = map[string][]PaneState{}
	for _, name := range rigs {
		r.b.rigs = append(r.b.rigs, Rig{Name: name, Root: "/r/" + name})
		r.b.panes["/r/"+name] = []PaneState{}
	}
	r.b.texts = func(rg Rig, mark string) (string, []PaneText, error) {
		r.b.mu.Lock()
		defer r.b.mu.Unlock()
		r.asked = append(r.asked, rg.Name+" "+mark)
		if err := r.err[rg.Root]; err != nil {
			return "", nil, err
		}
		return fmt.Sprint("m", len(r.asked)), append([]PaneText(nil), r.now[rg.Root]...), nil
	}
	r.s = New(Config{Backend: r.b, Digest: shaToken(), HasToken: true, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }})
	r.s.Poll()
	return r
}

func text(name, draft string, strip ...string) PaneText {
	if strip == nil {
		strip = []string{}
	}
	return PaneText{Name: name, Strip: &strip, Draft: &draft}
}

func (r *textRig) ask() { r.s.askPaneTexts().Wait() }

// want is the pane_text events since the last call, as the phone gets them.
func (r *textRig) want(when string, events ...string) {
	r.Helper()
	var got []string
	all := eventsOf(r.s, 0, "pane_text")
	for _, e := range all[r.seen:] {
		raw, _ := json.Marshal(e.Data)
		got = append(got, string(raw))
	}
	r.seen = len(all)
	if strings.Join(got, "\n") != strings.Join(events, "\n") {
		r.Errorf("%s: the feed got\n%s\nwant\n%s", when, strings.Join(got, "\n"), strings.Join(events, "\n"))
	}
}

// Set, changed and cleared, typed and gone: each is one event with both whole
// values, null included. The first answer says nothing, and neither does one
// that reads as before.
func TestPaneText_EachChangeIsOneEventWithBothValues(t *testing.T) {
	r := newTextRig(t, "alpha")
	root := "/r/alpha"
	r.now[root] = []PaneText{text("eng1", ""), text("eng2", "half a thou", "kept")}
	r.ask()
	r.want("the first answer")
	r.ask()
	r.want("the same again")
	for _, c := range []struct {
		when string
		now  PaneText
		want string
	}{
		{"a strip set", text("eng1", "", "a <b>", "c"), `{"rig":"alpha","pane":"eng1","strip":["a \u003cb\u003e","c"],"draft":""}`},
		{"a strip cleared", text("eng1", ""), `{"rig":"alpha","pane":"eng1","strip":[],"draft":""}`},
		{"a text typed", text("eng1", "hel\nlo"), `{"rig":"alpha","pane":"eng1","strip":[],"draft":"hel\nlo"}`},
		{"not read", PaneText{Name: "eng1"}, `{"rig":"alpha","pane":"eng1","strip":null,"draft":null}`},
		{"a new pane", text("eng3", "x"), `{"rig":"alpha","pane":"eng3","strip":[],"draft":"x"}`},
	} {
		r.now[root] = []PaneText{c.now, text("eng2", "half a thou", "kept")}
		r.ask()
		r.want(c.when, c.want)
	}
	if got := strings.Join(r.asked[:3], ", "); got != "alpha , alpha m1, alpha m2" {
		t.Errorf("asked %q, want each question with the last answer's mark", got)
	}
}

// A window that restarts answers with every pane and a new mark: only what
// really differs is an event. One that fails is asked again with its mark.
func TestPaneText_ARestartedWindowMakesNoFalseChange(t *testing.T) {
	r := newTextRig(t, "alpha")
	root := "/r/alpha"
	r.now[root] = []PaneText{text("eng1", "", "a"), text("eng2", "")}
	r.ask()
	r.err[root] = fmt.Errorf("connection refused")
	r.ask()
	r.ask()
	delete(r.err, root)
	r.now[root] = []PaneText{text("eng1", "", "a"), text("eng2", "typed meanwhile")}
	r.ask()
	r.want("back", `{"rig":"alpha","pane":"eng2","strip":[],"draft":"typed meanwhile"}`)
	if got := r.asked[len(r.asked)-1]; got != "alpha m1" {
		t.Errorf("asked %q after the failures, want the last mark", got)
	}
}

// Each rig has its own panes and mark; one that does not answer holds up no
// other and is not asked a second time meanwhile.
func TestPaneText_ARigThatHangsHoldsUpNoOther(t *testing.T) {
	r := newTextRig(t, "alpha", "beta")
	r.now["/r/alpha"], r.now["/r/beta"] = []PaneText{text("eng1", "")}, []PaneText{text("eng1", "")}
	r.ask()
	answer, hang, asked := r.b.texts, make(chan struct{}), make(chan struct{}, 4)
	r.b.texts = func(rg Rig, mark string) (string, []PaneText, error) {
		if rg.Name == "alpha" {
			asked <- struct{}{}
			<-hang
		}
		defer func() { asked <- struct{}{} }()
		return answer(rg, mark)
	}
	r.now["/r/beta"] = []PaneText{text("eng1", "one")}
	first := r.s.askPaneTexts()
	<-asked
	<-asked
	r.b.mu.Lock()
	r.now["/r/beta"] = []PaneText{text("eng1", "two")}
	r.b.mu.Unlock()
	for { // until beta's first answer is said
		_, said, _ := r.s.Feed().Since(0)
		if len(eventsOf(r.s, 0, "pane_text")) > 0 {
			break
		}
		<-said
	}
	r.ask()
	r.want("alpha hanging", `{"rig":"beta","pane":"eng1","strip":[],"draft":"one"}`, `{"rig":"beta","pane":"eng1","strip":[],"draft":"two"}`)
	close(hang)
	first.Wait()
	alpha := 0
	for _, a := range r.asked {
		if strings.HasPrefix(a, "alpha") {
			alpha++
		}
	}
	if alpha != 2 {
		t.Errorf("alpha was asked %d times, want 2: not again while it hangs", alpha)
	}
}

// A window too old for the question: the pane poll compares what it has read,
// from a baseline of its own, and stops when a newer window answers.
func TestPaneText_AnOlderWindowIsComparedByThePoll(t *testing.T) {
	r := newTextRig(t, "alpha")
	root := "/r/alpha"
	poll := func(p PaneText) {
		r.b.mu.Lock()
		r.b.panes[root] = []PaneState{{Name: p.Name, State: "idle", Strip: p.Strip, Draft: p.Draft}}
		r.b.mu.Unlock()
		r.s.Poll()
	}
	poll(text("eng1", "", "never compared"))
	r.want("before it is known to be old")
	r.err[root] = ErrNoPaneText
	r.ask()
	poll(text("eng1", "", "a"))
	r.want("the first poll after")
	poll(text("eng1", "", "b"))
	r.want("a change", `{"rig":"alpha","pane":"eng1","strip":["b"],"draft":""}`)
	poll(text("eng1", "", "b"))
	r.want("no change")
	delete(r.err, root)
	r.now[root] = []PaneText{text("eng1", "", "c")}
	r.ask()
	r.want("a newer window answers", `{"rig":"alpha","pane":"eng1","strip":["c"],"draft":""}`)
	poll(text("eng1", "", "b"))
	r.want("the poll no longer compares")
}

// Nobody on the feed: no rig is asked anything. A phone joins: asked at once,
// then every two seconds and never sooner, and not after it left.
func TestPaneText_AskedOnlyWhileAPhoneListens(t *testing.T) {
	r := newTextRig(t, "alpha")
	clk := &lockedClock{t: time.Unix(1_800_000_000, 0)}
	ticks := make(chan time.Time)
	waits := make(chan time.Duration, 64)
	r.s = New(Config{Backend: r.b, Digest: shaToken(), HasToken: true, Now: clk.Now,
		After: func(d time.Duration) <-chan time.Time { waits <- d; return ticks }})
	r.s.Poll()
	asked := make(chan struct{}, 64)
	answer := r.b.texts
	r.b.texts = func(rg Rig, mark string) (string, []PaneText, error) { asked <- struct{}{}; return answer(rg, mark) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.s.RunPaneText(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	// questions is how many were asked since the last call, once none is still
	// on its way: each runs on a goroutine of its own.
	questions := func() (n int) {
		for busy := true; busy; runtime.Gosched() {
			r.s.texts.mu.Lock()
			busy = r.s.texts.rig("/r/alpha").asking
			r.s.texts.mu.Unlock()
		}
		for ; len(asked) > 0; n++ {
			<-asked
		}
		return n
	}
	round := func(after time.Duration) {
		clk.Add(after)
		ticks <- clk.Now()
		if d := <-waits; d != PaneTextEvery {
			t.Errorf("waits %v, want %v", d, PaneTextEvery)
		}
	}
	<-waits
	for range 5 {
		round(PaneTextEvery)
	}
	if n := questions(); n != 0 {
		t.Fatalf("asked %d times with nobody on the feed", n)
	}

	hs := httptest.NewServer(r.s.Handler())
	defer hs.Close()
	phone, leave := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(phone, "GET", hs.URL+"/v1/feed", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	<-waits // it went round at once, with no tick
	if n := questions(); n != 1 {
		t.Errorf("asked %d times when a phone joined, want once", n)
	}
	round(PaneTextEvery / 2)
	if n := questions(); n != 0 {
		t.Error("asked again after one second")
	}
	round(PaneTextEvery / 2)
	if n := questions(); n != 1 {
		t.Errorf("asked %d times after two seconds, want once", n)
	}
	leave()
	hs.Close() // returns when the stream has ended
	for range 3 {
		round(PaneTextEvery)
	}
	if n := questions(); n != 0 {
		t.Errorf("asked %d times after the phone left", n)
	}
}

// A phone that comes back gets what changed while it was away: from the feed's
// replay, and from the first question for what changed with nobody listening.
func TestPaneText_APhoneThatComesBackHearsOfIt(t *testing.T) {
	r := newTextRig(t, "alpha")
	r.now["/r/alpha"] = []PaneText{text("eng1", "")}
	r.ask()
	r.now["/r/alpha"] = []PaneText{text("eng1", "", "while away")}
	r.ask()
	events, _, lost := r.s.Feed().Since(0)
	if lost || len(events) == 0 || events[len(events)-1].Type != "pane_text" {
		t.Errorf("the replay holds %+v", events)
	}
	r.want("asked again", `{"rig":"alpha","pane":"eng1","strip":["while away"],"draft":""}`)
}

// The questions do not grow with the panes: one a rig, whatever it holds.
func TestPaneText_OneQuestionForAnyNumberOfPanes(t *testing.T) {
	for _, n := range []int{1, 10, 40} {
		r := newTextRig(t, "alpha")
		for i := range n {
			r.now["/r/alpha"] = append(r.now["/r/alpha"], text(fmt.Sprint("eng", i), ""))
		}
		polls := r.b.paneCalls
		for range 5 {
			r.ask()
		}
		if len(r.asked) != 5 || r.b.paneCalls != polls || r.b.statusCalls != 0 || r.b.screenCalls != 0 {
			t.Errorf("%d panes: %d questions, %d lists, %d statuses, %d screens in five rounds; want 5 and none", n, len(r.asked), r.b.paneCalls-polls, r.b.statusCalls, r.b.screenCalls)
		}
	}
}

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func quiet(string, ...any)               {}
func newTestApp(t *testing.T, dir string) (*App, *fakeClock) {
	t.Helper()
	a := NewApp(dir, 250*time.Millisecond, quiet)
	fc := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	a.now = fc.now
	t.Cleanup(a.Close)
	return a, fc
}

func do(t *testing.T, a *App, addr string, args ...any) {
	t.Helper()
	if _, err := a.Apply(addr, args); err != nil {
		t.Fatalf("%s %v: %v", addr, args, err)
	}
}

func TestPageCommands(t *testing.T) {
	a, fc := newTestApp(t, "")
	step := func() { fc.add(time.Second) }
	do(t, a, "/relay/page/next")
	step()
	do(t, a, "/relay/page/next")
	if p := a.Snapshot().State.Page; p != 3 {
		t.Fatalf("page %d, want 3", p)
	}
	step()
	do(t, a, "/relay/page/prev")
	do(t, a, "/relay/page/set", int64(42))
	if p := a.Snapshot().State.Page; p != 42 {
		t.Fatalf("page %d, want 42", p)
	}
	do(t, a, "/relay/page/set", "7") // QLab may send numbers as text
	do(t, a, "relay/page/set", float64(8))
	do(t, a, "/RELAY/PAGE/SET/", int64(9))
	if p := a.Snapshot().State.Page; p != 9 {
		t.Fatalf("page %d, want 9", p)
	}
	do(t, a, "/relay/page/set", int64(-5))
	if p := a.Snapshot().State.Page; p != 1 {
		t.Fatalf("page %d, want clamp to 1", p)
	}
	do(t, a, "/relay/page/prev")
	if p := a.Snapshot().State.Page; p != 1 {
		t.Fatalf("page %d, want to stay at 1", p)
	}
	if _, err := a.Apply("/relay/page/set", nil); err == nil {
		t.Error("page/set without a number should fail")
	}
	if _, err := a.Apply("/relay/nonsense", nil); err == nil {
		t.Error("unknown command should fail")
	}
}

func TestDebounce(t *testing.T) {
	a, fc := newTestApp(t, "")
	do(t, a, "/relay/page/next")
	fc.add(100 * time.Millisecond)
	do(t, a, "/relay/page/next") // bounce: ignored
	if p := a.Snapshot().State.Page; p != 2 {
		t.Fatalf("page %d, want 2 (second press ignored)", p)
	}
	fc.add(300 * time.Millisecond)
	do(t, a, "/relay/page/next")
	if p := a.Snapshot().State.Page; p != 3 {
		t.Fatalf("page %d, want 3", p)
	}
	// A correction straight after a press is never debounced.
	do(t, a, "/relay/page/set", int64(10))
	do(t, a, "/relay/page/prev")
	if p := a.Snapshot().State.Page; p != 9 {
		t.Fatalf("page %d, want 9", p)
	}
}

func TestPageClampToShow(t *testing.T) {
	a, fc := newTestApp(t, "")
	if err := a.SetShow(testShow(t)); err != nil {
		t.Fatal(err)
	}
	do(t, a, "/relay/page/set", int64(500))
	if p := a.Snapshot().State.Page; p != 40 {
		t.Fatalf("page %d, want 40", p)
	}
	fc.add(time.Second)
	do(t, a, "/relay/page/next")
	if p := a.Snapshot().State.Page; p != 40 {
		t.Fatalf("page %d, want to stay at 40", p)
	}
	// Shortening the script pulls the page back inside it.
	s := testShow(t)
	s.LastPage = 30
	if err := a.SetShow(s); err != nil {
		t.Fatal(err)
	}
	if p := a.Snapshot().State.Page; p != 30 {
		t.Fatalf("page %d, want 30", p)
	}
}

func TestSceneCommands(t *testing.T) {
	a, _ := newTestApp(t, "")
	if err := a.SetShow(testShow(t)); err != nil {
		t.Fatal(err)
	}
	page := func() int { return a.Snapshot().State.Page }
	do(t, a, "/relay/scene/next")
	if page() != 5 {
		t.Fatalf("page %d, want 5", page())
	}
	do(t, a, "/relay/scene/next")
	do(t, a, "/relay/scene/next")
	do(t, a, "/relay/scene/next") // already in the last scene
	if page() != 16 {
		t.Fatalf("page %d, want 16", page())
	}
	do(t, a, "/relay/scene/prev")
	if page() != 12 {
		t.Fatalf("page %d, want 12", page())
	}
	do(t, a, "/relay/scene/set", int64(1), int64(2))
	if page() != 5 {
		t.Fatalf("page %d, want 5 (act 1 scene 2)", page())
	}
	do(t, a, "/relay/act/set", int64(2))
	if page() != 12 {
		t.Fatalf("page %d, want 12 (start of act 2)", page())
	}
	do(t, a, "/relay/scene/set", "4")
	if page() != 16 {
		t.Fatalf("page %d, want 16", page())
	}
	if _, err := a.Apply("/relay/scene/set", []any{"99"}); err == nil {
		t.Error("unknown scene should fail")
	}
}

func TestManualScene(t *testing.T) {
	a, _ := newTestApp(t, "")
	do(t, a, "/relay/scene/set", int64(2), int64(3))
	if l := a.Snapshot().Info.Line; l != "Page 1, Scene 3, Act 2." {
		t.Fatalf("line %q", l)
	}
	do(t, a, "/relay/scene/next")
	if s := a.Snapshot().State.ManualScene; s != "4" {
		t.Fatalf("scene %q, want 4", s)
	}
}

func TestModesAndMessages(t *testing.T) {
	a, fc := newTestApp(t, "")
	do(t, a, "/relay/mode", "paused", "Tech rehearsal")
	st := a.Snapshot().State
	if st.Mode != ModePaused || st.PauseText != "Tech rehearsal" {
		t.Fatalf("got %+v", st)
	}
	do(t, a, "/relay/cover")
	st = a.Snapshot().State
	if st.Mode != ModeCovered || st.PauseText != defaultPauseText {
		t.Fatalf("got %+v", st)
	}
	do(t, a, "/relay/hide")
	do(t, a, "/relay/mode", "live")
	if _, err := a.Apply("/relay/mode", []any{"sideways"}); err == nil {
		t.Error("bad mode should fail")
	}
	if _, err := a.Apply("/relay/mode", nil); err == nil {
		t.Error("mode without argument should fail")
	}

	do(t, a, "/relay/message", "Beginners\nplease\x07", int64(30))
	st = a.Snapshot().State
	if st.Message != "Beginners please" || st.MessageUntil != fc.t.UnixMilli()+30000 {
		t.Fatalf("got %+v", st)
	}
	fc.add(31 * time.Second)
	a.expireMessage()
	if m := a.Snapshot().State.Message; m != "" {
		t.Fatalf("message %q should have expired", m)
	}
	do(t, a, "/relay/message", "Stay")
	do(t, a, "/relay/message/clear")
	if m := a.Snapshot().State.Message; m != "" {
		t.Fatalf("message %q should be cleared", m)
	}
}

func TestClocks(t *testing.T) {
	a, fc := newTestApp(t, "")
	elapsed := func(c Clock) int64 {
		if c.Running {
			return c.Accum + fc.t.UnixMilli() - c.StartedAt
		}
		return c.Accum
	}
	min := int64(60 * 1000)
	check := func(when string, show, act int64, running bool) {
		t.Helper()
		st := a.Snapshot().State
		if got := elapsed(st.ShowClock); got != show*min {
			t.Errorf("%s: show clock %d ms, want %d min", when, got, show)
		}
		if got := elapsed(st.ActClock); got != act*min {
			t.Errorf("%s: act clock %d ms, want %d min", when, got, act)
		}
		if st.ShowClock.Running != running || st.ActClock.Running != running {
			t.Errorf("%s: running = %v/%v, want both %v", when, st.ShowClock.Running, st.ActClock.Running, running)
		}
	}
	do(t, a, "/relay/clock/start") // curtain up
	fc.add(10 * time.Minute)
	check("during act 1", 10, 10, true)
	do(t, a, "/relay/clock/pause") // a show stop: both pause
	fc.add(3 * time.Minute)
	check("show stop", 10, 10, false)
	do(t, a, "/relay/clock/start") // resume the same act
	fc.add(20 * time.Minute)
	check("end of act 1", 30, 30, true)
	do(t, a, "/relay/clock/pause") // interval
	fc.add(15 * time.Minute)
	check("interval", 30, 30, false)
	do(t, a, "/relay/clock/act") // new act from paused: restarts both, act from zero
	fc.add(5 * time.Minute)
	check("act 2", 35, 5, true)
	do(t, a, "/relay/clock/act") // new act while running: a lap, show clock carries on
	fc.add(2 * time.Minute)
	check("act 3", 37, 2, true)
	do(t, a, "/relay/clock/reset")
	check("reset", 0, 0, false)
	do(t, a, "/relay/clock/act") // new act from zero also starts the show
	fc.add(time.Minute)
	check("fresh start via new act", 1, 1, true)
}

func TestPersistence(t *testing.T) {
	dir := t.TempDir()
	a := NewApp(dir, 0, quiet)
	if err := a.SetShow(testShow(t)); err != nil {
		t.Fatal(err)
	}
	l := DefaultLayout()
	l.Width, l.Height = 1280, 720
	if err := a.SetLayout(l); err != nil {
		t.Fatal(err)
	}
	do(t, a, "/relay/page/set", int64(14))
	do(t, a, "/relay/pause", "Hold")
	do(t, a, "/relay/clock/act/start")
	before := a.Snapshot()
	a.Close()

	b := NewApp(dir, 0, quiet)
	defer b.Close()
	after := b.Snapshot()
	if after.State != before.State {
		t.Fatalf("state not restored:\n got %+v\nwant %+v", after.State, before.State)
	}
	if after.Info.Line != "Page 14, Scene 3, Act 2. Two pages to Scene 4." {
		t.Errorf("line %q", after.Info.Line)
	}
	if after.Layout.Width != 1280 || after.Layout.Elements["page"].W == 0 {
		t.Errorf("layout not restored: %+v", after.Layout)
	}
}

func TestCorruptFilesAreSurvivable(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"state.json", "show.json", "layout.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(`{"page": "oops`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := NewApp(dir, 0, quiet)
	defer a.Close()
	s := a.Snapshot()
	if s.State.Page != 1 || s.State.Mode != ModeLive || s.Layout.Width != 1920 {
		t.Fatalf("expected defaults, got %+v", s.State)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json.bad")); err != nil {
		t.Error("corrupt state file should be kept as state.json.bad")
	}
	do(t, a, "/relay/page/set", int64(3)) // and it still works
}

func TestOutOfRangeSavedState(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"page": -9, "mode": "wat", "pauseText": ""}`), 0o644)
	os.WriteFile(filepath.Join(dir, "layout.json"), []byte(`{"width": 5, "elements": {"page": {"x": -50, "w": 99999, "color": "red"}, "bogus": {}}}`), 0o644)
	a := NewApp(dir, 0, quiet)
	defer a.Close()
	s := a.Snapshot()
	if s.State.Page != 1 || s.State.Mode != ModeLive || s.State.PauseText != defaultPauseText {
		t.Fatalf("state not repaired: %+v", s.State)
	}
	if len(s.Layout.Elements) != len(elementKeys) {
		t.Fatalf("layout has %d elements, want %d", len(s.Layout.Elements), len(elementKeys))
	}
	p := s.Layout.Elements["page"]
	if p.X < 0 || p.X+p.W > s.Layout.Width || !hexColor.MatchString(p.Color) || s.Layout.Width < 320 {
		t.Fatalf("layout not repaired: %+v in %dx%d", p, s.Layout.Width, s.Layout.Height)
	}
}

func TestSubscribersAreNotified(t *testing.T) {
	a, _ := newTestApp(t, "")
	ch := a.Subscribe()
	defer a.Unsubscribe(ch)
	do(t, a, "/relay/page/next")
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("no notification")
	}
	do(t, a, "/relay/ping") // changes nothing, so no wake-up
	select {
	case <-ch:
		t.Fatal("unexpected notification")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestPermanentLogSurvivesDeletion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	w := &appendFile{path: path}
	w.Write([]byte("one\n"))
	w.Write([]byte("two\n"))
	if b, _ := os.ReadFile(path); string(b) != "one\ntwo\n" {
		t.Fatalf("got %q", b)
	}
	os.Remove(path)
	w.Write([]byte("three\n"))
	if b, _ := os.ReadFile(path); string(b) != "three\n" {
		t.Fatalf("after deletion got %q", b)
	}
	// An unwritable location must not return an error to the logger.
	bad := &appendFile{path: filepath.Join(path, "nope", "log.txt")}
	if n, err := bad.Write([]byte("x")); n != 1 || err != nil {
		t.Fatalf("unwritable path: %d, %v", n, err)
	}
}

func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Relay log.txt")
	w := &appendFile{path: path, max: 100, keep: 2}
	line := []byte("0123456789012345678901234567890123456789\n") // 41 bytes
	for i := 0; i < 50; i++ {
		w.Write(line)
	}
	var total int64
	entries, _ := os.ReadDir(dir)
	names := map[string]bool{}
	for _, e := range entries {
		st, _ := e.Info()
		if st.Size() > 100 {
			t.Errorf("%s is %d bytes, over the limit", e.Name(), st.Size())
		}
		total += st.Size()
		names[e.Name()] = true
	}
	if len(names) != 3 || !names["Relay log.txt"] || !names["Relay log.1.txt"] || !names["Relay log.2.txt"] {
		t.Fatalf("files: %v", names)
	}
	if total > 300 {
		t.Errorf("total %d bytes, want at most 300", total)
	}
	// A single line larger than the limit is still written, not looped on.
	big := &appendFile{path: filepath.Join(dir, "big.txt"), max: 10, keep: 1}
	big.Write(line)
	big.Write(line)
	if b, _ := os.ReadFile(big.path); len(b) != len(line) {
		t.Errorf("big line: file is %d bytes", len(b))
	}
}

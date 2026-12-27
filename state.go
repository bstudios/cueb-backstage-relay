package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ModeLive    = "live"    // normal tracking display
	ModePaused  = "paused"  // tracking replaced by a "relay paused" label
	ModeCovered = "covered" // full-frame card over the video
	ModeHidden  = "hidden"  // nothing shown (camera only)

	defaultPauseText = "Relay paused"
)

// Clock is a stopwatch that survives restarts because it stores wall-clock times.
type Clock struct {
	Running   bool  `json:"running"`
	StartedAt int64 `json:"startedAt"` // unix milliseconds, valid while running
	Accum     int64 `json:"accum"`     // milliseconds banked before StartedAt
}

func (c *Clock) start(now int64) {
	if !c.Running {
		c.Running, c.StartedAt = true, now
	}
}

func (c *Clock) stop(now int64) {
	if c.Running {
		if now > c.StartedAt {
			c.Accum += now - c.StartedAt
		}
		c.Running = false
	}
}

func (c *Clock) reset() { *c = Clock{} }

// State is everything that changes during a performance. It is saved to disk
// on every change so that a restart resumes exactly where the show was.
type State struct {
	Page         int    `json:"page"`
	Mode         string `json:"mode"`
	PauseText    string `json:"pauseText"`
	Message      string `json:"message"`
	MessageUntil int64  `json:"messageUntil"` // unix ms; 0 = until cleared
	ManualAct    int    `json:"manualAct"`
	ManualScene  string `json:"manualScene"`
	ShowClock    Clock  `json:"showClock"`
	ActClock     Clock  `json:"actClock"`
	QR           bool   `json:"qr"`
}

func defaultState() State {
	return State{Page: 1, Mode: ModeLive, PauseText: defaultPauseText}
}

func (s *State) normalize(lastPage int) {
	hi := maxPage
	if lastPage > 0 {
		hi = lastPage
	}
	if s.Page < 1 {
		s.Page = 1
	}
	if s.Page > hi {
		s.Page = hi
	}
	switch s.Mode {
	case ModeLive, ModePaused, ModeCovered, ModeHidden:
	default:
		s.Mode = ModeLive
	}
	s.PauseText = cleanText(s.PauseText, 80)
	if s.PauseText == "" {
		s.PauseText = defaultPauseText
	}
	s.Message = cleanText(s.Message, maxTextLen)
	s.ManualScene = cleanText(s.ManualScene, 20)
	if s.ManualAct < 0 || s.ManualAct > 99 {
		s.ManualAct = 0
	}
}

// LastOSC records the most recent OSC packet, for the pre-show link check.
type LastOSC struct {
	At      int64  `json:"at"`
	From    string `json:"from"`
	Address string `json:"address"`
	OK      bool   `json:"ok"`
	Count   int64  `json:"count"`
}

// Snapshot is the complete picture sent to every browser. It is always sent
// whole, never as a difference, so a client that missed updates cannot drift.
type Snapshot struct {
	Seq     uint64   `json:"seq"`
	Build   string   `json:"build"`
	Now     int64    `json:"now"`
	State   State    `json:"state"`
	Info    Info     `json:"info"`
	Layout  Layout   `json:"layout"`
	LastOSC LastOSC  `json:"lastOSC"`
	URLs    []string `json:"urls"`
	OSCPort int      `json:"oscPort"`
}

// App holds the live state and is safe for concurrent use.
type App struct {
	mu       sync.Mutex
	state    State
	show     Show
	layout   Layout
	seq      uint64
	lastOSC  LastOSC
	lastNext time.Time
	lastPrev time.Time
	msgTimer *time.Timer
	subs     map[chan struct{}]struct{}

	dir      string // data directory; empty = do not persist
	debounce time.Duration
	now      func() time.Time
	logf     func(format string, args ...any)
	build    string
	httpPort int
	oscPort  int

	saveCh   chan struct{}
	saveDone chan struct{}
	closed   bool
}

// NewApp loads saved data from dir (or starts fresh) and starts the saver.
func NewApp(dir string, debounce time.Duration, logf func(string, ...any)) *App {
	a := &App{
		dir: dir, debounce: debounce, now: time.Now, logf: logf,
		subs:     map[chan struct{}]struct{}{},
		saveCh:   make(chan struct{}, 1),
		saveDone: make(chan struct{}),
		build:    version + "-" + strconv.FormatInt(time.Now().UnixNano(), 36),
	}
	a.state = defaultState()
	a.layout = DefaultLayout()
	a.show = Show{}
	if dir != "" {
		a.loadFile("show.json", &a.show)
		if err := a.show.Normalize(); err != nil {
			logf("show.json is invalid (%v); starting with an empty show", err)
			a.quarantine("show.json")
			a.show = Show{}
		}
		a.loadFile("layout.json", &a.layout)
		a.loadFile("state.json", &a.state)
	}
	_ = a.show.Normalize()
	a.layout.Normalize()
	a.state.normalize(a.show.LastPage)
	a.armMessageTimerLocked()
	go a.saver()
	return a
}

func (a *App) loadFile(name string, v any) {
	path := filepath.Join(a.dir, name)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		// Decode into a copy so a half-valid file cannot leave v half-filled.
		tmp := cloneViaJSON(v)
		if err = json.Unmarshal(b, tmp); err == nil {
			copyViaJSON(tmp, v)
			return
		}
	}
	a.logf("could not read %s (%v); using defaults", name, err)
	a.quarantine(name)
}

func cloneViaJSON(v any) any {
	switch v.(type) {
	case *State:
		s := defaultState()
		return &s
	case *Layout:
		return &Layout{}
	case *Show:
		return &Show{}
	}
	return v
}

func copyViaJSON(src, dst any) {
	switch d := dst.(type) {
	case *State:
		*d = *src.(*State)
	case *Layout:
		*d = *src.(*Layout)
	case *Show:
		*d = *src.(*Show)
	}
}

// quarantine moves a bad file aside so it can be inspected later.
func (a *App) quarantine(name string) {
	path := filepath.Join(a.dir, name)
	_ = os.Rename(path, path+".bad")
}

// saver writes state.json whenever it changes, coalescing bursts.
func (a *App) saver() {
	defer close(a.saveDone)
	for range a.saveCh {
		a.saveState()
	}
}

func (a *App) saveState() {
	if a.dir == "" {
		return
	}
	a.mu.Lock()
	st := a.state
	a.mu.Unlock()
	if err := writeJSONAtomic(filepath.Join(a.dir, "state.json"), st); err != nil {
		a.logf("could not save state: %v", err)
	}
}

// Close flushes state to disk. The App must not be used afterwards.
func (a *App) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	close(a.saveCh)
	a.mu.Unlock()
	<-a.saveDone
	a.saveState()
}

// writeJSONAtomic writes to a temporary file, syncs it, then renames it over
// the target, so a crash or power cut never leaves a half-written file.
func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// changedLocked bumps the sequence, wakes every browser and schedules a save.
func (a *App) changedLocked() {
	a.seq++
	a.notifyLocked()
	if a.closed {
		return
	}
	select {
	case a.saveCh <- struct{}{}:
	default:
	}
}

func (a *App) notifyLocked() {
	for ch := range a.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Subscribe returns a channel that receives a tick whenever the snapshot changes.
func (a *App) Subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	a.mu.Lock()
	a.subs[ch] = struct{}{}
	a.mu.Unlock()
	return ch
}

func (a *App) Unsubscribe(ch chan struct{}) {
	a.mu.Lock()
	delete(a.subs, ch)
	a.mu.Unlock()
}

func (a *App) nowMs() int64 { return a.now().UnixMilli() }

// Snapshot returns the complete current picture.
func (a *App) Snapshot() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return Snapshot{
		Seq: a.seq, Build: a.build, Now: a.nowMs(),
		State:   a.state,
		Info:    a.show.Resolve(a.state.Page, a.state.ManualAct, a.state.ManualScene),
		Layout:  a.layout, // maps are replaced wholesale on update, never mutated
		LastOSC: a.lastOSC,
		URLs:    adminURLs(a.httpPort),
		OSCPort: a.oscPort,
	}
}

// NoteOSC records that an OSC packet arrived, whether or not it was understood.
func (a *App) NoteOSC(from, address string, ok bool) {
	a.mu.Lock()
	a.lastOSC = LastOSC{At: a.nowMs(), From: from, Address: address, OK: ok, Count: a.lastOSC.Count + 1}
	a.notifyLocked()
	a.mu.Unlock()
}

func (a *App) GetShow() Show {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.show
}

// SetShow validates, saves and applies new show data.
func (a *App) SetShow(s Show) error {
	if err := s.Normalize(); err != nil {
		return err
	}
	if a.dir != "" {
		if err := writeJSONAtomic(filepath.Join(a.dir, "show.json"), s); err != nil {
			return fmt.Errorf("could not save: %w", err)
		}
	}
	a.mu.Lock()
	a.show = s
	a.state.normalize(s.LastPage)
	a.changedLocked()
	a.mu.Unlock()
	return nil
}

func (a *App) GetLayout() Layout {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.layout
}

// SetLayout repairs, saves and applies a new layout.
func (a *App) SetLayout(l Layout) error {
	l.Normalize()
	if a.dir != "" {
		if err := writeJSONAtomic(filepath.Join(a.dir, "layout.json"), l); err != nil {
			return fmt.Errorf("could not save: %w", err)
		}
	}
	a.mu.Lock()
	a.layout = l
	a.changedLocked()
	a.mu.Unlock()
	return nil
}

// Preview returns the status line for every page, for the show editor.
func (a *App) Preview() []Info {
	a.mu.Lock()
	defer a.mu.Unlock()
	last := a.show.LastPage
	if last == 0 {
		for _, sc := range a.show.Scenes {
			if sc.Page > last {
				last = sc.Page
			}
		}
		for k := range a.show.Pages {
			if n, _ := strconv.Atoi(k); n > last {
				last = n
			}
		}
	}
	out := make([]Info, 0, last)
	for p := 1; p <= last; p++ {
		out = append(out, a.show.Resolve(p, 0, ""))
	}
	return out
}

func (a *App) pageLimitLocked() int {
	if a.show.LastPage > 0 {
		return a.show.LastPage
	}
	return maxPage
}

func (a *App) setPageLocked(p int) {
	if p < 1 {
		p = 1
	}
	if hi := a.pageLimitLocked(); p > hi {
		p = hi
	}
	a.state.Page = p
}

// sceneIndexLocked returns the index of the scene containing the current page, or -1.
func (a *App) sceneIndexLocked() int {
	sc := a.show.Scenes
	return sort.Search(len(sc), func(i int) bool { return sc[i].Page > a.state.Page }) - 1
}

// Apply runs one command. The address is an OSC address such as
// /relay/page/next; the same path serves OSC packets and the web pages.
// It returns a short description of the result for the log.
func (a *App) Apply(address string, args []any) (string, error) {
	cmd := strings.Trim(strings.ToLower(strings.TrimSpace(address)), "/")
	cmd = strings.TrimPrefix(cmd, "relay/")

	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	nowMs := now.UnixMilli()
	st := &a.state
	before := *st

	switch cmd {
	case "ping":
		return "pong", nil

	case "page/next":
		if a.debounce > 0 && !a.lastNext.IsZero() && now.Sub(a.lastNext) < a.debounce && now.Sub(a.lastNext) >= 0 {
			return fmt.Sprintf("ignored (double press), page %d", st.Page), nil
		}
		a.lastNext = now
		a.setPageLocked(st.Page + 1)
	case "page/prev", "page/previous", "page/back":
		if a.debounce > 0 && !a.lastPrev.IsZero() && now.Sub(a.lastPrev) < a.debounce && now.Sub(a.lastPrev) >= 0 {
			return fmt.Sprintf("ignored (double press), page %d", st.Page), nil
		}
		a.lastPrev = now
		a.setPageLocked(st.Page - 1)
	case "page/set", "page":
		n, ok := argInt(args, 0)
		if !ok {
			return "", errors.New("page/set needs a page number")
		}
		a.setPageLocked(n)

	case "scene/next":
		if len(a.show.Scenes) > 0 {
			if i := a.sceneIndexLocked(); i+1 < len(a.show.Scenes) {
				a.setPageLocked(a.show.Scenes[i+1].Page)
			}
		} else {
			n, _ := strconv.Atoi(st.ManualScene)
			st.ManualScene = strconv.Itoa(n + 1)
		}
	case "scene/prev", "scene/previous", "scene/back":
		if len(a.show.Scenes) > 0 {
			if i := a.sceneIndexLocked(); i > 0 {
				a.setPageLocked(a.show.Scenes[i-1].Page)
			} else if i == 0 {
				a.setPageLocked(a.show.Scenes[0].Page)
			}
		} else if n, _ := strconv.Atoi(st.ManualScene); n > 1 {
			st.ManualScene = strconv.Itoa(n - 1)
		}
	case "scene/set", "scene":
		// One argument is a scene; two are act then scene.
		act, haveAct := 0, false
		label, ok := argString(args, 0)
		if len(args) >= 2 {
			act, haveAct = argInt(args, 0)
			label, ok = argString(args, 1)
		}
		label = cleanText(label, 20)
		if !ok || label == "" || (len(args) >= 2 && !haveAct) {
			return "", errors.New("scene/set needs a scene, or an act and a scene")
		}
		if len(a.show.Scenes) > 0 {
			if !haveAct {
				if i := a.sceneIndexLocked(); i >= 0 {
					act = a.show.Scenes[i].Act
				}
			}
			found := -1
			for i, sc := range a.show.Scenes {
				if strings.EqualFold(sc.Scene, label) && (sc.Act == act || (!haveAct && found < 0)) {
					found = i
					if sc.Act == act {
						break
					}
				}
			}
			if found < 0 {
				return "", fmt.Errorf("no scene %q in the show data", label)
			}
			a.setPageLocked(a.show.Scenes[found].Page)
		} else {
			st.ManualScene = label
			if haveAct && act >= 0 && act <= 99 {
				st.ManualAct = act
			}
		}
	case "act/set", "act":
		n, ok := argInt(args, 0)
		if !ok || n < 0 || n > 99 {
			return "", errors.New("act/set needs an act number")
		}
		if len(a.show.Scenes) > 0 {
			found := false
			for _, sc := range a.show.Scenes {
				if sc.Act == n {
					a.setPageLocked(sc.Page)
					found = true
					break
				}
			}
			if !found {
				return "", fmt.Errorf("no act %d in the show data", n)
			}
		} else {
			st.ManualAct = n
		}

	case "mode", "mode/set":
		name, _ := argString(args, 0)
		mode, ok := parseMode(name)
		if !ok {
			return "", errors.New("mode must be live, paused, covered or hidden")
		}
		a.setModeLocked(mode, args[1:])
	case "live", "resume", "mode/live":
		a.setModeLocked(ModeLive, nil)
	case "pause", "paused", "mode/paused":
		a.setModeLocked(ModePaused, args)
	case "cover", "covered", "mode/covered":
		a.setModeLocked(ModeCovered, args)
	case "hide", "hidden", "mode/hidden":
		a.setModeLocked(ModeHidden, nil)

	case "message", "message/set":
		text, _ := argString(args, 0)
		text = cleanText(text, maxTextLen)
		st.Message, st.MessageUntil = text, 0
		if secs, ok := argInt(args, 1); ok && secs > 0 && text != "" {
			if secs > 86400 {
				secs = 86400
			}
			st.MessageUntil = nowMs + int64(secs)*1000
		}
		a.armMessageTimerLocked()
	case "message/clear":
		st.Message, st.MessageUntil = "", 0
		a.armMessageTimerLocked()

	// The clocks work like a stopwatch with laps: start and pause act on both
	// together, and a new act is a lap that zeroes only the act clock.
	case "clock/start", "clock/resume", "clock/show/start":
		st.ShowClock.start(nowMs)
		st.ActClock.start(nowMs)
	case "clock/pause", "clock/stop", "clock/show/stop", "clock/act/stop":
		st.ShowClock.stop(nowMs)
		st.ActClock.stop(nowMs)
	case "clock/act", "clock/act/new", "clock/act/start", "clock/lap":
		// Works whether running or paused: after an interval, this alone
		// restarts both clocks with the act clock at zero.
		st.ActClock.reset()
		st.ActClock.start(nowMs)
		st.ShowClock.start(nowMs)
	case "clock/reset", "clock/show/reset", "clock/act/reset":
		st.ShowClock.reset()
		st.ActClock.reset()

	case "qr", "qr/set":
		if len(args) == 0 {
			st.QR = !st.QR
		} else if on, ok := argOnOff(args, 0); ok {
			st.QR = on
		} else {
			return "", errors.New("qr needs on or off")
		}
	case "qr/on":
		st.QR = true
	case "qr/off":
		st.QR = false

	case "reset":
		// Pre-show reset: back to page 1 with clocks at zero.
		*st = defaultState()
		a.armMessageTimerLocked()

	default:
		return "", fmt.Errorf("unknown command %q", address)
	}

	if *st != before {
		a.changedLocked()
	}
	return a.describeLocked(), nil
}

func (a *App) setModeLocked(mode string, textArgs []any) {
	a.state.Mode = mode
	if mode == ModePaused || mode == ModeCovered {
		text, _ := argString(textArgs, 0)
		if text = cleanText(text, 80); text == "" {
			text = defaultPauseText
		}
		a.state.PauseText = text
	}
}

func parseMode(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "live", "on", "resume":
		return ModeLive, true
	case "paused", "pause":
		return ModePaused, true
	case "covered", "cover", "card":
		return ModeCovered, true
	case "hidden", "hide", "off", "blank":
		return ModeHidden, true
	}
	return "", false
}

func argOnOff(args []any, i int) (bool, bool) {
	if i >= len(args) {
		return false, false
	}
	if s, ok := args[i].(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "on", "true", "yes", "show", "1":
			return true, true
		case "off", "false", "no", "hide", "0":
			return false, true
		}
		return false, false
	}
	n, ok := argInt(args, i)
	return n != 0, ok
}

func (a *App) describeLocked() string {
	s := fmt.Sprintf("page %d, mode %s", a.state.Page, a.state.Mode)
	if a.state.Message != "" {
		s += fmt.Sprintf(", message %q", a.state.Message)
	}
	return s
}

// armMessageTimerLocked schedules the automatic clearing of a timed message.
func (a *App) armMessageTimerLocked() {
	if a.msgTimer != nil {
		a.msgTimer.Stop()
		a.msgTimer = nil
	}
	if a.state.Message == "" || a.state.MessageUntil == 0 {
		return
	}
	d := time.Duration(a.state.MessageUntil-a.nowMs()) * time.Millisecond
	if d < 0 {
		d = 0
	}
	a.msgTimer = time.AfterFunc(d, a.expireMessage)
}

func (a *App) expireMessage() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Message != "" && a.state.MessageUntil != 0 && a.nowMs() >= a.state.MessageUntil {
		a.state.Message, a.state.MessageUntil = "", 0
		a.changedLocked()
	}
}

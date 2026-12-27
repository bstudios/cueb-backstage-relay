package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type rig struct {
	app *App
	srv *httptest.Server
	osc net.Conn
}

func newRig(t *testing.T) *rig {
	t.Helper()
	app := NewApp(t.TempDir(), 0, quiet)
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { app.serveOSC(ctx, pc); close(done) }()
	srv := httptest.NewServer(NewHandler(app))
	conn, err := net.Dial("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Close()
		srv.CloseClientConnections()
		srv.Close()
		cancel()
		<-done
		app.Close()
	})
	return &rig{app, srv, conn}
}

func (r *rig) waitPage(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if r.app.Snapshot().State.Page == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("page is %d, want %d", r.app.Snapshot().State.Page, want)
}

func TestOSCOverUDP(t *testing.T) {
	r := newRig(t)
	r.osc.Write(EncodeOSC("/relay/page/set", 12))
	r.waitPage(t, 12)
	r.osc.Write([]byte("complete rubbish")) // must not stop the listener
	r.osc.Write([]byte{})
	r.osc.Write(EncodeOSC("/relay/unknown/thing", 1))
	r.osc.Write(EncodeOSC("/relay/page/next"))
	r.waitPage(t, 13)
	if o := r.app.Snapshot().LastOSC; o.Address != "/relay/page/next" || !o.OK || o.Count < 3 {
		t.Errorf("lastOSC = %+v", o)
	}
}

func TestHTTPAPI(t *testing.T) {
	r := newRig(t)
	post := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := post("POST", "/api/cmd", `{"address":"/relay/page/set","args":[21]}`); code != 200 {
		t.Fatalf("cmd: %d %s", code, body)
	}
	r.waitPage(t, 21)
	if code, _ := post("POST", "/api/cmd", `{"address":"/relay/bogus"}`); code != 400 {
		t.Errorf("bogus command: got %d, want 400", code)
	}
	if code, _ := post("POST", "/api/cmd", `not json`); code != 400 {
		t.Errorf("bad JSON: got %d, want 400", code)
	}
	if code, body := post("PUT", "/api/show", `{"title":"T","lastPage":30,"scenes":[{"act":1,"scene":"1","page":1},{"act":1,"scene":"2","page":25}]}`); code != 200 {
		t.Fatalf("show: %d %s", code, body)
	}
	if code, _ := post("PUT", "/api/show", `{"scenes":[{"scene":"1","page":0}]}`); code != 400 {
		t.Errorf("invalid show: got %d, want 400", code)
	}
	if got := r.app.Snapshot().Info.Line; got != "Page 21, Scene 1, Act 1. Four pages to Scene 2." {
		t.Errorf("line %q", got)
	}
	if code, body := post("PUT", "/api/layout", `{"width":1280,"height":720,"elements":{}}`); code != 200 || !strings.Contains(body, `"showClock"`) {
		t.Errorf("layout: %d %s", code, body)
	}
	for _, path := range []string{"/", "/overlay", "/layout", "/show", "/static/render.js", "/static/ui.css", "/healthz", "/api/state", "/api/preview", "/api/layout/default"} {
		res, err := http.Get(r.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Errorf("GET %s: %d", path, res.StatusCode)
		}
	}
	res, _ := http.Get(r.srv.URL + "/qr.svg")
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.HasPrefix(b, []byte("<svg")) {
		t.Errorf("qr.svg: %d %.40s", res.StatusCode, b)
	}
}

// readEvent reads one SSE event and returns its name and data.
func readEvent(br *bufio.Reader) (string, string, error) {
	var name, data string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return "", "", err
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case line == "":
			if name != "" {
				return name, data, nil
			}
		case strings.HasPrefix(line, "event: "):
			name = line[7:]
		case strings.HasPrefix(line, "data: "):
			data = line[6:]
		}
	}
}

func TestEventStream(t *testing.T) {
	r := newRig(t)
	res, err := http.Get(r.srv.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	br := bufio.NewReader(res.Body)
	page := func() int {
		for {
			name, data, err := readEvent(br)
			if err != nil {
				t.Fatal(err)
			}
			if name == "state" {
				var s Snapshot
				if err := json.Unmarshal([]byte(data), &s); err != nil {
					t.Fatal(err)
				}
				return s.State.Page
			}
		}
	}
	if p := page(); p != 1 {
		t.Fatalf("first event has page %d", p)
	}
	r.osc.Write(EncodeOSC("/relay/page/set", 33))
	for page() != 33 {
	}
}

// TestSoak hammers the app with OSC, bad packets and flapping browsers, then
// checks nothing leaked. RELAY_SOAK sets the duration (default 2s; e.g. 10m).
func TestSoak(t *testing.T) {
	dur := 2 * time.Second
	if v := os.Getenv("RELAY_SOAK"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatal(err)
		}
		dur = d
	}
	r := newRig(t)
	if err := r.app.SetShow(Show{LastPage: 120, Scenes: []Scene{{Act: 1, Scene: "1", Page: 1}, {Act: 2, Scene: "1", Page: 60}}}); err != nil {
		t.Fatal(err)
	}
	// Warm up, then record a baseline.
	http.Get(r.srv.URL + "/api/state")
	time.Sleep(100 * time.Millisecond)
	baseG := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), dur)
	defer cancel()
	var wg sync.WaitGroup
	var sent int64
	wg.Add(1)
	go func() { // QLab, plus line noise
		defer wg.Done()
		rng := rand.New(rand.NewSource(1))
		cmds := [][]byte{
			EncodeOSC("/relay/page/next"), EncodeOSC("/relay/page/prev"), EncodeOSC("/relay/page/set", 50),
			EncodeOSC("/relay/message", "Soak", 1), EncodeOSC("/relay/message/clear"), EncodeOSC("/relay/pause"),
			EncodeOSC("/relay/live"), EncodeOSC("/relay/clock/act/start"), EncodeOSC("/relay/scene/next"),
		}
		for ctx.Err() == nil {
			pkt := cmds[rng.Intn(len(cmds))]
			if rng.Intn(5) == 0 {
				pkt = make([]byte, rng.Intn(64))
				rng.Read(pkt)
			}
			r.osc.Write(pkt)
			sent++
			time.Sleep(time.Duration(rng.Intn(3)) * time.Millisecond)
		}
	}()
	for i := 0; i < 6; i++ { // browsers that connect, read a little, and vanish
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for ctx.Err() == nil {
				c, stop := context.WithTimeout(ctx, time.Duration(50+i*40)*time.Millisecond)
				req, _ := http.NewRequestWithContext(c, "GET", r.srv.URL+"/events", nil)
				if res, err := http.DefaultClient.Do(req); err == nil {
					io.Copy(io.Discard, res.Body)
					res.Body.Close()
				}
				stop()
			}
		}(i)
	}
	wg.Wait()
	http.DefaultClient.CloseIdleConnections()

	// Still answering, and in a sane state.
	r.osc.Write(EncodeOSC("/relay/live"))
	r.osc.Write(EncodeOSC("/relay/page/set", 77))
	r.waitPage(t, 77)
	s := r.app.Snapshot()
	if s.State.Page < 1 || s.State.Page > 120 || s.State.Mode != ModeLive {
		t.Fatalf("bad state after soak: %+v", s.State)
	}
	// Everything the soak started should have gone away.
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > baseG+4 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if g := runtime.NumGoroutine(); g > baseG+4 {
		t.Errorf("goroutines grew from %d to %d", baseG, g)
	}
	subs := func() int {
		r.app.mu.Lock()
		defer r.app.mu.Unlock()
		return len(r.app.subs)
	}
	for subs() != 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := subs(); n != 0 {
		t.Errorf("%d event subscribers left behind", n)
	}
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	t.Log(fmt.Sprintf("soak %s: %d packets sent, %d OSC packets seen, heap %d KiB, goroutines %d (baseline %d)",
		dur, sent, s.LastOSC.Count, m.HeapAlloc/1024, runtime.NumGoroutine(), baseG))
	if m.HeapAlloc > 64<<20 {
		t.Errorf("heap is %d MiB after soak", m.HeapAlloc>>20)
	}
}

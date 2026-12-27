package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

//go:embed web
var webFS embed.FS

const (
	sseHeartbeat    = 3 * time.Second
	sseWriteTimeout = 10 * time.Second
	sseMinInterval  = 40 * time.Millisecond
	maxBody         = 1 << 20
)

// NewHandler builds the HTTP routes: the pages, the JSON API and the event stream.
func NewHandler(a *App) http.Handler {
	static, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := fs.ReadFile(static, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(b)
		}
	}
	mux.HandleFunc("GET /{$}", page("control.html"))
	mux.HandleFunc("GET /overlay", page("overlay.html"))
	mux.HandleFunc("GET /layout", page("editor.html"))
	mux.HandleFunc("GET /show", page("show.html"))
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.Snapshot()) })
	mux.HandleFunc("GET /events", a.serveEvents)

	mux.HandleFunc("POST /api/cmd", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Address string `json:"address"`
			Args    []any  `json:"args"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		res, err := a.Apply(req.Address, req.Args)
		if err != nil {
			a.logf("web %s: %s %v -> error: %v", clientIP(r), req.Address, req.Args, err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		a.logf("web %s: %s %v -> %s", clientIP(r), req.Address, req.Args, res)
		writeJSON(w, map[string]string{"result": res})
	})

	mux.HandleFunc("GET /api/layout", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.GetLayout()) })
	mux.HandleFunc("GET /api/layout/default", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, DefaultLayout()) })
	mux.HandleFunc("PUT /api/layout", func(w http.ResponseWriter, r *http.Request) {
		var l Layout
		if !readJSON(w, r, &l) {
			return
		}
		if err := a.SetLayout(l); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		a.logf("web %s: layout saved (%dx%d)", clientIP(r), l.Width, l.Height)
		writeJSON(w, a.GetLayout())
	})

	mux.HandleFunc("GET /api/show", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.GetShow()) })
	mux.HandleFunc("PUT /api/show", func(w http.ResponseWriter, r *http.Request) {
		var s Show
		if !readJSON(w, r, &s) {
			return
		}
		if err := a.SetShow(s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		a.logf("web %s: show data saved (%q, %d scenes, %d page messages)", clientIP(r), s.Title, len(s.Scenes), len(s.Pages))
		writeJSON(w, a.GetShow())
	})
	mux.HandleFunc("GET /api/preview", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.Preview()) })

	mux.HandleFunc("GET /qr.svg", func(w http.ResponseWriter, r *http.Request) {
		urls := adminURLs(a.httpPort)
		svg, err := qrSVG(urls[0])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		io.WriteString(w, svg)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil && p != http.ErrAbortHandler {
				a.logf("http panic on %s: %v", r.URL.Path, p)
			}
		}()
		// Nothing is cached: pages must always reflect the running build.
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

// serveEvents is a Server-Sent Events stream. Each event is a full snapshot;
// a "ping" every few seconds lets the browser detect a dead connection.
func (a *App) serveEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	ch := a.Subscribe()
	defer a.Unsubscribe(ch)

	send := func(event string, v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("state", a.Snapshot()) {
		return
	}
	tick := time.NewTicker(sseHeartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			if !send("state", a.Snapshot()) {
				return
			}
			// Cap the update rate so a packet flood cannot swamp a browser.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(sseMinInterval):
			}
		case <-tick.C:
			if !send("ping", map[string]int64{"now": a.nowMs()}) {
				return
			}
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// adminURLs lists addresses other devices on the LAN can use to reach the
// control page, best guess first. It always returns at least one entry.
func adminURLs(port int) []string {
	type cand struct {
		ip   net.IP
		rank int
	}
	var cands []cand
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, ad := range addrs {
			ipn, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLoopback() {
				continue
			}
			rank := 1
			switch {
			case ip.IsLinkLocalUnicast():
				rank = 3 // 169.254.x.x: self-assigned, only useful with no DHCP
			case !ip.IsPrivate():
				rank = 2
			}
			// Wired and Wi-Fi on a Mac are en0/en1; prefer them over virtual adapters.
			if !strings.HasPrefix(ifc.Name, "en") && !strings.HasPrefix(ifc.Name, "eth") {
				rank += 3
			}
			cands = append(cands, cand{ip, rank})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].rank < cands[j].rank })
	var out []string
	for _, c := range cands {
		out = append(out, "http://"+net.JoinHostPort(c.ip.String(), strconv.Itoa(port))+"/")
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		if !strings.Contains(host, ".") {
			host += ".local"
		}
		out = append(out, "http://"+net.JoinHostPort(host, strconv.Itoa(port))+"/")
	}
	if len(out) == 0 {
		out = append(out, "http://localhost:"+strconv.Itoa(port)+"/")
	}
	return out
}

// qrSVG renders text as a QR code in SVG, black on white with a quiet zone.
func qrSVG(text string) (string, error) {
	q, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return "", err
	}
	bm := q.Bitmap()
	n := len(bm)
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y, row := range bm {
		for x := 0; x < len(row); x++ {
			if !row[x] {
				continue
			}
			start := x
			for x+1 < len(row) && row[x+1] {
				x++
			}
			fmt.Fprintf(&sb, "M%d %dh%dv1h-%dz", start, y, x-start+1, x-start+1)
		}
	}
	sb.WriteString(`"/></svg>`)
	return sb.String(), nil
}

// serveOSC reads OSC datagrams until ctx is cancelled. Bad packets are logged
// and ignored; nothing a sender does can stop the loop.
func (a *App) serveOSC(ctx context.Context, conn net.PacketConn) {
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	buf := make([]byte, 65536)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.logf("osc read error: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		a.handleOSCPacket(buf[:n], from.String())
	}
}

func (a *App) handleOSCPacket(pkt []byte, from string) {
	defer func() {
		if p := recover(); p != nil {
			a.logf("osc panic handling packet from %s: %v", from, p)
		}
	}()
	msgs, err := ParseOSC(pkt)
	if err != nil {
		a.logf("osc from %s: bad packet (%d bytes): %v", from, len(pkt), err)
		a.NoteOSC(from, "(unreadable packet)", false)
		return
	}
	for _, m := range msgs {
		res, err := a.Apply(m.Address, m.Args)
		if err != nil {
			a.logf("osc from %s: %s %v -> error: %v", from, m.Address, m.Args, err)
		} else {
			a.logf("osc from %s: %s %v -> %s", from, m.Address, m.Args, res)
		}
		a.NoteOSC(from, m.Address, err == nil)
	}
}

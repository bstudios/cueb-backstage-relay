// Backstage Relay tracks the current script page during a performance and
// serves it as a transparent overlay for OBS. See README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var version = "dev" // set at build time with -ldflags "-X main.version=..."

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "send":
			os.Exit(runSend(os.Args[2:]))
		case "version", "-version", "--version":
			fmt.Println("backstage-relay", version)
			return
		case "serve":
			os.Args = append(os.Args[:1], os.Args[2:]...)
		}
	}
	os.Exit(runServe())
}

func defaultDataDir() string {
	if d := os.Getenv("RELAY_DATA"); d != "" {
		return d
	}
	base, err := os.UserConfigDir() // ~/Library/Application Support on macOS
	if err != nil {
		return "relay-data"
	}
	return filepath.Join(base, "BackstageRelay")
}

// defaultPermanentLog puts the long-term log on the Desktop on a Mac,
// where it is easy to find after a show. Elsewhere it is off unless asked for.
func defaultPermanentLog() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Desktop", "Backstage Relay log.txt")
}

func runServe() int {
	httpAddr := flag.String("http", ":7480", "address for the web pages and overlay")
	oscAddr := flag.String("osc", ":7400", "UDP address to receive OSC on")
	dataDir := flag.String("data", defaultDataDir(), "folder for saved state, show data, layout and logs")
	debounce := flag.Duration("debounce", 250*time.Millisecond, "ignore a repeated page turn within this time (0 to disable)")
	permLog := flag.String("log", defaultPermanentLog(), "long-term log file (empty to disable)")
	logMB := flag.Int("log-size", 10, "start a new long-term log file when it reaches this many MB (0 = never)")
	logKeep := flag.Int("log-keep", 5, "how many older long-term log files to keep")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage:\n  backstage-relay [flags]              run the relay\n  backstage-relay send [-to host:port] /relay/page/next [args...]\n  backstage-relay version\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if err := os.MkdirAll(filepath.Join(*dataDir, "logs"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "cannot create data folder:", err)
		return 1
	}
	logFile := &rotatingFile{path: filepath.Join(*dataDir, "logs", "relay.log"), max: 5 << 20}
	writers := []io.Writer{os.Stderr, logFile}
	if *permLog != "" {
		writers = append(writers, &appendFile{path: *permLog, max: int64(*logMB) << 20, keep: *logKeep})
	}
	logger := log.New(io.MultiWriter(writers...), "", log.LstdFlags|log.Lmicroseconds)
	// One entry is always one line, so every line in every file starts with a
	// timestamp, even if a message from the network contains line breaks.
	oneLine := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")
	logf := func(format string, args ...any) {
		logger.Print(oneLine.Replace(fmt.Sprintf(format, args...)))
	}

	// Bind both ports before doing anything else, so a clash fails loudly
	// and launchd retries, rather than half-starting.
	ln, err := net.Listen("tcp", *httpAddr)
	if err != nil {
		logf("cannot listen for web on %s: %v", *httpAddr, err)
		return 1
	}
	pc, err := net.ListenPacket("udp", *oscAddr)
	if err != nil {
		logf("cannot listen for OSC on %s: %v", *oscAddr, err)
		return 1
	}

	app := NewApp(*dataDir, *debounce, logf)
	app.httpPort = ln.Addr().(*net.TCPAddr).Port
	app.oscPort = pc.LocalAddr().(*net.UDPAddr).Port

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Handler:           NewHandler(app),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          logger,
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		app.serveOSC(ctx, pc)
	}()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	snap := app.Snapshot()
	logf("backstage-relay %s started: page %d, mode %s", version, snap.State.Page, snap.State.Mode)
	logf("data folder: %s", *dataDir)
	if *permLog != "" {
		if _, err := os.Stat(*permLog); err != nil {
			// Written after the first line, so a missing file means it could not be created.
			logf("WARNING: cannot write the log %s: %v", *permLog, err)
		} else {
			logf("long-term log: %s (new file every %d MB, %d older files kept)", *permLog, *logMB, *logKeep)
		}
	}
	logf("OSC: UDP port %d   overlay for OBS: http://localhost:%d/overlay", app.oscPort, app.httpPort)
	for _, u := range snap.URLs {
		logf("control page: %s", u)
	}

	code := 0
	select {
	case <-ctx.Done():
		logf("stopping")
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			logf("web server failed: %v", err)
			code = 1
		}
	}
	stop()
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srv.Shutdown(shutCtx)
	cancel()
	_ = srv.Close()
	pc.Close()
	wg.Wait()
	app.Close()
	return code
}

// runSend sends one OSC message; handy for testing without QLab.
func runSend(args []string) int {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	to := fs.String("to", "127.0.0.1:7400", "host:port of the relay")
	fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: backstage-relay send [-to host:port] /relay/page/next [args...]")
		return 2
	}
	var oscArgs []any
	for _, s := range fs.Args()[1:] {
		if n, err := strconv.Atoi(s); err == nil {
			oscArgs = append(oscArgs, n)
		} else {
			oscArgs = append(oscArgs, s)
		}
	}
	conn, err := net.Dial("udp", *to)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer conn.Close()
	if _, err := conn.Write(EncodeOSC(fs.Arg(0), oscArgs...)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("sent %s %v to %s\n", fs.Arg(0), oscArgs, *to)
	return 0
}

// rotatingFile is a log file that keeps itself under a size limit by
// renaming to .1 (replacing the previous .1) when full.
type rotatingFile struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		f, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return len(p), nil // never let logging break the show
		}
		r.f = f
		if st, err := f.Stat(); err == nil {
			r.size = st.Size()
		}
	}
	if r.size+int64(len(p)) > r.max {
		r.f.Close()
		_ = os.Rename(r.path, r.path+".1")
		r.f, r.size = nil, 0
		f, err := os.OpenFile(r.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return len(p), nil
		}
		r.f = f
	}
	n, _ := r.f.Write(p)
	r.size += int64(n)
	return len(p), nil
}

// appendFile is the long-term log. It opens the file afresh for every line,
// so the file can be moved, renamed or deleted at any time and a new one
// simply starts. When the file reaches max bytes it is renamed to "name.1.ext",
// older files shift up, and the oldest beyond keep is deleted, so the total
// never exceeds about (keep+1) x max. Failures are ignored: logging must
// never break the show.
type appendFile struct {
	mu   sync.Mutex
	path string
	max  int64 // rotate at this size; 0 = never
	keep int   // older files to keep
}

func (a *appendFile) Write(p []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.max > 0 {
		if st, err := os.Stat(a.path); err == nil && st.Size() > 0 && st.Size()+int64(len(p)) > a.max {
			a.rotate()
		}
	}
	if f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		f.Write(p)
		f.Close()
	}
	return len(p), nil
}

// numbered returns the name of the n-th older file: "log.txt" -> "log.2.txt".
func (a *appendFile) numbered(n int) string {
	ext := filepath.Ext(a.path)
	return strings.TrimSuffix(a.path, ext) + "." + strconv.Itoa(n) + ext
}

func (a *appendFile) rotate() {
	if a.keep <= 0 {
		os.Remove(a.path)
		return
	}
	os.Remove(a.numbered(a.keep))
	for n := a.keep - 1; n >= 1; n-- {
		os.Rename(a.numbered(n), a.numbered(n+1))
	}
	if err := os.Rename(a.path, a.numbered(1)); err != nil {
		// Could not move it aside: start again rather than grow without limit.
		os.Truncate(a.path, 0)
	}
}

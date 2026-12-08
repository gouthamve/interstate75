// Package grafana answers the Grafana screens' questions (firing alerts,
// on-call shifts, OnCall pages, incidents, SLOs) by running the gcx CLI with
// whatever login it already has. Like the journey planner, every question
// is answered at once from what is known, and asking starts a lookup in the
// background when that is missing or old.
package grafana

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	idle     = 10 * time.Minute // answers nobody asks for are dropped
	timeout  = 2 * time.Minute  // for one run of gcx
	parallel = 2                // runs of gcx at once
	retry    = time.Minute      // at most this long before a failed lookup is tried again
)

// Client implements apps.Grafana.
type Client struct {
	context string // gcx's context when a screen names none; "" is gcx's current one
	run     func(ctx context.Context, args []string) ([]byte, error)
	now     func() time.Time
	sem     chan struct{}

	mu      sync.Mutex
	entries map[string]*entry

	memoMu sync.Mutex
	memos  map[string]*memo
}

// entry is one answer, kept up to date while it is asked for.
type entry struct {
	value    any
	known    bool // fetched at least once
	tried    time.Time
	asked    time.Time
	failed   bool
	fetching bool
	problem  string // the last error, logged once
}

// memo is something looked up when needed and kept for a while, such as
// which schedule id a name means.
type memo struct {
	mu    sync.Mutex
	value any
	at    time.Time
}

// New makes a client running the gcx at bin: a path, or a name looked up
// in PATH and then where gcx is usually installed; "" means gcx. context
// is gcx's context for screens that name none; "" is its current one.
func New(bin, defaultContext string) *Client {
	c := newClient(defaultContext, time.Now)
	c.run = func(ctx context.Context, args []string) ([]byte, error) { return runGcx(ctx, bin, args) }
	return c
}

func newClient(defaultContext string, now func() time.Time) *Client {
	return &Client{
		context: defaultContext, now: now, sem: make(chan struct{}, parallel),
		entries: map[string]*entry{}, memos: map[string]*memo{},
	}
}

// gcx runs gcx in a context with the given arguments and returns what it
// printed.
func (c *Client) gcx(ctx context.Context, gcxContext string, args ...string) ([]byte, error) {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()
	full := []string{"--no-color"}
	if gcxContext != "" {
		full = append(full, "--context", gcxContext)
	}
	return c.run(ctx, append(full, args...))
}

// gcxJSON runs gcx and decodes its JSON output into v.
func (c *Client) gcxJSON(ctx context.Context, gcxContext string, v any, args ...string) error {
	out, err := c.gcx(ctx, gcxContext, append(args, "-o", "json")...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("gcx %s: %w", command(args), err)
	}
	return nil
}

// contextFor is the gcx context a screen's setting means.
func (c *Client) contextFor(setting string) string {
	if setting != "" {
		return setting
	}
	return c.context
}

// cached returns the answer kept under key, starting fetch in the
// background when there is none yet or it is older than every. It reports
// false until there has been an answer.
func cached[T any](c *Client, key string, every time.Duration, fetch func(context.Context) (T, error)) (T, bool) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
		e = &entry{}
		c.entries[key] = e
	}
	e.asked = now
	wait := every
	if e.failed {
		wait = min(every, retry)
	}
	if !e.fetching && (e.tried.IsZero() || now.Sub(e.tried) >= wait) {
		e.fetching, e.tried = true, now
		go c.fetch(key, func(ctx context.Context) (any, error) { return fetch(ctx) })
	}
	v, _ := e.value.(T)
	return v, e.known
}

func (c *Client) fetch(key string, fetch func(context.Context) (any, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	v, err := fetch(ctx)
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil {
		e.fetching, e.failed = false, err != nil
		problem := ""
		if err != nil {
			problem = err.Error()
		} else {
			e.value, e.known = v, true
		}
		if problem != e.problem {
			if problem != "" {
				log.Printf("grafana: %v", err)
			} else {
				log.Printf("grafana: %s works again", strings.ReplaceAll(key, "\x00", " "))
			}
			e.problem = problem
		}
	}
	for k, e := range c.entries {
		if !e.fetching && now.Sub(e.asked) > idle {
			delete(c.entries, k)
		}
	}
}

// remembered returns what fetch finds, looked up again once it is older
// than life. It blocks, so it is for use from background lookups.
func remembered[T any](ctx context.Context, c *Client, key string, life time.Duration, fetch func(context.Context) (T, error)) (T, error) {
	c.memoMu.Lock()
	m := c.memos[key]
	if m == nil {
		m = &memo{}
		c.memos[key] = m
	}
	c.memoMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.value.(T); ok && c.now().Sub(m.at) < life {
		return v, nil
	}
	v, err := fetch(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	m.value, m.at = v, c.now()
	return v, nil
}

// runGcx runs the gcx binary. Only what it prints to stdout is returned:
// gcx writes hints, warnings and errors to stderr.
func runGcx(ctx context.Context, bin string, args []string) ([]byte, error) {
	path, err := gcxPath(bin)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gcx %s: %v: %s", command(args), err, gcxError(stderr.Bytes()))
	}
	return out, nil
}

// gcxPath finds the gcx to run. A server started by launchd has a short
// PATH, so the places gcx is usually installed are looked in too.
func gcxPath(bin string) (string, error) {
	if bin == "" {
		bin = "gcx"
	}
	home, _ := os.UserHomeDir()
	if rest, ok := strings.CutPrefix(bin, "~/"); ok && home != "" {
		bin = filepath.Join(home, rest)
	}
	if strings.ContainsRune(bin, os.PathSeparator) {
		return bin, nil
	}
	if path, err := exec.LookPath(bin); err == nil {
		return path, nil
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, "go", "bin"), filepath.Join(home, ".local", "bin"), filepath.Join(home, ".local", "share", "mise", "shims")} {
		path := filepath.Join(dir, bin)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s is not installed, or not in PATH: set grafana: {gcx: /path/to/gcx}", bin)
}

// gcxError picks the reason out of what gcx wrote to stderr: the summary
// of its JSON error when there is one, otherwise the last line.
func gcxError(stderr []byte) string {
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct {
			Type  string `json:"type"`
			Error struct {
				Summary string `json:"summary"`
				Details string `json:"details"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(lines[i]), &e) == nil && e.Type == "gcx.error" {
			if e.Error.Details != "" {
				return e.Error.Summary + ": " + firstLine(e.Error.Details)
			}
			return e.Error.Summary
		}
	}
	last := firstLine(lines[len(lines)-1])
	if len(last) > 300 {
		last = last[:300]
	}
	return last
}

func firstLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return first
}

// command is the subcommand part of gcx's arguments, for messages: the
// words before the first flag that follows them.
func command(args []string) string {
	var words []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--context" {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			if len(words) > 0 {
				break
			}
			continue
		}
		words = append(words, args[i])
	}
	return strings.Join(words, " ")
}

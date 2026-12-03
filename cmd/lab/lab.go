package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"selforg-garden/experiments/agenttest"
	"selforg-garden/pkg/society"
)

//go:embed lab.html
var page []byte

// request is what the page asks for.
type request struct {
	Strategy   string            `json:"strategy"`
	League     []string          `json:"league"`
	Name       string            `json:"name"`
	Note       string            `json:"note"`
	Opponents  []string          `json:"opponents"`
	FirstSeed  int64             `json:"firstSeed"`
	Seeds      int               `json:"seeds"`
	Months     int               `json:"months"`
	Days       int               `json:"days"`
	Copies     int               `json:"copies"`
	Settings   map[string]string `json:"settings"`
	Params     map[string]string `json:"params"`
	ParamSweep map[string]string `json:"paramSweep"`
	Stress     []string          `json:"stress"`
}

// run is one queued, running or finished experiment.
type run struct {
	ID       string              `json:"id"`
	Created  time.Time           `json:"created"`
	Status   string              `json:"status"` // queued, running, done, failed or cancelled
	Progress float64             `json:"progress"`
	Error    string              `json:"error,omitempty"`
	Request  request             `json:"request"`
	Version  string              `json:"version"`
	Commit   string              `json:"commit,omitempty"`
	Outcomes []agenttest.Outcome `json:"outcomes,omitempty"`
	Seconds  float64             `json:"seconds,omitempty"`
	input    []byte
	cancel   context.CancelFunc
}

type strategy struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Origin  string            `json:"origin"` // teams, folder or uploaded
	Version string            `json:"version,omitempty"`
	Commit  string            `json:"commit,omitempty"`
	Params  []agenttest.Param `json:"params"`
	Error   string            `json:"error,omitempty"`
	dir     string
}

type lab struct {
	mu      sync.Mutex
	data    string
	extra   []string
	runs    map[string]*run
	queue   chan *run
	binary  string
	goPath  string
	watch   *request // league replayed when a team's source changes
	watched string   // combined version last played
}

func newLab(data string, extra []string) (*lab, error) {
	data, err := filepath.Abs(data)
	if err != nil {
		return nil, err
	}
	for _, d := range []string{"runs", "strategies"} {
		if err := os.MkdirAll(filepath.Join(data, d), 0o755); err != nil {
			return nil, err
		}
	}
	l := &lab{data: data, extra: extra, runs: map[string]*run{}, queue: make(chan *run, 200)}
	if l.goPath, err = findGo(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(data, "runs"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(data, "runs", e.Name(), "run.json"))
		if err != nil {
			continue
		}
		var r run
		if json.Unmarshal(b, &r) != nil || r.ID != e.Name() {
			continue
		}
		if r.Status == "queued" || r.Status == "running" {
			r.Status, r.Error = "failed", "the Lab was closed before this run finished"
		}
		l.runs[r.ID] = &r
	}
	go l.work()
	go l.watchLeague()
	return l, nil
}

func findGo() (string, error) {
	if p := os.Getenv("GO_BINARY"); p != "" {
		return exec.LookPath(p)
	}
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	if local, err := filepath.Abs(filepath.Join(".tools", "go", "bin", name)); err == nil {
		if _, err := os.Stat(local); err == nil {
			return local, nil
		}
	}
	p, err := exec.LookPath("go")
	if err != nil {
		return "", errors.New("install Go or set GO_BINARY to its executable")
	}
	return filepath.Abs(p)
}

// ---------- strategies ----------

func (l *lab) strategies() []strategy {
	var out []strategy
	add := func(dir, origin string) {
		if _, err := os.Stat(filepath.Join(dir, "agent.go")); err != nil {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return
		}
		s := strategy{ID: origin + ":" + filepath.Base(abs), Name: teamName(abs), Origin: origin, dir: abs}
		for n := 2; contains(out, s.ID); n++ {
			s.ID = fmt.Sprintf("%s:%s-%d", origin, filepath.Base(abs), n)
		}
		src, err := agenttest.ReadSource(abs, s.Name)
		if err != nil {
			s.Error = err.Error()
		} else {
			s.Version, s.Params = src.Version, src.Params
		}
		if origin != "uploaded" {
			s.Commit = commitOf(abs)
		}
		out = append(out, s)
	}
	for _, pattern := range []struct{ glob, origin string }{{filepath.Join("teams", "*"), "teams"}, {filepath.Join(l.data, "strategies", "*"), "uploaded"}} {
		matches, _ := filepath.Glob(pattern.glob)
		for _, m := range matches {
			add(m, pattern.origin)
		}
	}
	for _, d := range l.extra {
		add(d, "folder")
	}
	return out
}

func contains(list []strategy, id string) bool {
	for _, s := range list {
		if s.ID == id {
			return true
		}
	}
	return false
}

func (l *lab) strategy(id string) (strategy, error) {
	for _, s := range l.strategies() {
		if s.ID == id {
			if s.Error != "" {
				return s, fmt.Errorf("%s: %s", s.Name, s.Error)
			}
			return s, nil
		}
	}
	return strategy{}, fmt.Errorf("unknown strategy %q", id)
}

func teamName(dir string) string {
	var t struct {
		Name string `json:"name"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "team.json")); err == nil && json.Unmarshal(b, &t) == nil && strings.TrimSpace(t.Name) != "" {
		return clip(strings.TrimSpace(t.Name), 60)
	}
	return clip(filepath.Base(dir), 60)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// commitOf labels a folder with its git commit, marking uncommitted edits.
func commitOf(dir string) string {
	out, err := exec.Command("git", "-C", dir, "log", "-1", "--format=%h", "--", ".").Output()
	commit := strings.TrimSpace(string(out))
	if err != nil || commit == "" {
		return ""
	}
	if status, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--", ".").Output(); err == nil && len(bytes.TrimSpace(status)) > 0 {
		commit += "+edits"
	}
	return commit
}

var helperName = regexp.MustCompile(`^[a-z][a-z0-9_]*\.go$`)

// upload saves a strategy under a new folder; earlier uploads are never replaced.
func (l *lab) upload(name string, files map[string]string) (string, error) {
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
	if slug == "" || len(slug) > 40 {
		return "", errors.New("give the strategy a short name using letters or numbers")
	}
	if _, ok := files["agent.go"]; !ok {
		return "", errors.New("include a file called agent.go")
	}
	for f := range files {
		if !helperName.MatchString(f) {
			return "", fmt.Errorf("%q is not a usable Go file name", f)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	dir := filepath.Join(l.data, "strategies", slug)
	for n := 2; ; n++ {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			break
		}
		dir = filepath.Join(l.data, "strategies", fmt.Sprintf("%s-v%d", slug, n))
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return "", err
	}
	for f, text := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644); err != nil {
			return "", err
		}
	}
	meta, _ := json.Marshal(map[string]string{"name": filepath.Base(dir)})
	if err := os.WriteFile(filepath.Join(dir, "team.json"), meta, 0o644); err != nil {
		return "", err
	}
	if _, err := agenttest.ReadSource(dir, name); err != nil {
		os.RemoveAll(dir) // Only the folder made just above.
		return "", err
	}
	return "uploaded:" + filepath.Base(dir), nil
}

// ---------- runs ----------

func (l *lab) submit(q request) (*run, error) {
	r := &run{Created: time.Now(), Status: "queued"}
	if len(q.League) > 0 {
		if len(q.League) < 2 {
			return nil, errors.New("choose at least two teams for a league")
		}
		var sources []*agenttest.Source
		var versions []string
		used := map[string]int{}
		for _, id := range q.League {
			s, err := l.strategy(id)
			if err != nil {
				return nil, err
			}
			name := s.Name
			if used[name]++; used[name] > 1 {
				name = fmt.Sprintf("%s %d", name, used[name])
			}
			src, err := agenttest.ReadSource(s.dir, name)
			if err != nil {
				return nil, err
			}
			sources, versions = append(sources, src), append(versions, src.Version)
		}
		var err error
		if r.input, err = agenttest.LeagueBundle(sources); err != nil {
			return nil, err
		}
		r.Version, q.Name = strings.Join(versions, "-"), "League"
	} else {
		s, err := l.strategy(q.Strategy)
		if err != nil {
			return nil, err
		}
		src, err := agenttest.ReadSource(s.dir, s.Name)
		if err != nil {
			return nil, err
		}
		r.input, r.Version, r.Commit = src.Bundle, src.Version, s.Commit
		if q.Name = clip(strings.TrimSpace(q.Name), 60); q.Name == "" {
			q.Name = s.Name
		}
	}
	for _, limit := range []struct {
		name     string
		value    int
		min, max int
	}{{"seeds", q.Seeds, 1, 200}, {"months", q.Months, 1, 60}, {"days", q.Days, 1, 120}, {"agents per team", q.Copies, 1, 60}} {
		if limit.value < limit.min || limit.value > limit.max {
			return nil, fmt.Errorf("%s must be between %d and %d", limit.name, limit.min, limit.max)
		}
	}
	q.Note = clip(q.Note, 200)
	r.Request = q
	if _, err := r.args(""); err != nil {
		return nil, err
	}
	id := make([]byte, 5)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	r.ID = r.Created.Format("20060102-150405-") + hex.EncodeToString(id)
	if err := os.Mkdir(filepath.Join(l.data, "runs", r.ID), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(l.data, "runs", r.ID, "source.json"), r.input, 0o644); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case l.queue <- r:
	default:
		return nil, errors.New("too many runs are waiting")
	}
	l.runs[r.ID] = r
	l.save(r)
	copied := *r
	return &copied, nil
}

// args turns a request into tester flags. Every value is passed as one flag=value
// argument, so nothing a user types can become a separate flag.
func (r *run) args(dir string) ([]string, error) {
	q := r.Request
	out := []string{"-agent-name=" + q.Name, "-seed=" + strconv.FormatInt(q.FirstSeed, 10), "-seeds=" + strconv.Itoa(q.Seeds),
		"-months=" + strconv.Itoa(q.Months), "-days=" + strconv.Itoa(q.Days), "-agent-copies=" + strconv.Itoa(q.Copies), "-opponent-copies=" + strconv.Itoa(q.Copies),
		"-allow-timeouts", "-retries=2", "-output=" + filepath.Join(dir, "results.csv")}
	if r.Commit != "" {
		out = append(out, "-commit="+r.Commit)
	} else if len(q.League) == 0 {
		out = append(out, "-commit="+r.Version)
	}
	if len(q.Opponents) > 0 {
		out = append(out, "-opponents="+strings.Join(q.Opponents, ","))
	}
	if len(q.Stress) > 0 {
		out = append(out, "-stress="+strings.Join(q.Stress, ","))
	}
	for _, group := range []struct {
		flag   string
		values map[string]string
	}{{"-set", q.Settings}, {"-param", q.Params}, {"-param-sweep", q.ParamSweep}} {
		keys := make([]string, 0, len(group.values))
		for k := range group.values {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if strings.Contains(k, "=") {
				return nil, fmt.Errorf("%q is not a name", k)
			}
			out = append(out, group.flag+"="+k+"="+group.values[k])
		}
	}
	if len(q.League) > 0 && (len(q.Params) > 0 || len(q.ParamSweep) > 0) {
		return nil, errors.New("a league plays every strategy with its own values")
	}
	return out, nil
}

func (l *lab) save(r *run) {
	if b, err := json.MarshalIndent(r, "", " "); err == nil {
		_ = os.WriteFile(filepath.Join(l.data, "runs", r.ID, "run.json"), b, 0o644)
	}
}

func (l *lab) update(r *run, change func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	change()
	l.save(r)
}

// work plays one run at a time: parallel runs slow each other down until
// decisions exceed their time limit, which changes results.
func (l *lab) work() {
	for r := range l.queue {
		ctx, cancel := context.WithCancel(context.Background())
		skip := false
		l.update(r, func() {
			if skip = r.Status != "queued"; !skip {
				r.Status, r.cancel = "running", cancel
			}
		})
		if !skip {
			start := time.Now()
			err := l.play(ctx, r)
			l.update(r, func() {
				r.Seconds, r.cancel = time.Since(start).Seconds(), nil
				switch {
				case ctx.Err() != nil:
					r.Status = "cancelled"
				case err != nil:
					r.Status, r.Error = "failed", err.Error()
				default:
					r.Status, r.Progress = "done", 1
				}
			})
		}
		cancel()
	}
}

var (
	totalLine = regexp.MustCompile(`: (\d+) setting combinations × (\d+) seeds`)
	doneLine  = regexp.MustCompile(`seed -?\d+ complete$`)
)

func (l *lab) play(ctx context.Context, r *run) error {
	if l.binary == "" {
		dir, err := os.MkdirTemp("", "somas-lab-")
		if err != nil {
			return err
		}
		binary := filepath.Join(dir, "agenttest")
		if runtime.GOOS == "windows" {
			binary += ".exe"
		}
		if out, err := exec.CommandContext(ctx, l.goPath, "build", "-o", binary, "./cmd/agenttest").CombinedOutput(); err != nil {
			return fmt.Errorf("building the tester: %w\n%s", err, out)
		}
		l.binary = binary
	}
	dir := filepath.Join(l.data, "runs", r.ID)
	args, err := r.args(dir)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, l.binary, args...)
	cmd.Env = append(os.Environ(), "GO_BINARY="+l.goPath)
	cmd.Stdin = bytes.NewReader(r.input)
	table, err := os.Create(filepath.Join(dir, "table.txt"))
	if err != nil {
		return err
	}
	defer table.Close()
	cmd.Stdout = table
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	total, done := 0, 0
	var tail []string
	lines := bufio.NewScanner(stderr)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		line := lines.Text()
		if m := totalLine.FindStringSubmatch(line); m != nil {
			a, _ := strconv.Atoi(m[1])
			b, _ := strconv.Atoi(m[2])
			total = a * b
		}
		if doneLine.MatchString(line) {
			done++
			if total > 0 {
				l.update(r, func() { r.Progress = float64(done) / float64(total) })
			}
			continue
		}
		if tail = append(tail, line); len(tail) > 12 {
			tail = tail[1:]
		}
	}
	_, _ = io.Copy(io.Discard, stderr)
	if err := cmd.Wait(); err != nil {
		return errors.New(strings.TrimSpace(strings.Join(tail, "\n")))
	}
	outcomes, err := agenttest.Outcomes(filepath.Join(dir, "results-report.json"))
	if err != nil {
		return err
	}
	l.update(r, func() { r.Outcomes = outcomes })
	return nil
}

// watchLeague replays the watched league when any team's source changes.
func (l *lab) watchLeague() {
	for range time.Tick(20 * time.Second) {
		l.mu.Lock()
		watch, last := l.watch, l.watched
		l.mu.Unlock()
		if watch == nil {
			continue
		}
		now := l.leagueVersion(watch.League)
		if now == "" || now == last {
			continue
		}
		if _, err := l.submit(*watch); err == nil {
			l.mu.Lock()
			if l.watch == watch {
				l.watched = now
			}
			l.mu.Unlock()
		}
	}
}

// leagueVersion is empty while any team's source cannot be read.
func (l *lab) leagueVersion(ids []string) string {
	byID := map[string]strategy{}
	for _, s := range l.strategies() {
		byID[s.ID] = s
	}
	var parts []string
	for _, id := range ids {
		s, ok := byID[id]
		if !ok || s.Error != "" {
			return ""
		}
		parts = append(parts, s.Version)
	}
	return strings.Join(parts, "-")
}

// ---------- HTTP ----------

func (l *lab) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /image/{name}", func(w http.ResponseWriter, r *http.Request) {
		b, err := agenttest.ReportImage(r.PathValue("name"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("GET /api/options", func(w http.ResponseWriter, _ *http.Request) {
		l.mu.Lock()
		watching := l.watch
		l.mu.Unlock()
		reply(w, map[string]any{"strategies": l.strategies(), "opponents": society.Presets(), "defaultOpponents": defaultOpponents(),
			"stress": agenttest.StressNames(), "settings": society.DefaultSettings(), "watch": watching})
	})
	mux.HandleFunc("POST /api/strategies", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name  string            `json:"name"`
			Files map[string]string `json:"files"`
		}
		if !read(w, r, &in) {
			return
		}
		id, err := l.upload(in.Name, in.Files)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]string{"id": id})
	})
	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, _ *http.Request) {
		l.mu.Lock()
		out := make([]run, 0, len(l.runs))
		for _, r := range l.runs {
			out = append(out, *r)
		}
		l.mu.Unlock()
		sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
		reply(w, out)
	})
	mux.HandleFunc("POST /api/runs", func(w http.ResponseWriter, r *http.Request) {
		var q request
		if !read(w, r, &q) {
			return
		}
		out, err := l.submit(q)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})
	mux.HandleFunc("POST /api/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()
		found := l.runs[r.PathValue("id")]
		if found == nil {
			http.NotFound(w, r)
			return
		}
		switch {
		case found.cancel != nil:
			found.cancel()
		case found.Status == "queued":
			found.Status = "cancelled"
			l.save(found)
		}
		reply(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/watch", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On     bool    `json:"on"`
			League request `json:"league"`
		}
		if !read(w, r, &in) {
			return
		}
		version := l.leagueVersion(in.League.League)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.watch = nil
		if in.On {
			if len(in.League.League) < 2 || version == "" {
				fail(w, errors.New("choose at least two working teams to watch"))
				return
			}
			l.watch, l.watched = &in.League, version
		}
		reply(w, map[string]bool{"on": in.On})
	})
	mux.HandleFunc("GET /runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		path, ok := l.dataPath(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		compare := ""
		if id := r.URL.Query().Get("compare"); id != "" {
			if compare, ok = l.dataPath(id); !ok {
				http.NotFound(w, r)
				return
			}
		}
		var out bytes.Buffer
		if err := agenttest.RenderReport(&out, path, compare); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(out.Bytes())
	})
	return localOnly(mux)
}

// dataPath finds a finished run's report data. The ID must be a known run.
func (l *lab) dataPath(id string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.runs[id]
	if r == nil || r.Status != "done" {
		return "", false
	}
	return filepath.Join(l.data, "runs", r.ID, "results-report.json"), true
}

func defaultOpponents() []string {
	var out []string
	for _, t := range society.DefaultTeams() {
		out = append(out, t.Policy)
	}
	return out
}

// localOnly refuses other websites and rebound host names: the Lab compiles and
// runs the strategies it is given, so only its own page may ask it to.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "the Lab only answers on this computer", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			origin, err := url.Parse(r.Header.Get("Origin"))
			if err != nil || origin.Host != r.Host || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "use the Lab's own page", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func read(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		fail(w, err)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

package native

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// The agents a Scanner reads, as agent_type values.
const (
	AgentClaudeCode = "claude-code"
	AgentCodex      = "codex"
)

// Default bounds of one scan (spec §4).
const (
	DefaultMaxFiles = 2000
	DefaultMaxBytes = 256 << 20
	// maxEntries bounds the directory entries one scan walks.
	maxEntries = 200_000
	// maxCalls bounds the calls kept per agent per day.
	maxCalls = 500_000
)

// Dirs returns where the agents keep their session files on this machine
// (spec §3), for the user whose home is home: Claude Code's projects under
// ~/.claude, ~/.config/claude and CLAUDE_CONFIG_DIR, and Codex's sessions
// under CODEX_HOME, or ~/.codex without it.
func Dirs(home string, getenv func(string) string) (claude, codex []string) {
	claude = []string{filepath.Join(home, ".claude", "projects"), filepath.Join(home, ".config", "claude", "projects")}
	if d := getenv("CLAUDE_CONFIG_DIR"); d != "" && filepath.IsAbs(d) {
		claude = append(claude, filepath.Join(d, "projects"))
	}
	codexHome := filepath.Join(home, ".codex")
	if d := getenv("CODEX_HOME"); d != "" && filepath.IsAbs(d) {
		codexHome = d
	}
	return dedupeDirs(claude), []string{filepath.Join(codexHome, "sessions")}
}

func dedupeDirs(dirs []string) []string {
	var out []string
	for _, d := range dirs {
		if d = filepath.Clean(d); !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// ScanConfig configures a Scanner.
type ScanConfig struct {
	// ClaudeDirs and CodexDirs are where the session files are (Dirs).
	ClaudeDirs, CodexDirs []string
	// MaxFiles and MaxBytes bound one scan; zero means the defaults. A file
	// cut short by MaxBytes continues at the next scan.
	MaxFiles int
	MaxBytes int64
	// Now gives the time; nil means time.Now. Location places it in a day;
	// nil means time.Local.
	Now      func() time.Time
	Location *time.Location
}

// Scanner reads today's usage from the agents' files, continuing each file
// where the last scan stopped (spec §4). Its state is in memory only: after a
// restart it reads today's files again.
type Scanner struct {
	cfg ScanConfig

	mu    sync.Mutex
	day   string
	files map[string]*fileState // by path
}

// fileState is what the scans of one file have found so far.
type fileState struct {
	agent  string
	info   os.FileInfo // at the last read: its identity and size
	offset int64
	calls  map[string]Call // today's, by Key
	codex  *CodexFile
	window *PlanWindows
}

// Day is one agent's usage for the day.
type Day struct {
	Calls, Sessions uint64
	Tokens          Tokens
	// ByModel holds the tokens per model, to price them (N5). Model names
	// never leave the worker (D-053).
	ByModel map[string]Tokens
	// Windows are the plan limits the agent's newest file reports (Codex),
	// or nil.
	Windows *PlanWindows
}

// Report is what one scan found.
type Report struct {
	// Date is the day the figures cover, YYYY-MM-DD in Location.
	Date string
	// Agents holds the agents that have files, by agent_type.
	Agents map[string]Day
	// Truncated means a bound was hit: the figures may be low until a later
	// scan catches up.
	Truncated bool
	// Bad, TooLong and Unreadable count lines that could not be read, lines
	// over MaxLine and files that could not be opened, in this scan.
	Bad, TooLong, Unreadable int
	// BytesRead is how much this scan read.
	BytesRead int64
}

// NewScanner returns a Scanner.
func NewScanner(cfg ScanConfig) *Scanner {
	if cfg.MaxFiles <= 0 {
		cfg.MaxFiles = DefaultMaxFiles
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	return &Scanner{cfg: cfg, files: map[string]*fileState{}}
}

// candidate is a session file found by the walk.
type candidate struct {
	path, agent string
	info        os.FileInfo
}

// Scan reads what is new in today's files and returns today's figures. Scans
// do not overlap: a second waits for the first.
func (s *Scanner) Scan() Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now().In(s.cfg.Location)
	y, m, d := now.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, s.cfg.Location)
	rep := Report{Date: now.Format(time.DateOnly), Agents: map[string]Day{}}
	if rep.Date != s.day {
		// A new day: yesterday's figures go, and today's files are read
		// from the start.
		s.day, s.files = rep.Date, map[string]*fileState{}
	}

	var today []candidate
	var newestCodex *candidate
	entries := 0
	walk := func(dirs []string, agent string) {
		for _, dir := range dirs {
			_ = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
				if err != nil {
					// A missing folder is normal (the agent is not used
					// here); an unreadable one is counted and skipped.
					if !errors.Is(err, fs.ErrNotExist) {
						rep.Unreadable++
					}
					return nil
				}
				if entries++; entries > maxEntries {
					rep.Truncated = true
					return filepath.SkipAll
				}
				// Regular .jsonl files only; symlinks are never followed.
				if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".jsonl") {
					return nil
				}
				info, err := e.Info()
				if err != nil {
					return nil
				}
				c := candidate{path: path, agent: agent, info: info}
				if agent == AgentCodex && (newestCodex == nil || info.ModTime().After(newestCodex.info.ModTime())) {
					newestCodex = &c
				}
				if !info.ModTime().Before(midnight) {
					today = append(today, c)
				}
				return nil
			})
		}
	}
	walk(s.cfg.ClaudeDirs, AgentClaudeCode)
	walk(s.cfg.CodexDirs, AgentCodex)

	// The most recently changed first, so a bound leaves out the oldest.
	slices.SortFunc(today, func(a, b candidate) int { return b.info.ModTime().Compare(a.info.ModTime()) })
	if len(today) > s.cfg.MaxFiles {
		today, rep.Truncated = today[:s.cfg.MaxFiles], true
	}
	// The newest rollout gives Codex's plan windows even when it is older
	// than today: a weekly window outlasts the day (spec §2).
	if newestCodex != nil && !slices.ContainsFunc(today, func(c candidate) bool { return c.path == newestCodex.path }) {
		today = append(today, *newestCodex)
	}
	budget := s.cfg.MaxBytes
	for _, c := range today {
		s.read(c, midnight, &budget, &rep)
	}
	s.total(&rep)
	return rep
}

// read reads what is new in one file, within the byte budget. A single line
// longer than the whole budget would never be passed; with the defaults that
// needs a line 32 times MaxLine.
func (s *Scanner) read(c candidate, midnight time.Time, budget *int64, rep *Report) {
	st := s.files[c.path]
	if st != nil && (!os.SameFile(st.info, c.info) || c.info.Size() < st.offset) {
		delete(s.files, c.path) // replaced or cut: read it again from the start
		st = nil
	}
	if st != nil && c.info.Size() == st.offset {
		st.info = c.info
		return // nothing new
	}
	if *budget <= 0 {
		rep.Truncated = true
		return
	}
	f, err := os.Open(c.path)
	if err != nil {
		rep.Unreadable++
		return
	}
	defer f.Close()
	if st == nil {
		st = &fileState{agent: c.agent, calls: map[string]Call{}}
		if c.agent == AgentCodex {
			st.codex = &CodexFile{}
		}
		s.files[c.path] = st
	}
	st.info = c.info
	if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
		rep.Unreadable++
		return
	}
	n := min(c.info.Size()-st.offset, *budget)
	if n < c.info.Size()-st.offset {
		rep.Truncated = true
	}
	r := io.LimitReader(f, n)
	var rd Read
	switch c.agent {
	case AgentClaudeCode:
		rd, err = ReadClaude(r)
	case AgentCodex:
		var cr CodexRead
		cr, err = st.codex.Read(r)
		rd = cr.Read
		if cr.Windows != nil && (st.window == nil || !cr.Windows.At.Before(st.window.At)) {
			st.window = cr.Windows
		}
	}
	if err != nil {
		rep.Unreadable++
		return
	}
	*budget -= rd.Consumed
	st.offset += rd.Consumed
	rep.BytesRead += rd.Consumed
	rep.Bad += rd.Bad
	rep.TooLong += rd.TooLong
	for _, call := range rd.Calls {
		if call.At.In(midnight.Location()).Format(time.DateOnly) != midnight.Format(time.DateOnly) {
			continue // not today's
		}
		if len(st.calls) >= maxCalls {
			rep.Truncated = true
			break
		}
		st.calls[call.Key] = call
	}
}

// total adds up today's calls per agent, one per Key across all files: a
// resumed session can repeat a call in a new file.
func (s *Scanner) total(rep *Report) {
	seen := map[string]map[string]bool{}     // agent → Keys
	sessions := map[string]map[string]bool{} // agent → sessions
	for _, st := range s.files {
		day, ok := rep.Agents[st.agent]
		if !ok {
			day.ByModel = map[string]Tokens{}
			seen[st.agent], sessions[st.agent] = map[string]bool{}, map[string]bool{}
		}
		for key, c := range st.calls {
			if seen[st.agent][key] {
				continue
			}
			seen[st.agent][key] = true
			day.Calls++
			day.Tokens = day.Tokens.add(c.Tokens)
			day.ByModel[c.Model] = day.ByModel[c.Model].add(c.Tokens)
			if c.Session != "" {
				sessions[st.agent][c.Session] = true
			}
		}
		day.Sessions = uint64(len(sessions[st.agent]))
		// The latest plan limits among the files read (Codex).
		if w := st.window; w != nil && (day.Windows == nil || w.At.After(day.Windows.At)) {
			cp := *w
			cp.Windows = slices.Clone(w.Windows)
			day.Windows = &cp
		}
		rep.Agents[st.agent] = day
	}
}

func (t Tokens) add(u Tokens) Tokens {
	return Tokens{Input: t.Input + u.Input, Output: t.Output + u.Output, CacheRead: t.CacheRead + u.CacheRead,
		CacheWrite: t.CacheWrite + u.CacheWrite, CacheWrite1h: t.CacheWrite1h + u.CacheWrite1h}
}

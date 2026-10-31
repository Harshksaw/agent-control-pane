package hometools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

// Limits on one connection.
const (
	// helloWait bounds the checks and the two lines a client sends.
	helloWait = 5 * time.Second
	// callWait bounds a tool call: open_agent and end_agent wait for the
	// control plane (commandWait) and list_projects runs git (listWait).
	callWait = 60 * time.Second
	// maxLine bounds a line a client sends.
	maxLine = 64 << 10
	// maxAncestors bounds the walk up from a peer to the Home pane.
	maxAncestors = 64
)

// errUnsupported means this platform cannot check a Home socket peer.
var errUnsupported = errors.New("the Home socket's checks need Linux")

// Home is what the server needs to know of the Home slot: the process in
// its pane, which every process of the Home agent descends from.
// *session.Manager implements it.
type Home interface {
	// Home returns session.ErrNoHome when no Home agent is running.
	Home(ctx context.Context) (sessionID string, pane pty.Pane, err error)
}

// Handler answers a tool call that passed the checks. Its error is shown to
// the Home agent.
type Handler interface {
	Handle(ctx context.Context, tool string, args json.RawMessage) (any, error)
}

// Server is the daemon's end of the Home socket (spec §4.4). It listens for
// as long as the worker runs, and each connection passes three checks or is
// closed:
//
//  1. Same user: the peer's uid is the worker's (SO_PEERCRED).
//  2. Inside the Home tab: the peer descends from the Home pane's process,
//     found by walking parents in /proc. A process that left the tree
//     (double fork, reparented) is refused: the walk fails closed.
//  3. The current Home token, sent first and compared in constant time.
//
// While no Home agent runs, a same-user peer is told so, and nothing else.
// The checks stop other tabs' agents from using the Home tools by accident;
// they do not stop a determined process of the same user (spec §4.4).
type Server struct {
	stateDir string
	home     Home
	handler  Handler
	log      *slog.Logger
	uid      int
	// parent finds a process's parent: /proc in production.
	parent func(pid int) (int, error)

	ln     *net.UnixListener
	ctx    context.Context
	cancel context.CancelFunc
	work   sync.WaitGroup
}

// Listen creates the Home socket in stateDir, replacing one a previous
// worker left (the state directory is locked, so none is in use), and a
// token if there is none, and serves it until Close.
func Listen(stateDir string, home Home, handler Handler, log *slog.Logger) (*Server, error) {
	s, err := newServer(stateDir, home, handler, log)
	if err != nil {
		return nil, err
	}
	s.start()
	return s, nil
}

// newServer is Listen without serving yet, so a test can set the server's
// view of users and processes first.
func newServer(stateDir string, home Home, handler Handler, log *slog.Logger) (*Server, error) {
	if !Supported {
		return nil, errUnsupported
	}
	path := filepath.Join(stateDir, SocketFile)
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode().Type() != os.ModeSocket {
			return nil, fmt.Errorf("%s is not a socket; remove it", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("the Home socket: %w", err)
	}
	ln.SetUnlinkOnClose(true)
	// The state directory is 0700; the socket is 0600 as well.
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("the Home socket: %w", err)
	}
	if _, err := readToken(stateDir); err != nil {
		if err := RenewToken(stateDir); err != nil {
			_ = ln.Close()
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		stateDir: stateDir, home: home, handler: handler, log: log,
		uid: os.Getuid(), parent: parent,
		ln: ln, ctx: ctx, cancel: cancel,
	}, nil
}

func (s *Server) start() {
	s.work.Add(1)
	go s.serve()
}

// Close stops listening, removes the socket, ends every call and waits for
// them.
func (s *Server) Close() error {
	s.cancel()
	err := s.ln.Close()
	s.work.Wait()
	return err
}

func (s *Server) serve() {
	defer s.work.Done()
	for {
		c, err := s.ln.AcceptUnix()
		if err != nil {
			if s.ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				s.log.Warn("the Home socket stopped accepting", slog.Any("error", err))
			}
			return
		}
		s.work.Add(1)
		go func() {
			defer s.work.Done()
			defer func() { _ = c.Close() }()
			s.handle(c)
		}()
	}
}

// handle runs the checks on one connection, then its one call. Nothing a
// client sends is logged: arguments may name folders, and the token is a
// secret.
func (s *Server) handle(c *net.UnixConn) {
	ctx, cancel := context.WithTimeout(s.ctx, helloWait+callWait)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Now()) })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(helloWait))

	uid, pid, err := peer(c)
	if err != nil || uid != s.uid {
		s.log.Warn("refused a Home socket connection from another user")
		return
	}
	r := bufio.NewReaderSize(c, maxLine)
	_, pane, err := s.home.Home(ctx)
	if errors.Is(err, session.ErrNoHome) {
		// Read the call first: closing with it unread would reset the
		// connection, and the answer with it.
		var h hello
		var req Request
		if readLine(r, &h) == nil && readLine(r, &req) == nil {
			s.reply(c, nil, session.ErrNoHome)
		}
		return
	}
	if err != nil {
		s.log.Warn("refused a Home socket connection: the Home tab's process is unknown", slog.Any("error", err))
		return
	}
	if !s.descends(pid, pane.PID) {
		s.log.Warn("refused a Home socket connection from a process outside the Home tab", slog.Int("pid", pid))
		return
	}
	var h hello
	if err := readLine(r, &h); err != nil {
		return
	}
	current, err := readToken(s.stateDir)
	if err != nil || !tokenMatches(h.Token, current) {
		s.log.Warn("refused a Home socket connection with a wrong or old token", slog.Int("pid", pid))
		return
	}
	var req Request
	if err := readLine(r, &req); err != nil {
		return
	}
	_ = c.SetDeadline(time.Now().Add(callWait))
	result, err := s.handler.Handle(ctx, req.Tool, req.Args)
	if err != nil {
		s.log.Info("Home tool call failed", slog.String("tool", req.Tool), slog.Any("error", err))
	} else {
		s.log.Info("Home tool call", slog.String("tool", req.Tool))
	}
	s.reply(c, result, err)
}

// descends reports whether pid is ancestor or one of its descendants.
func (s *Server) descends(pid, ancestor int) bool {
	for range maxAncestors {
		if pid == ancestor {
			return true
		}
		if pid <= 1 {
			return false
		}
		p, err := s.parent(pid)
		if err != nil {
			return false
		}
		pid = p
	}
	return false
}

func (s *Server) reply(c *net.UnixConn, result any, err error) {
	var resp Response
	if err != nil {
		resp.Error = err.Error()
	} else if resp.Result, err = json.Marshal(result); err != nil {
		resp = Response{Error: "the worker could not encode its answer"}
	}
	b, _ := json.Marshal(resp)
	_, _ = c.Write(append(b, '\n'))
}

// readLine reads one JSON line, at most the reader's size, into v.
func readLine(r *bufio.Reader, v any) error {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}

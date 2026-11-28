// Command ro-ci checks commits on the VPS and reports them to GitHub as the
// five commit statuses branch protection requires (D-036). It replaces the
// GitHub Actions CI workflow; see
// docs/superpowers/specs/2026-10-18-in-house-ci-design.md.
//
//	ro-ci watch                  check main and open pull requests until stopped (the service)
//	ro-ci run SHA [PR]           check one commit now, e.g. again after a flaky test
//	ro-ci logs SHA [CHECK]       print a commit's logs (CHECK: go, typescript, python, protocol, codegen)
//	ro-ci release                release tags once their checks pass, until stopped (ro-release's service)
//	ro-ci release-retry TAG      try a failed release again
//
// Settings (environment):
//
//	RO_CI_REPO           owner/name                      default Harshksaw/agent-control-pane
//	RO_CI_TOKEN_FILE     the GitHub token                default /etc/ro-ci/github-token
//	RO_CI_GITHUB_API     the API's base URL              default https://api.github.com
//	RO_CI_LOG_DIR        where logs go                   default /var/lib/ro-ci/logs
//	RO_CI_MIRROR         the bare mirror ro-ci-check clones from   default /var/lib/ro-ci/repo.git
//	RO_CI_REPO_URL       what the mirror fetches         default https://github.com/$RO_CI_REPO.git
//	RO_CI_CHECK_COMMAND  what runs one check, given the check, the commit and "pr" or "main"
//	                     default: sudo -n -u ro-ci-run /opt/ro-ci/bin/ro-ci-check
//	RO_CI_INTERVAL       how often to look for work      default 30s
//	RO_CI_TIMEOUT        the limit for one check         default 20m
//	RO_RELEASE_DOWNLOADS where releases are published    default /var/www/ro-downloads
//	RO_RELEASE_COMMAND   what builds, signs, publishes and deploys one tag, given the tag and its commit
//	                     default /opt/ro-ci/bin/ro-release-build
//	RO_RELEASE_DEPLOY_MAIN  on: ro-ci release also deploys the head of main once its checks pass (D-040)
//	                     default on; root's switch is RO_DEPLOY_MAIN in /etc/remote-orchestrator/deploy.env
//	RO_RELEASE_DEPLOY_REQUEST  the request file root's ro-deploy-request.path watches
//	                     default /var/lib/ro-release/deploy-request
//	RO_DEPLOY_RESULT     root's answer to it                default /var/lib/ro-deploy/result
//	RO_RELEASE_DEPLOY_WAIT  how long to wait for that answer   default 150m
//	                     (longer than ro-deploy-request.service may run, stop included)
//	RO_RELEASE_DEPLOY_TRIES  asks for one head of main at most  default 6
//	RO_RELEASE_DEPLOY_BACKOFF  the wait after a "retry" answer, doubled each time,
//	                     at most RO_RELEASE_DEPLOY_MAX_BACKOFF  default 1m, 15m
//	RO_RELEASE_AUTO_TAG  on: tag the head of main vX.Y.(Z+1) once it is green and changed
//	                     what workers download (D-085)  default on; off without the deploy key
//	RO_RELEASE_PUSH_KEY  the deploy key that pushes those tags   default /etc/ro-release/deploy-key
//	RO_RELEASE_KNOWN_HOSTS  GitHub's ssh host keys           default /etc/ro-release/github_known_hosts
//	RO_RELEASE_PUSH_URL  where tags are pushed            default git@github.com:$RO_CI_REPO.git
//	RO_RELEASE_AUTO_RETRY  the wait after a failed push    default 15m
//
// ro-release's unit sets RO_CI_LOG_DIR and RO_CI_MIRROR to its own
// directories.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/ci"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

const usage = `usage: ro-ci watch
       ro-ci run SHA [PR]
       ro-ci logs SHA [CHECK]
       ro-ci release
       ro-ci release-retry TAG`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], config.FromOS(), os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "ro-ci:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, env *config.Env, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	logDir := env.String("RO_CI_LOG_DIR", "/var/lib/ro-ci/logs")
	if args[0] == "logs" {
		return printLogs(args[1:], logDir, out)
	}

	tokenFile := env.String("RO_CI_TOKEN_FILE", "/etc/ro-ci/github-token")
	token, err := os.ReadFile(tokenFile)
	if err != nil {
		return fmt.Errorf("read the GitHub token: %w", err)
	}
	command := strings.Fields(env.String("RO_CI_CHECK_COMMAND", "sudo -n -u ro-ci-run /opt/ro-ci/bin/ro-ci-check"))
	interval := env.Duration("RO_CI_INTERVAL", 30*time.Second)
	timeout := env.Duration("RO_CI_TIMEOUT", 20*time.Minute)
	if err := env.Err(); err != nil {
		return err
	}
	if len(command) == 0 {
		return errors.New("RO_CI_CHECK_COMMAND is empty")
	}
	log, err := logging.New(errOut, logging.Options{Service: "ro-ci", Level: "info", Format: "text"})
	if err != nil {
		return err
	}
	repo := env.String("RO_CI_REPO", "Harshksaw/agent-control-pane")
	mirror := ci.Mirror{
		Dir:       env.String("RO_CI_MIRROR", "/var/lib/ro-ci/repo.git"),
		URL:       env.String("RO_CI_REPO_URL", "https://github.com/"+repo+".git"),
		TokenFile: tokenFile,
	}
	s := &ci.Service{
		GitHub: &ci.RESTClient{
			BaseURL: env.String("RO_CI_GITHUB_API", "https://api.github.com"),
			Repo:    repo,
			Token:   strings.TrimSpace(string(token)),
		},
		Fetch:   mirror.Fetch,
		Runner:  ci.CommandRunner{Command: command},
		LogDir:  logDir,
		Timeout: timeout,
		Recheck: interval,
		Log:     log,
	}

	releaser := &ci.Releaser{
		GitHub:    s.GitHub,
		Mirror:    mirror,
		Downloads: env.String("RO_RELEASE_DOWNLOADS", "/var/www/ro-downloads"),
		Command:   strings.Fields(env.String("RO_RELEASE_COMMAND", "/opt/ro-ci/bin/ro-release-build")),
		LogDir:    logDir,
		Log:       log,
	}

	switch args[0] {
	case "release":
		if len(args) != 1 || len(releaser.Command) == 0 {
			return errors.New(usage)
		}
		switch on := env.String("RO_RELEASE_DEPLOY_MAIN", "on"); on {
		case "on":
			releaser.Main = &ci.MainDeploy{
				GitHub:     s.GitHub,
				Mirror:     mirror,
				Request:    env.String("RO_RELEASE_DEPLOY_REQUEST", "/var/lib/ro-release/deploy-request"),
				Result:     env.String("RO_DEPLOY_RESULT", "/var/lib/ro-deploy/result"),
				State:      filepath.Join(logDir, "main-deploy"),
				Wait:       env.Duration("RO_RELEASE_DEPLOY_WAIT", 150*time.Minute),
				Poll:       time.Second,
				Tries:      env.Int("RO_RELEASE_DEPLOY_TRIES", 6),
				Backoff:    env.Duration("RO_RELEASE_DEPLOY_BACKOFF", time.Minute),
				MaxBackoff: env.Duration("RO_RELEASE_DEPLOY_MAX_BACKOFF", 15*time.Minute),
				Log:        log,
			}
			if err := env.Err(); err != nil {
				return err
			}
			if m := releaser.Main; m.Tries < 1 || m.Backoff <= 0 || m.MaxBackoff < m.Backoff || m.Wait <= 0 {
				return errors.New("RO_RELEASE_DEPLOY_TRIES must be at least 1, and the deploy waits positive with MAX_BACKOFF >= BACKOFF")
			}
		case "off":
		default:
			return fmt.Errorf("RO_RELEASE_DEPLOY_MAIN must be on or off, got %q", on)
		}
		switch on := env.String("RO_RELEASE_AUTO_TAG", "on"); on {
		case "on":
			key := env.String("RO_RELEASE_PUSH_KEY", "/etc/ro-release/deploy-key")
			hosts := env.String("RO_RELEASE_KNOWN_HOSTS", "/etc/ro-release/github_known_hosts")
			retry := env.Duration("RO_RELEASE_AUTO_RETRY", 15*time.Minute)
			if err := env.Err(); err != nil {
				return err
			}
			if retry <= 0 {
				return errors.New("RO_RELEASE_AUTO_RETRY must be positive")
			}
			ssh, err := ci.SSHCommandFor(key, hosts)
			if err != nil {
				// Not fatal: tags pushed by hand still release.
				log.Warn("auto release off: no usable deploy key or GitHub host keys (infra/ci/README.md)", "err", err)
				break
			}
			releaser.Auto = &ci.AutoTag{
				GitHub:     s.GitHub,
				Mirror:     mirror,
				PushURL:    env.String("RO_RELEASE_PUSH_URL", "git@github.com:"+repo+".git"),
				SSHCommand: ssh,
				RetryAfter: retry,
				Log:        log,
			}
		case "off":
		default:
			return fmt.Errorf("RO_RELEASE_AUTO_TAG must be on or off, got %q", on)
		}
		log.Info("releasing tags", "downloads", releaser.Downloads, "interval", interval.String(),
			"deploy_main", releaser.Main != nil, "auto_tag", releaser.Auto != nil)
		return releaser.Watch(ctx, interval)
	case "release-retry":
		if len(args) != 2 {
			return errors.New(usage)
		}
		if err := releaser.Retry(args[1]); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s will be released again on the next look\n", args[1])
		return nil
	case "watch":
		if len(args) != 1 {
			return errors.New(usage)
		}
		log.Info("watching", "repo", repo, "interval", interval.String())
		return s.Watch(ctx, interval)
	case "run":
		if len(args) < 2 || len(args) > 3 {
			return errors.New(usage)
		}
		j := ci.Job{SHA: args[1]}
		if len(args) == 3 {
			if j.PR, err = strconv.Atoi(args[2]); err != nil || j.PR <= 0 {
				return fmt.Errorf("PR must be a pull request number, got %q", args[2])
			}
		}
		passed, err := s.Run(ctx, j)
		if err != nil {
			return err
		}
		if !passed {
			return fmt.Errorf("%s did not pass; see ro-ci logs %s", j, j.SHA)
		}
		fmt.Fprintf(out, "%s passed\n", j)
		return nil
	default:
		return errors.New(usage)
	}
}

// printLogs prints one check's log, or every check's in order. A commit
// may be given by a prefix of its SHA, as git allows.
func printLogs(args []string, logDir string, out io.Writer) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New(usage)
	}
	dirs, err := filepath.Glob(filepath.Join(logDir, filepath.Base(args[0])+"*"))
	if err != nil {
		return err
	}
	switch len(dirs) {
	case 0:
		return fmt.Errorf("no logs for %s in %s (kept 14 days)", args[0], logDir)
	case 1:
	default:
		return fmt.Errorf("%s matches %d commits; give more of the SHA", args[0], len(dirs))
	}
	checks := ci.Checks
	if len(args) == 2 {
		checks = nil
		for _, c := range ci.Checks {
			if c.ID == args[1] {
				checks = []ci.Check{c}
			}
		}
		if checks == nil {
			return fmt.Errorf("unknown check %q (go, typescript, python, protocol, codegen)", args[1])
		}
	}
	for _, c := range checks {
		b, err := os.ReadFile(filepath.Join(dirs[0], c.ID+".log"))
		if errors.Is(err, os.ErrNotExist) {
			continue // not run (yet, or superseded)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "===== %s =====\n", c.Name)
		if _, err := out.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// Package version holds build metadata, set at link time:
//
//	go build -ldflags "-X github.com/Harshksaw/agent-control-pane/go/internal/platform/version.Version=v0.1.0"
package version

// Version is the semantic version of the binary.
var Version = "0.0.0-dev"

// Commit is the source commit the binary was built from.
var Commit = "unknown"

// WorkerRelease is the published release a control plane built from this
// code offers its workers, which update themselves to it (D-033, D-040).
// For a release build it is that release; for a build of main between
// releases (a dev Version) it is the newest release that is published and
// part of this code, so workers keep following releases. Empty offers
// nothing. infra/deploy/install.sh and scripts/release/build.sh set it.
var WorkerRelease = ""

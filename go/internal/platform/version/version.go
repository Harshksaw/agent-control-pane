// Package version holds build metadata, set at link time:
//
//	go build -ldflags "-X github.com/Harshksaw/agent-control-pane/go/internal/platform/version.Version=v0.1.0"
package version

// Version is the semantic version of the binary.
var Version = "0.0.0-dev"

// Commit is the source commit the binary was built from.
var Commit = "unknown"

package files

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

// readBatch is how many directory entries are read at a time. The entries
// kept are cut back to the cap as they are read, so a folder of a million
// files never holds a million entries in memory.
const readBatch = 1024

// entry is one listed name before it becomes a protobuf entry. name is the
// file system's bytes, which may not be UTF-8.
type entry struct {
	name  string
	lower string // the sort key
	kind  workerv1.DirectoryListing_Kind
	// info is the entry's own Lstat, or, for a symlink shown as what it
	// points to, its target's Stat. Nil if neither could be read.
	info fs.FileInfo
	// target is the resolved target of a symlink shown as what it points to.
	target  string
	outside bool
}

// list answers a ListDirectory.
func (s *Service) list(ctx context.Context, log *slog.Logger, path string) result {
	if path == "" {
		path = s.cfg.Roots.Root()
	}
	dir, err := s.cfg.Roots.ResolvePath(path)
	if err != nil {
		return failure(codeFor(err))
	}
	entries, total, err := s.readDir(dir)
	if err != nil {
		return failure(codeFor(err))
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.name
	}
	g := s.gitFor(ctx, log, dir, names)

	listing := &workerv1.DirectoryListing{
		Path:      dir,
		Root:      s.cfg.Roots.Root(),
		Parent:    s.cfg.Roots.Parent(dir),
		Truncated: total > len(entries),
		Git:       g.info,
	}
	for _, e := range entries {
		// git's maps are keyed by the name's bytes, as git prints paths. A
		// name clean changes is flagged invalid_name: it cannot be opened,
		// since the browser does not hold its real bytes, and ResolvePath
		// refuses such a name anyway.
		name, invalid := clean(e.name)
		pe := &workerv1.DirectoryListing_Entry{
			Name:          name,
			Kind:          e.kind,
			Git:           g.states[e.name],
			Ignored:       g.ignored[e.name],
			OutsideRoot:   e.outside,
			ChangedInside: e.kind == workerv1.DirectoryListing_KIND_DIRECTORY && g.inside[e.name],
			InvalidName:   invalid,
		}
		if e.info != nil {
			pe.ModifiedUnixMs = e.info.ModTime().UnixMilli()
		}
		if e.kind == workerv1.DirectoryListing_KIND_FILE {
			if e.info != nil {
				pe.Size = uint64(max(e.info.Size(), 0))
			}
			pe.Sensitive = Sensitive(e.name) || e.target != "" && Sensitive(filepath.Base(e.target))
		}
		listing.Entries = append(listing.Entries, pe)
	}
	return result{listing: listing}
}

// readDir returns dir's entries, folders first, then by name ignoring case,
// cut to the cap; total counts every entry. .git is never listed.
func (s *Service) readDir(dir string) (kept []entry, total int, err error) {
	// dir is resolved, so Lstat sees what it names.
	if fi, err := s.lstatResolved(dir); err != nil {
		return nil, 0, err
	} else if !fi.IsDir() {
		return nil, 0, errNotDirectory
	}
	// The open refuses what is no longer a folder, and a symlink swapped in
	// since dir was resolved (ELOOP); the entries are read from its handle.
	if s.openHook != nil {
		s.openHook(dir)
	}
	f, err := openDir(dir)
	if err != nil {
		return nil, 0, swapped(dir, err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return nil, 0, err
	} else if !fi.IsDir() {
		return nil, 0, errNotDirectory
	}
	limit := s.cfg.MaxEntries
	for {
		batch, err := f.ReadDir(readBatch)
		for _, d := range batch {
			if d.Name() == ".git" {
				continue
			}
			total++
			kept = append(kept, s.classify(dir, d))
		}
		if len(kept) > 2*limit {
			sortEntries(kept)
			kept = kept[:limit]
		}
		if errors.Is(err, io.EOF) || err == nil && len(batch) == 0 {
			break
		}
		if err != nil {
			return nil, 0, err
		}
	}
	sortEntries(kept)
	if len(kept) > limit {
		kept = kept[:limit]
	}
	// Only the entries kept need their size and time.
	for i := range kept {
		if kept[i].info == nil && kept[i].target == "" {
			kept[i].info, _ = os.Lstat(filepath.Join(dir, kept[i].name))
		}
	}
	return kept, total, nil
}

// classify decides an entry's kind. A symlink is followed when its target
// resolves inside the root or the workspace, and is shown as what it points
// to; otherwise it is KIND_SYMLINK, with outside_root when the target lies
// outside. A broken link, a loop, and a target the worker may not read or
// whose name is not UTF-8 are KIND_SYMLINK too: none can be opened.
func (s *Service) classify(dir string, d fs.DirEntry) entry {
	e := entry{name: d.Name(), lower: strings.ToLower(d.Name())}
	t := d.Type()
	switch {
	case t.IsDir():
		e.kind = workerv1.DirectoryListing_KIND_DIRECTORY
	case t.IsRegular():
		e.kind = workerv1.DirectoryListing_KIND_FILE
	case t&fs.ModeSymlink != 0:
		e.kind = workerv1.DirectoryListing_KIND_SYMLINK
		link := filepath.Join(dir, e.name)
		target, err := s.cfg.Roots.ResolvePath(link)
		switch {
		case errors.Is(err, projects.ErrSymlinkLoop):
			// Not followed, and not outside either: it leads nowhere.
		case errors.Is(err, projects.ErrOutsideRoot):
			e.outside = true
		case err == nil:
			if fi, err := os.Stat(target); err == nil {
				e.kind, e.info, e.target = kindOf(fi.Mode()), fi, target
			}
		}
		if e.target == "" {
			e.info, _ = os.Lstat(link)
		}
	default:
		e.kind = workerv1.DirectoryListing_KIND_OTHER
	}
	return e
}

func kindOf(m fs.FileMode) workerv1.DirectoryListing_Kind {
	switch {
	case m.IsDir():
		return workerv1.DirectoryListing_KIND_DIRECTORY
	case m.IsRegular():
		return workerv1.DirectoryListing_KIND_FILE
	}
	return workerv1.DirectoryListing_KIND_OTHER
}

// sortEntries puts folders first, then everything else, each by name
// compared case-insensitively; the exact name breaks ties.
func sortEntries(es []entry) {
	slices.SortFunc(es, func(a, b entry) int {
		ad, bd := a.kind == workerv1.DirectoryListing_KIND_DIRECTORY, b.kind == workerv1.DirectoryListing_KIND_DIRECTORY
		if ad != bd {
			if ad {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.lower, b.lower), cmp.Compare(a.name, b.name))
	})
}

package workers_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
)

func TestUpdateSetsAndClearsTagsAndNotesWithAnEventPerChange(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.join(t)
	v, err := f.svc.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Worker.Tags) != 0 || v.Worker.Notes != "" {
		t.Fatalf("a joined worker has tags %v notes %q, want none", v.Worker.Tags, v.Worker.Notes)
	}
	before := len(f.eventTypes(t, id))

	v, err = f.svc.Update(ctx, id, testAccount, workers.Update{
		Tags:  ptr([]string{"Acme API", "gpu", "GPU"}),
		Notes: ptr("  Runs the Acme agent.\r\nRepo in ~/src/acme.\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.Worker.Tags, []string{"acme-api", "gpu"}) || v.Worker.Notes != "Runs the Acme agent.\nRepo in ~/src/acme." {
		t.Errorf("after set: tags %v notes %q, want them normalised", v.Worker.Tags, v.Worker.Notes)
	}

	// The same values again, as typed differently, record nothing; a name
	// change alongside leaves the tags and notes alone.
	v, err = f.svc.Update(ctx, id, testAccount, workers.Update{
		Name:  ptr("build-box"),
		Tags:  ptr([]string{"acme-api", "Gpu"}),
		Notes: ptr("Runs the Acme agent.\nRepo in ~/src/acme."),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.Worker.Tags, []string{"acme-api", "gpu"}) || v.Worker.Notes == "" {
		t.Errorf("after the same values: tags %v notes %q", v.Worker.Tags, v.Worker.Notes)
	}

	// Clear both: an empty slice and an empty string.
	v, err = f.svc.Update(ctx, id, testAccount, workers.Update{Tags: ptr([]string{}), Notes: ptr("  ")})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Worker.Tags) != 0 || v.Worker.Notes != "" || v.Worker.Name != "build-box" {
		t.Errorf("after clearing: tags %v notes %q name %q", v.Worker.Tags, v.Worker.Notes, v.Worker.Name)
	}

	got := f.eventTypes(t, id)[before:]
	want := []events.Type{
		events.WorkerTagsChanged, events.WorkerNotesChanged,
		events.WorkerRenamed,
		events.WorkerTagsChanged, events.WorkerNotesChanged,
	}
	if !equalTypes(got, want...) {
		t.Errorf("events = %v, want %v", got, want)
	}
	evts, err := f.store.ListEventsUnscoped(ctx, events.SubjectWorker, id)
	if err != nil {
		t.Fatal(err)
	}
	tagsSet, notesSet := evts[before].Payload, evts[before+1].Payload
	if tagsSet["account_id"] != testAccount || fmt.Sprint(tagsSet["tags"]) != "[acme-api gpu]" {
		t.Errorf("tags payload = %v", tagsSet)
	}
	if fmt.Sprint(notesSet["length"]) != "40" {
		t.Errorf("notes payload = %v, want length 40", notesSet)
	}
	for _, e := range evts {
		for k, val := range e.Payload {
			if s, ok := val.(string); ok && strings.Contains(s, "Acme agent") {
				t.Errorf("%s payload %s holds the notes' text", e.Type, k)
			}
		}
	}
	if p := evts[len(evts)-2].Payload; fmt.Sprint(p["tags"]) != "[]" {
		t.Errorf("cleared tags payload = %v, want an empty set", p)
	}
	if p := evts[len(evts)-1].Payload; fmt.Sprint(p["length"]) != "0" {
		t.Errorf("cleared notes payload = %v, want length 0", p)
	}
}

func TestUpdateRefusesBadTagsOrNotesAndChangesNothing(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.join(t)
	if _, err := f.svc.Update(ctx, id, testAccount, workers.Update{Tags: ptr([]string{"keep"}), Notes: ptr("keep")}); err != nil {
		t.Fatal(err)
	}
	tooMany := make([]string, worker.MaxTags+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("t%d", i)
	}
	for name, tc := range map[string]struct {
		u    workers.Update
		want error
	}{
		"bad tag":          {workers.Update{Tags: ptr([]string{"ok", "no!"})}, worker.ErrInvalidTag},
		"too many tags":    {workers.Update{Tags: &tooMany}, worker.ErrTooManyTags},
		"long notes":       {workers.Update{Notes: ptr(strings.Repeat("a", worker.MaxNotesLength+1))}, worker.ErrInvalidNotes},
		"control in notes": {workers.Update{Notes: ptr("a\x1b[31mb")}, worker.ErrInvalidNotes},
		// One bad field refuses the whole update.
		"good name, bad tag": {workers.Update{Name: ptr("changed"), Tags: ptr([]string{"-x"})}, worker.ErrInvalidTag},
	} {
		if _, err := f.svc.Update(ctx, id, testAccount, tc.u); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	v, err := f.svc.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.Worker.Tags, []string{"keep"}) || v.Worker.Notes != "keep" || v.Worker.Name == "changed" {
		t.Errorf("a refused update changed the worker: tags %v notes %q name %q", v.Worker.Tags, v.Worker.Notes, v.Worker.Name)
	}
}

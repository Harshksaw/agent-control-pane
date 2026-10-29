package workers_test

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

func ptr[T any](v T) *T { return &v }

// join makes a worker that testAccount owns.
func (f fixture) join(t *testing.T) string {
	t.Helper()
	id := ids.New(ids.Worker)
	if _, err := f.svc.Join(context.Background(), joinReq(f.code(t, testAccount).Code, id), testIP); err != nil {
		t.Fatal(err)
	}
	return id
}

var randomName = regexp.MustCompile(`^[a-z]+-[a-z]+$`)

func TestJoinGivesANewWorkerARandomNameAndIconThatARejoinKeeps(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.join(t)
	v, err := f.svc.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	if !randomName.MatchString(v.Worker.Name) {
		t.Errorf("name %q, want adjective-animal", v.Worker.Name)
	}
	if _, ok := worker.ParseIcon(v.Worker.Icon); !ok {
		t.Errorf("icon %q is not a valid icon", v.Worker.Icon)
	}
	if v.Worker.DisplayName != "build box" || v.Worker.ShownName() != v.Worker.Name {
		t.Errorf("display %q shown %q: the host name is kept and the random name is shown", v.Worker.DisplayName, v.Worker.ShownName())
	}

	if _, err := f.svc.Update(ctx, id, testAccount, workers.Update{Name: ptr("mine")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, id), testIP); err != nil {
		t.Fatal(err)
	}
	after, err := f.svc.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	if after.Worker.Name != "mine" || after.Worker.Icon != v.Worker.Icon {
		t.Errorf("after rejoin: name %q icon %q, want mine and %q", after.Worker.Name, after.Worker.Icon, v.Worker.Icon)
	}
}

func TestUpdateSetsAndClearsEachFieldWithAnEventPerChange(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.join(t)
	before := len(f.eventTypes(t, id))

	// The join picked a random icon (D-032). Set one it didn't pick, or this
	// first update changes nothing and records no icon event.
	icon := worker.Icon{Glyph: "rocket", Color: "violet"}
	joined, err := f.svc.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	if joined.Worker.Icon == icon.String() {
		icon.Color = "teal"
	}
	v, err := f.svc.Update(ctx, id, testAccount, workers.Update{Name: ptr("  build-box  "), Icon: &icon})
	if err != nil {
		t.Fatal(err)
	}
	if v.Worker.Name != "build-box" || v.Worker.Icon != icon.String() {
		t.Errorf("after set: name %q icon %q, want the trimmed name and %s", v.Worker.Name, v.Worker.Icon, icon)
	}

	// The same values again change nothing and record nothing.
	if _, err := f.svc.Update(ctx, id, testAccount, workers.Update{Name: ptr("build-box"), Icon: &icon}); err != nil {
		t.Fatal(err)
	}

	// Only the name: the icon stays. Then clear both.
	if _, err := f.svc.Update(ctx, id, testAccount, workers.Update{Name: ptr("")}); err != nil {
		t.Fatal(err)
	}
	v, err = f.svc.Get(ctx, id, testAccount)
	if err != nil {
		t.Fatal(err)
	}
	if v.Worker.Name != "" || v.Worker.ShownName() != "build box" || v.Worker.Icon != icon.String() {
		t.Errorf("after clearing the name: name %q shown %q icon %q", v.Worker.Name, v.Worker.ShownName(), v.Worker.Icon)
	}
	if _, err := f.svc.Update(ctx, id, testAccount, workers.Update{Icon: &worker.Icon{}}); err != nil {
		t.Fatal(err)
	}

	got := f.eventTypes(t, id)[before:]
	want := []events.Type{events.WorkerRenamed, events.WorkerIconChanged, events.WorkerRenamed, events.WorkerIconChanged}
	if !equalTypes(got, want...) {
		t.Errorf("events = %v, want %v", got, want)
	}
	evts, err := f.store.ListEventsUnscoped(ctx, events.SubjectWorker, id)
	if err != nil {
		t.Fatal(err)
	}
	if p := evts[before].Payload; p["account_id"] != testAccount || p["name"] != "build-box" {
		t.Errorf("renamed payload = %v", p)
	}
	if p := evts[len(evts)-1].Payload; p["icon"] != "" {
		t.Errorf("cleared icon payload = %v, want an empty icon", p)
	}
}

func TestUpdateIsForTheOwnerOnly(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.addAccount(t, "acct_other")
	id := f.join(t)
	for _, acct := range []string{"acct_other", ""} {
		_, err := f.svc.Update(ctx, id, acct, workers.Update{Name: ptr("taken")})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("update as %q: %v, want ErrNotFound", acct, err)
		}
	}
	_, err := f.svc.Update(ctx, ids.New(ids.Worker), testAccount, workers.Update{Name: ptr("x")})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown worker: %v, want ErrNotFound", err)
	}
	if v, _ := f.svc.Get(ctx, id, testAccount); v.Worker.Name == "taken" {
		t.Error("a refused update changed the name")
	}
}

func TestUpdateRefusesABadNameOrIcon(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.join(t)
	long := make([]rune, worker.MaxNameLength+1)
	for i := range long {
		long[i] = 'é'
	}
	for name, u := range map[string]workers.Update{
		"blank name":       {Name: ptr("   ")},
		"long name":        {Name: ptr(string(long))},
		"control in name":  {Name: ptr("a\tb")},
		"unknown glyph":    {Icon: &worker.Icon{Glyph: "unicorn", Color: "red"}},
		"unknown colour":   {Icon: &worker.Icon{Glyph: "cat", Color: "beige"}},
		"glyph, no colour": {Icon: &worker.Icon{Glyph: "cat"}},
	} {
		_, err := f.svc.Update(ctx, id, testAccount, u)
		if !errors.Is(err, worker.ErrInvalidName) && !errors.Is(err, worker.ErrInvalidIcon) {
			t.Errorf("%s: %v, want a validation error", name, err)
		}
	}
	if _, err := f.svc.Update(ctx, id, testAccount, workers.Update{Name: ptr(string(long[:worker.MaxNameLength]))}); err != nil {
		t.Errorf("a %d-character name: %v", worker.MaxNameLength, err)
	}
}

package approval

import "testing"

func TestClassifyPerToolKind(t *testing.T) {
	const wt = "/srv/work/exec_1"
	inside := []string{"src/main.go"}
	insideAbs := []string{"/srv/work/exec_1/README.md"}
	outside := []string{"/etc/passwd"}
	escape := []string{"../exec_2/secret"}

	type row struct {
		kind  ToolKind
		paths []string
		// verdicts for read-only, ask, trusted
		ro, ask, trusted Verdict
	}
	A, D, H := VerdictAllow, VerdictDeny, VerdictAsk
	rows := map[string]row{
		"read inside":             {KindRead, inside, A, A, A},
		"read inside, absolute":   {KindRead, insideAbs, A, A, A},
		"read with no paths":      {KindRead, nil, H, H, A},
		"read outside":            {KindRead, outside, H, H, A},
		"read escaping with ..":   {KindRead, escape, H, H, A},
		"search inside":           {KindSearch, inside, A, A, A},
		"search outside":          {KindSearch, outside, H, H, A},
		"search with no paths":    {KindSearch, nil, H, H, A},
		"search an empty path":    {KindSearch, []string{""}, H, H, A},
		"think":                   {KindThink, nil, A, A, A},
		"edit inside":             {KindEdit, inside, D, A, A},
		"edit with no paths":      {KindEdit, nil, D, H, A},
		"edit outside":            {KindEdit, outside, D, H, A},
		"edit inside and outside": {KindEdit, append(inside, outside...), D, H, A},
		"edit escaping with ..":   {KindEdit, escape, D, H, A},
		"edit an empty path":      {KindEdit, []string{""}, D, H, A},
		"edit under ~":            {KindEdit, []string{"~/.bashrc"}, D, H, A},
		"edit under ~user":        {KindEdit, []string{"~root/.bashrc"}, D, H, A},
		"edit through $HOME":      {KindEdit, []string{"$HOME/.ssh/authorized_keys"}, D, H, A},
		"edit through ${VAR}":     {KindEdit, []string{"src/${X}/a.go"}, D, H, A},
		"read under ~":            {KindRead, []string{"~/.ssh/id_ed25519"}, H, H, A},
		"edit a file named a~":    {KindEdit, []string{"src/a.go~"}, D, A, A},
		"move inside":             {KindMove, []string{"a.go", "b.go"}, D, A, A},
		"move out":                {KindMove, []string{"a.go", "/tmp/a.go"}, D, H, A},
		"delete inside":           {KindDelete, inside, D, H, A},
		"execute":                 {KindExecute, nil, D, H, A},
		"switch mode":             {KindSwitchMode, nil, D, H, A},
		"fetch":                   {KindFetch, nil, H, H, A},
		// Unknown kinds go to a human, whatever the policy.
		"other":        {KindOther, inside, H, H, H},
		"empty kind":   {"", inside, H, H, H},
		"unknown kind": {"teleport", inside, H, H, H},
	}
	for name, r := range rows {
		call := ToolCall{Title: name, Kind: r.kind, Paths: r.paths}
		for _, c := range []struct {
			policy PolicyName
			want   Verdict
		}{{PolicyReadOnly, r.ro}, {PolicyAsk, r.ask}, {PolicyTrusted, r.trusted}} {
			if got := (Policy{Name: c.policy, Worktree: wt}).Classify(call); got != c.want {
				t.Errorf("%s under %s: got %s, want %s", name, c.policy, got, c.want)
			}
		}
	}
}

func TestClassifyFailsTowardAHuman(t *testing.T) {
	read := ToolCall{Kind: KindRead, Paths: []string{"a.go"}}
	if got := (Policy{Name: "yolo", Worktree: "/srv/w"}).Classify(read); got != VerdictAsk {
		t.Errorf("unknown policy: got %s, want ask", got)
	}
	if got := (Policy{Name: PolicyAsk}).Classify(read); got != VerdictAsk {
		t.Errorf("no worktree: got %s, want ask", got)
	}
	if got := (Policy{Name: PolicyAsk, Worktree: "relative/wt"}).Classify(read); got != VerdictAsk {
		t.Errorf("relative worktree: got %s, want ask", got)
	}
	// A worktree of / (a configuration error) places nothing inside it.
	if got := (Policy{Name: PolicyAsk, Worktree: "/"}).Classify(ToolCall{Kind: KindEdit, Paths: []string{"/etc/passwd"}}); got != VerdictAsk {
		t.Errorf("worktree /: got %s, want ask", got)
	}
	// A sibling directory sharing the worktree's name as a prefix is outside it.
	edit := ToolCall{Kind: KindEdit, Paths: []string{"/srv/w-other/a.go"}}
	if got := (Policy{Name: PolicyAsk, Worktree: "/srv/w"}).Classify(edit); got != VerdictAsk {
		t.Errorf("sibling with a shared prefix: got %s, want ask", got)
	}
}

func TestParsePolicyName(t *testing.T) {
	for _, s := range []string{"read-only", "ask", "trusted"} {
		if p, err := ParsePolicyName(s); err != nil || string(p) != s {
			t.Errorf("ParsePolicyName(%q) = %q, %v", s, p, err)
		}
	}
	for _, s := range []string{"", "readonly", "Ask", "always"} {
		if _, err := ParsePolicyName(s); err == nil {
			t.Errorf("ParsePolicyName(%q) succeeded", s)
		}
	}
}

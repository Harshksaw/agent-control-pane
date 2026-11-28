package ci

import "context"

// AutoTagForTest runs the auto tag's step as Watch does after Next.
func (r *Releaser) AutoTagForTest(ctx context.Context) bool { return r.autoTag(ctx) }

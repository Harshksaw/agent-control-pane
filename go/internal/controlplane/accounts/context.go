package accounts

import "context"

type ctxKey struct{}

// WithAccount returns a context carrying the signed-in account. The HTTP
// layer sets it once the session resolves; handlers read it with
// FromContext.
func WithAccount(ctx context.Context, a Account) context.Context {
	return context.WithValue(ctx, ctxKey{}, a)
}

// FromContext returns the signed-in account, if any.
func FromContext(ctx context.Context) (Account, bool) {
	a, ok := ctx.Value(ctxKey{}).(Account)
	return a, ok
}

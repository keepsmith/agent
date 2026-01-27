package openbao

import "context"

// Authenticator authenticates using ambient cloud credentials.
type Authenticator func(ctx context.Context, role string, mount string) (string, error)

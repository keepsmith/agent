//go:build local && openbao

package local

import (
	"context"

	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

type insecureAuthenticator struct{}

func (a *insecureAuthenticator) Authenticate(context.Context, string, string) (string, error) {
	return "hunter2", nil
}

func (a *insecureAuthenticator) Invalidate(string, string) {}

// NewInsecureAuthenticator returns a function that authenticates with a local OpenBao server using a hard-coded
// root token.
func NewInsecureAuthenticator(string, types.HTTPClient) openbaotypes.Authenticator {
	return &insecureAuthenticator{}
}

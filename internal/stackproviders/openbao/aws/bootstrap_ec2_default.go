//go:build aws && openbao && !development

package aws

import "context"

// developmentBuildParams is empty in non-development builds.
type developmentBuildParams struct{} //nolint:unused

func (b *EC2Bootstrapper) maybeInstallDevelopmentExtras(_ context.Context) error {
	return nil
}

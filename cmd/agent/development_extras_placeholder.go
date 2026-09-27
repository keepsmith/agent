//go:build !development

package main

import "context"

func maybeInstallDevelopmentExtras(context.Context) error {
	return nil
}

// SPDX-License-Identifier: MPL-2.0

//go:build !development

package main

import "context"

func maybeInstallDevelopmentExtras(context.Context) error {
	return nil
}

// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package nodectl

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsRotatedLog(t *testing.T) {
	cases := map[string]bool{
		"audit.log":                    false,
		"audit.log-20260521-120000.gz": true,
		"audit.log-20260521-120000":    true,
		"audit.log.1.gz":               true,
		"audit.log.1":                  true,
		"lost+found":                   false,
		"openbao.log":                  false,
	}

	for name, want := range cases {
		assert.Equalf(t, want, isRotatedLog(name), "isRotatedLog(%q)", name)
	}
}

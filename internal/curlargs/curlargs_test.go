// SPDX-License-Identifier: MPL-2.0

package curlargs_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/keepsmith/agent/internal/curlargs"
)

func TestCurlArgs(t *testing.T) {
	url := "https://www.example.com/file.txt"

	testCases := []struct {
		name string
		opts []curlargs.Option
		want string
	}{
		{
			name: "with no options",
			want: "--retry 5 --retry-delay 5 --retry-all-errors --fail --silent --show-error --location https://www.example.com/file.txt",
		},
		{
			name: "with custom output",
			opts: []curlargs.Option{curlargs.WithOutput("out.txt")},
			want: "--retry 5 --retry-delay 5 --retry-all-errors --fail --silent --show-error --location --output out.txt https://www.example.com/file.txt",
		},
		{
			name: "with custom --retry",
			opts: []curlargs.Option{curlargs.WithRetryCount(10)},
			want: "--retry 10 --retry-delay 5 --retry-all-errors --fail --silent --show-error --location https://www.example.com/file.txt",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, strings.Join(curlargs.New(url, tc.opts...), " "))
		})
	}
}

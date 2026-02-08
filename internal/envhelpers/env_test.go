package env_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	env "github.com/stackforger/agent/internal/envhelpers"
)

type destination struct {
	String string `env:"my_string"`
	Int    int    `env:"my_int" optional:"true"`
	Bool   bool   `env:"my_bool"`
}

func TestLoad(t *testing.T) {
	testCases := []struct {
		name    string
		envVars map[string]string
		want    destination
		wantErr string
	}{
		{
			name: "success, basic fields",
			envVars: map[string]string{
				"my_string": "foo",
				"my_int":    "23",
				"my_bool":   "true",
			},
			want: destination{
				String: "foo",
				Int:    23,
				Bool:   true,
			},
		},
		{
			name: "with a bool set as 1",
			envVars: map[string]string{
				"my_string": "foo",
				"my_int":    "23",
				"my_bool":   "1",
			},
			want: destination{
				String: "foo",
				Int:    23,
				Bool:   true,
			},
		},
		{
			name: "with a non-optional field missing",
			envVars: map[string]string{
				"my_int":  "23",
				"my_bool": "1",
			},
			wantErr: "missing or empty environment variable: \"my_string\"",
		},
		{
			name: "with an optional field missing",
			envVars: map[string]string{
				"my_string": "foo",
				"my_bool":   "1",
			},
			want: destination{
				String: "foo",
				Bool:   true,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.envVars {
				t.Setenv(k, v)
			}

			var dest destination
			err := env.Load(&dest)
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.want, dest)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}

// SPDX-License-Identifier: MPL-2.0

//go:build aws && openbao

package aws_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	secretsmanagertypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/aws"
)

const testCASecretName = "keepsmith-openbao-ca-abc123"

func newCAStore(sm aws.SecretsManagerClient) *aws.OpenBaoCAStore {
	return aws.NewOpenBaoCAStore(sm, testCASecretName, nil, "", slog.New(slog.DiscardHandler))
}

func TestOpenBaoCAStoreGet(t *testing.T) {
	t.Run("secret exists", func(t *testing.T) {
		stored, err := json.Marshal(aws.OpenBaoCASecret{CACertPEM: "cert", CAKeyPEM: "key"})
		require.NoError(t, err)

		sm := mocks.NewSecretsManagerClient(t)
		sm.EXPECT().
			GetSecretValue(mock.Anything, mock.Anything).
			Return(&secretsmanager.GetSecretValueOutput{SecretString: awssdk.String(string(stored))}, nil)

		ca, ok, err := newCAStore(sm).Get(t.Context())
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "cert", ca.CACertPEM)
		assert.Equal(t, "key", ca.CAKeyPEM)
	})

	t.Run("not found returns false", func(t *testing.T) {
		sm := mocks.NewSecretsManagerClient(t)
		sm.EXPECT().
			GetSecretValue(mock.Anything, mock.Anything).
			Return(nil, &secretsmanagertypes.ResourceNotFoundException{})

		_, ok, err := newCAStore(sm).Get(t.Context())
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("malformed json", func(t *testing.T) {
		sm := mocks.NewSecretsManagerClient(t)
		sm.EXPECT().
			GetSecretValue(mock.Anything, mock.Anything).
			Return(&secretsmanager.GetSecretValueOutput{SecretString: awssdk.String("{")}, nil)

		_, ok, err := newCAStore(sm).Get(t.Context())
		require.EqualError(t, err, "unmarshal CA secret: unexpected end of JSON input")
		require.False(t, ok)
	})
}

func TestOpenBaoCAStoreStore(t *testing.T) {
	t.Run("new cert wins", func(t *testing.T) {
		sm := mocks.NewSecretsManagerClient(t)
		sm.EXPECT().
			CreateSecret(mock.Anything, mock.Anything).
			Run(func(_ context.Context, input *secretsmanager.CreateSecretInput, _ ...func(*secretsmanager.Options)) {
				assert.Equal(t, testCASecretName, awssdk.ToString(input.Name))
			}).
			Return(&secretsmanager.CreateSecretOutput{}, nil)

		ca, err := newCAStore(sm).Store(t.Context(), "new cert", "new key")
		require.NoError(t, err)
		assert.Equal(t, "new cert", ca.CACertPEM)
		assert.Equal(t, "new key", ca.CAKeyPEM)
	})

	t.Run("existing cert wins", func(t *testing.T) {
		stored, err := json.Marshal(aws.OpenBaoCASecret{CACertPEM: "existing cert", CAKeyPEM: "existing key"})
		require.NoError(t, err)

		sm := mocks.NewSecretsManagerClient(t)
		sm.EXPECT().
			CreateSecret(mock.Anything, mock.Anything).
			Return(nil, &secretsmanagertypes.ResourceExistsException{})
		sm.EXPECT().
			GetSecretValue(mock.Anything, mock.Anything).
			Return(&secretsmanager.GetSecretValueOutput{SecretString: awssdk.String(string(stored))}, nil)

		ca, err := newCAStore(sm).Store(t.Context(), "new cert", "new key")
		require.NoError(t, err)
		assert.Equal(t, "existing cert", ca.CACertPEM)
		assert.Equal(t, "existing key", ca.CAKeyPEM)
	})

	t.Run("scheduled for deletion", func(t *testing.T) {
		stored, err := json.Marshal(aws.OpenBaoCASecret{CACertPEM: "restored cert", CAKeyPEM: "restored key"})
		require.NoError(t, err)

		sm := mocks.NewSecretsManagerClient(t)
		sm.EXPECT().
			CreateSecret(mock.Anything, mock.Anything).
			Return(nil, &secretsmanagertypes.InvalidRequestException{})
		sm.EXPECT().
			RestoreSecret(mock.Anything, mock.Anything).
			Return(&secretsmanager.RestoreSecretOutput{}, nil)
		sm.EXPECT().
			GetSecretValue(mock.Anything, mock.Anything).
			Return(&secretsmanager.GetSecretValueOutput{SecretString: awssdk.String(string(stored))}, nil)

		ca, err := newCAStore(sm).Store(t.Context(), "new cert", "new key")
		require.NoError(t, err)
		assert.Equal(t, "restored cert", ca.CACertPEM)
		assert.Equal(t, "restored key", ca.CAKeyPEM)
	})

	t.Run("create secret fails", func(t *testing.T) {
		sm := mocks.NewSecretsManagerClient(t)
		sm.EXPECT().
			CreateSecret(mock.Anything, mock.Anything).
			Return(nil, errors.New("boom"))

		_, err := newCAStore(sm).Store(t.Context(), "cert", "key")
		require.EqualError(t, err, "create CA secret: boom")
	})
}

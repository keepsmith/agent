package aws

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// CredentialsRetriever retrieves credentials.
type CredentialsRetriever func(ctx context.Context) (aws.Credentials, error)

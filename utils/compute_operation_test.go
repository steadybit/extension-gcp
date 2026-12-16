/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package utils

import (
	"errors"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComputeOperationError(t *testing.T) {
	assert.NoError(t, ComputeOperationError(&computepb.Operation{Status: computepb.Operation_DONE.Enum()}))
	assert.NoError(t, ComputeOperationError(&computepb.Operation{HttpErrorStatusCode: new(int32(200))}))

	err := ComputeOperationError(&computepb.Operation{Error: &computepb.Error{Errors: []*computepb.Errors{
		{Code: new("QUOTA_EXCEEDED"), Message: new("quota exceeded")},
		{Code: new("RESOURCE_NOT_READY"), Message: new("not ready")},
	}}})
	require.Error(t, err)
	assert.Equal(t, "QUOTA_EXCEEDED: quota exceeded; RESOURCE_NOT_READY: not ready", err.Error())

	err = ComputeOperationError(&computepb.Operation{HttpErrorStatusCode: new(int32(403)), HttpErrorMessage: new("FORBIDDEN")})
	require.Error(t, err)
	assert.Equal(t, "http status 403: FORBIDDEN", err.Error())
}

func TestComputeOperationDone(t *testing.T) {
	assert.True(t, ComputeOperationDone(&computepb.Operation{Status: computepb.Operation_DONE.Enum()}))
	assert.False(t, ComputeOperationDone(&computepb.Operation{Status: computepb.Operation_RUNNING.Enum()}))
	assert.False(t, ComputeOperationDone(nil))
}

func TestOperationProto(t *testing.T) {
	_, err := OperationProto(nil, errors.New("denied"))
	assert.EqualError(t, err, "denied")

	_, err = OperationProto(nil, nil)
	assert.EqualError(t, err, "gcp returned no operation")
}

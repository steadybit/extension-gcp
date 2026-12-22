/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package utils

import (
	"errors"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/stretchr/testify/assert"
)

func TestAcceptedOperation(t *testing.T) {
	assert.Equal(t, "GCP accepted the request.", AcceptedOperation("", "", false))
	assert.Equal(t, `GCP runs it as operation "op-1".`, AcceptedOperation("op-1", "", false))
	assert.Equal(t, `GCP runs it as operation "op-1" (status PENDING).`, AcceptedOperation("op-1", "PENDING", false))
	assert.Equal(t, `GCP has already completed it (operation "op-1").`, AcceptedOperation("op-1", "DONE", true))
}

func TestAcceptedComputeOperation(t *testing.T) {
	_, err := AcceptedComputeOperation(nil, errors.New("denied"))
	assert.EqualError(t, err, "denied")

	accepted, err := AcceptedComputeOperation(nil, nil)
	assert.NoError(t, err)
	assert.Equal(t, "GCP accepted the request.", accepted)

	accepted, err = acceptedComputeOperation(&computepb.Operation{Name: new("op-1"), Status: computepb.Operation_RUNNING.Enum()})
	assert.NoError(t, err)
	assert.Equal(t, `GCP runs it as operation "op-1" (status RUNNING).`, accepted)

	_, err = acceptedComputeOperation(&computepb.Operation{Name: new("op-1"), Status: computepb.Operation_DONE.Enum(),
		Error: &computepb.Error{Errors: []*computepb.Errors{{Code: new("QUOTA"), Message: new("exceeded")}}}})
	assert.EqualError(t, err, "QUOTA: exceeded")
}

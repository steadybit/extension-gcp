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

func TestToleratedReadFailure(t *testing.T) {
	failures := 0
	err := errors.New("unavailable")

	assert.NoError(t, ToleratedReadFailure(&failures, err, "target"))
	assert.NoError(t, ToleratedReadFailure(&failures, err, "target"))
	assert.Equal(t, 2, failures)
	assert.Equal(t, err, ToleratedReadFailure(&failures, err, "target"))
}

func TestInstancesStillRecreating(t *testing.T) {
	const prefix = "https://www.googleapis.com/compute/v1/projects/p/zones/z/instances/"
	managed := []*computepb.ManagedInstance{
		{Instance: new(prefix + "done"), CurrentAction: new("NONE"), InstanceStatus: new("RUNNING")},
		{Instance: new(prefix + "recreating"), CurrentAction: new("RECREATING"), InstanceStatus: new("STOPPING")},
		{Instance: new(prefix + "staging"), CurrentAction: new("NONE"), InstanceStatus: new("STAGING")},
		{Instance: new(prefix + "other"), CurrentAction: new("CREATING"), InstanceStatus: new("PROVISIONING")},
	}

	pending := InstancesStillRecreating(managed, []string{prefix + "done", prefix + "recreating", prefix + "staging", prefix + "missing"})

	assert.Equal(t, []RecreatingInstance{
		{Name: "recreating", State: "RECREATING"},
		{Name: "staging", State: "STAGING"},
		{Name: "missing", State: "not listed"},
	}, pending)
	assert.Equal(t, `"recreating" (RECREATING), "staging" (STAGING), "missing" (not listed)`, DescribeRecreatingInstances(pending))
	assert.Empty(t, InstancesStillRecreating(managed, []string{prefix + "done"}))
}

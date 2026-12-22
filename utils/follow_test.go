/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package utils

import (
	"errors"
	"testing"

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

/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package utils

import (
	"errors"
	"fmt"
	"strings"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
)

// ComputeOperation identifies a Compute Engine long-running operation, so a later Status or Stop request can look it
// up again. Zonal operations carry the zone, regional operations the region.
type ComputeOperation struct {
	Name    string
	Project string
	Zone    string `json:",omitempty"`
	Region  string `json:",omitempty"`
	// Done is set once the operation's outcome was reported.
	Done bool `json:",omitempty"`
}

// OperationProto unwraps the operation a Compute Engine client returns, so the callers can work with (and the tests
// can fake) the plain operation message.
func OperationProto(op *compute.Operation, err error) (*computepb.Operation, error) {
	if err != nil {
		return nil, err
	}
	if op == nil {
		return nil, errors.New("gcp returned no operation")
	}
	return op.Proto(), nil
}

// ComputeOperationDone reports whether GCP has finished the operation, successfully or not.
func ComputeOperationDone(op *computepb.Operation) bool {
	return op.GetStatus() == computepb.Operation_DONE
}

// ComputeOperationError returns the error of a finished operation, built from the error codes and messages GCP
// reported for it, or nil if the operation succeeded.
func ComputeOperationError(op *computepb.Operation) error {
	if errs := op.GetError().GetErrors(); len(errs) > 0 {
		parts := make([]string, 0, len(errs))
		for _, e := range errs {
			parts = append(parts, fmt.Sprintf("%s: %s", e.GetCode(), e.GetMessage()))
		}
		return errors.New(strings.Join(parts, "; "))
	}
	if code := op.GetHttpErrorStatusCode(); code != 0 && (code < 200 || code > 299) {
		return fmt.Errorf("http status %d: %s", code, op.GetHttpErrorMessage())
	}
	return nil
}

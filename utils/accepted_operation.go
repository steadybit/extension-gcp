/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package utils

import (
	"fmt"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
)

// AcceptedOperation returns a sentence for the message of a one-shot attack, which doesn't wait for the operation:
// the operation GCP created for the request and its status, if GCP reported one.
func AcceptedOperation(name string, status string, done bool) string {
	switch {
	case name == "":
		return "GCP accepted the request."
	case done:
		return fmt.Sprintf("GCP has already completed it (operation \"%s\").", name)
	case status == "":
		return fmt.Sprintf("GCP runs it as operation \"%s\".", name)
	default:
		return fmt.Sprintf("GCP runs it as operation \"%s\" (status %s).", name, status)
	}
}

// AcceptedComputeOperation is AcceptedOperation for the result of a Compute Engine request. It returns the error if GCP
// rejected the request or the operation has already failed.
func AcceptedComputeOperation(op *compute.Operation, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if op == nil {
		return AcceptedOperation("", "", false), nil
	}
	return acceptedComputeOperation(op.Proto())
}

func acceptedComputeOperation(op *computepb.Operation) (string, error) {
	done := ComputeOperationDone(op)
	if done {
		if err := ComputeOperationError(op); err != nil {
			return "", err
		}
	}
	status := ""
	if op.Status != nil {
		status = op.GetStatus().String()
	}
	return AcceptedOperation(op.GetName(), status, done), nil
}

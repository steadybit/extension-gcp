/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package utils

import "github.com/rs/zerolog/log"

// MaxReadFailures is how many reads in a row of an operation or resource a step follows may fail before the step
// reports an error. GCP read APIs fail transiently now and then; that alone shouldn't fail the step.
const MaxReadFailures = 3

// ToleratedReadFailure counts a failed read in failures. Below MaxReadFailures in a row it logs the error and returns
// nil, so the caller treats the change as still running and reads again on the next check; at MaxReadFailures it
// returns err. Reset failures to 0 after a successful read.
func ToleratedReadFailure(failures *int, err error, target string) error {
	*failures++
	if *failures >= MaxReadFailures {
		return err
	}
	log.Warn().Err(err).Str("target", target).Int("failures", *failures).
		Msg("Failed to read the state of a GCP change the step follows; reading it again with the next check.")
	return nil
}

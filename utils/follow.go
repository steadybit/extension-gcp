/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package utils

import (
	"fmt"
	"path"
	"strings"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/rs/zerolog/log"
	"google.golang.org/api/iterator"
)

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

// AllManagedInstances reads all pages of a managed-instance listing.
func AllManagedInstances(it *compute.ManagedInstanceIterator) ([]*computepb.ManagedInstance, error) {
	result := make([]*computepb.ManagedInstance, 0)
	for {
		mi, err := it.Next()
		if err == iterator.Done {
			return result, nil
		}
		if err != nil {
			return nil, err
		}
		result = append(result, mi)
	}
}

// RecreatingInstance is an instance the attack recreated that its MIG hasn't finished recreating yet.
type RecreatingInstance struct {
	Name  string // the instance's name, e.g. "web-1x2y"
	State string // its current action, its status if the action is done, or "not listed"
}

// InstancesStillRecreating returns the instances of urls that the MIG hasn't recreated yet: those missing from
// managed, with a current action other than NONE, or not RUNNING.
func InstancesStillRecreating(managed []*computepb.ManagedInstance, urls []string) []RecreatingInstance {
	byURL := make(map[string]*computepb.ManagedInstance, len(managed))
	for _, mi := range managed {
		byURL[mi.GetInstance()] = mi
	}
	pending := make([]RecreatingInstance, 0)
	for _, url := range urls {
		mi, ok := byURL[url]
		switch {
		case !ok:
			pending = append(pending, RecreatingInstance{Name: path.Base(url), State: "not listed"})
		case mi.GetCurrentAction() != "" && mi.GetCurrentAction() != "NONE":
			pending = append(pending, RecreatingInstance{Name: path.Base(url), State: mi.GetCurrentAction()})
		case mi.GetInstanceStatus() != "RUNNING":
			pending = append(pending, RecreatingInstance{Name: path.Base(url), State: mi.GetInstanceStatus()})
		}
	}
	return pending
}

// DescribeRecreatingInstances lists the instances for a message, e.g. `"web-1" (RECREATING), "web-2" (not listed)`.
func DescribeRecreatingInstances(instances []RecreatingInstance) string {
	parts := make([]string, 0, len(instances))
	for _, i := range instances {
		parts = append(parts, fmt.Sprintf("\"%s\" (%s)", i.Name, i.State))
	}
	return strings.Join(parts, ", ")
}

// DescribeDuration renders a time limit for a message, e.g. "30 minutes".
func DescribeDuration(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		if d == time.Minute {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}

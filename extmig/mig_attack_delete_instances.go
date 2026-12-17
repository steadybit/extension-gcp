/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extmig

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/action-kit/go/action_kit_sdk"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extbuild"
	"github.com/steadybit/extension-kit/extutil"
)

// MigDeleteInstancesState holds the sampled instance URLs to recreate on Start.
// This attack calls the MIG's RecreateInstances API — the target VMs are deleted and replaced from the
// current instance template. Unlike DeleteInstances, RecreateInstances preserves the MIG's targetSize,
// so an autoscaler-free MIG (like a fixed-size stateful pool) doesn't stay undersized after the attack.
// The VMs get new hardware identity (new instance IDs, boot times) but keep their names and any
// stateful-policy state.
type MigDeleteInstancesState struct {
	ProjectID  string
	Scope      string // "zonal" or "regional"
	Location   string // zone (e.g. us-central1-a) or region (e.g. us-central1)
	MigName    string
	Percentage int
	Instances  []string
	// Operation is the zonal or regional operation GCP started for the recreation. GCP finishes it once the
	// instances are flagged for recreation; its Done flag is set then, and the step goes on to wait until the MIG has
	// recreated the instances.
	Operation utils.ComputeOperation
	// Finished is set once the outcome of the step was reported: the instances are running again, or the operation
	// failed.
	Finished bool
	// ReadFailures counts the failed reads of the operation or the MIG's instances in a row, see
	// utils.ToleratedReadFailure.
	ReadFailures int
	// StartedAt is when Start requested the recreation; the step reports an error if the recreated instances aren't
	// running again within recreationTimeLimit.
	StartedAt time.Time
}

// recreationTimeLimit bounds how long the step waits for the recreated instances to run again.
var recreationTimeLimit = 30 * time.Minute

type migDeleteInstancesAttack struct {
	zonalClientProvider    func(ctx context.Context, projectID string) (zonalMigApi, func(), error)
	regionalClientProvider func(ctx context.Context, projectID string) (regionalMigApi, func(), error)
	rng                    func(n int) []int
}

type zonalMigApi interface {
	ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesInstanceGroupManagersRequest, opts ...gaxOpt) ([]*computepb.ManagedInstance, error)
	RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesInstanceGroupManagerRequest, opts ...gaxOpt) (*computepb.Operation, error)
	GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, opts ...gaxOpt) (*computepb.Operation, error)
}

type regionalMigApi interface {
	ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesRegionInstanceGroupManagersRequest, opts ...gaxOpt) ([]*computepb.ManagedInstance, error)
	RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesRegionInstanceGroupManagerRequest, opts ...gaxOpt) (*computepb.Operation, error)
	GetRegionOperation(ctx context.Context, req *computepb.GetRegionOperationRequest, opts ...gaxOpt) (*computepb.Operation, error)
}

// zonalMigClient adapts the Compute Engine clients to zonalMigApi.
type zonalMigClient struct {
	*compute.InstanceGroupManagersClient
	operations *compute.ZoneOperationsClient
}

func (c *zonalMigClient) ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesInstanceGroupManagersRequest, opts ...gaxOpt) ([]*computepb.ManagedInstance, error) {
	return utils.AllManagedInstances(c.InstanceGroupManagersClient.ListManagedInstances(ctx, req, opts...))
}

func (c *zonalMigClient) RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesInstanceGroupManagerRequest, opts ...gaxOpt) (*computepb.Operation, error) {
	return utils.OperationProto(c.InstanceGroupManagersClient.RecreateInstances(ctx, req, opts...))
}

func (c *zonalMigClient) GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, opts ...gaxOpt) (*computepb.Operation, error) {
	return c.operations.Get(ctx, req, opts...)
}

// regionalMigClient adapts the Compute Engine clients to regionalMigApi.
type regionalMigClient struct {
	*compute.RegionInstanceGroupManagersClient
	operations *compute.RegionOperationsClient
}

func (c *regionalMigClient) ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesRegionInstanceGroupManagersRequest, opts ...gaxOpt) ([]*computepb.ManagedInstance, error) {
	return utils.AllManagedInstances(c.RegionInstanceGroupManagersClient.ListManagedInstances(ctx, req, opts...))
}

func (c *regionalMigClient) RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesRegionInstanceGroupManagerRequest, opts ...gaxOpt) (*computepb.Operation, error) {
	return utils.OperationProto(c.RegionInstanceGroupManagersClient.RecreateInstances(ctx, req, opts...))
}

func (c *regionalMigClient) GetRegionOperation(ctx context.Context, req *computepb.GetRegionOperationRequest, opts ...gaxOpt) (*computepb.Operation, error) {
	return c.operations.Get(ctx, req, opts...)
}

// gaxOpt is a local alias for gax.CallOption keeping the interfaces above terse.
type gaxOpt = gax.CallOption

var _ action_kit_sdk.Action[MigDeleteInstancesState] = (*migDeleteInstancesAttack)(nil)
var _ action_kit_sdk.ActionWithStatus[MigDeleteInstancesState] = (*migDeleteInstancesAttack)(nil)
var _ action_kit_sdk.ActionWithStop[MigDeleteInstancesState] = (*migDeleteInstancesAttack)(nil)

func NewMigDeleteInstancesAction() action_kit_sdk.ActionWithStop[MigDeleteInstancesState] {
	return &migDeleteInstancesAttack{
		zonalClientProvider: func(ctx context.Context, projectID string) (zonalMigApi, func(), error) {
			access, err := utils.GetGcpAccess(projectID)
			if err != nil {
				return nil, nil, err
			}
			c, err := compute.NewInstanceGroupManagersRESTClient(ctx, access.ClientOptions...)
			if err != nil {
				return nil, nil, err
			}
			ops, err := compute.NewZoneOperationsRESTClient(ctx, access.ClientOptions...)
			if err != nil {
				_ = c.Close()
				return nil, nil, err
			}
			return &zonalMigClient{InstanceGroupManagersClient: c, operations: ops}, func() {
				_ = c.Close()
				_ = ops.Close()
			}, nil
		},
		regionalClientProvider: func(ctx context.Context, projectID string) (regionalMigApi, func(), error) {
			access, err := utils.GetGcpAccess(projectID)
			if err != nil {
				return nil, nil, err
			}
			c, err := compute.NewRegionInstanceGroupManagersRESTClient(ctx, access.ClientOptions...)
			if err != nil {
				return nil, nil, err
			}
			ops, err := compute.NewRegionOperationsRESTClient(ctx, access.ClientOptions...)
			if err != nil {
				_ = c.Close()
				return nil, nil, err
			}
			return &regionalMigClient{RegionInstanceGroupManagersClient: c, operations: ops}, func() {
				_ = c.Close()
				_ = ops.Close()
			}, nil
		},
		rng: rand.Perm,
	}
}

func (a *migDeleteInstancesAttack) NewEmptyState() MigDeleteInstancesState {
	return MigDeleteInstancesState{}
}

func (a *migDeleteInstancesAttack) Describe() action_kit_api.ActionDescription {
	return action_kit_api.ActionDescription{
		Id:          MigDeleteInstancesActionId,
		Label:       "Recreate MIG instances",
		Description: "Recreates a percentage of RUNNING instances in a managed instance group. The MIG's targetSize is preserved (unlike deleteInstances, which shrinks it). Not reversible.",
		Version:     extbuild.GetSemverVersionStringOrUnknown(),
		Icon:        extutil.Ptr(targetIcon),
		TargetSelection: extutil.Ptr(action_kit_api.TargetSelection{
			TargetType: TargetIDMig,
			SelectionTemplates: extutil.Ptr([]action_kit_api.TargetSelectionTemplate{
				{
					Label:       "MIG name",
					Description: extutil.Ptr("Find MIG by name"),
					Query:       "gcp.mig.name=\"\"",
				},
			}),
		}),
		Technology:  extutil.Ptr("GCP"),
		Category:    extutil.Ptr("Compute Engine"),
		TimeControl: action_kit_api.TimeControlInternal,
		Kind:        action_kit_api.Attack,
		Parameters: []action_kit_api.ActionParameter{
			{
				Name:         "percentage",
				Label:        "Percentage of instances to recreate",
				Description:  extutil.Ptr("Percentage (1-100) of MIG's RUNNING instances to recreate. Defaults to 33%."),
				Type:         action_kit_api.ActionParameterTypeInteger,
				DefaultValue: extutil.Ptr("33"),
				Order:        extutil.Ptr(1),
				Required:     extutil.Ptr(true),
				MinValue:     extutil.Ptr(1),
				MaxValue:     extutil.Ptr(100),
			},
			{
				Name:         "confirmHighImpact",
				Label:        "Allow percentages above 50%",
				Description:  extutil.Ptr("Required to enable percentages above 50%. Acknowledges that more than half the MIG will be recreated simultaneously."),
				Type:         action_kit_api.ActionParameterTypeBoolean,
				DefaultValue: extutil.Ptr("false"),
				Order:        extutil.Ptr(2),
				Required:     extutil.Ptr(false),
			},
		},
		Status: extutil.Ptr(action_kit_api.MutatingEndpointReferenceWithCallInterval{CallInterval: extutil.Ptr("5s")}),
		Stop:   extutil.Ptr(action_kit_api.MutatingEndpointReference{}),
	}
}

func (a *migDeleteInstancesAttack) Prepare(ctx context.Context, state *MigDeleteInstancesState, request action_kit_api.PrepareActionRequestBody) (*action_kit_api.PrepareResult, error) {
	state.ProjectID = mustHave(request.Target.Attributes, "gcp.project.id")
	state.Scope = mustHave(request.Target.Attributes, "gcp.mig.scope")
	state.Location = mustHave(request.Target.Attributes, "gcp.mig.location")
	state.MigName = mustHave(request.Target.Attributes, "gcp.mig.name")
	if state.ProjectID == "" || state.Scope == "" || state.Location == "" || state.MigName == "" {
		return nil, extension_kit.ToError("Target is missing one of: gcp.project.id, gcp.mig.scope, gcp.mig.location, gcp.mig.name", nil)
	}
	pct := extutil.ToInt(request.Config["percentage"])
	if pct < 1 || pct > 100 {
		return nil, extension_kit.ToError("Percentage must be between 1 and 100", nil)
	}
	confirmHigh := extutil.ToBool(request.Config["confirmHighImpact"])
	if pct > 50 && !confirmHigh {
		return nil, extension_kit.ExtensionError{
			Title:  "Percentages above 50% require the \"Allow percentages above 50%\" flag",
			Detail: extutil.Ptr("Half the MIG will be recreated at once."),
		}
	}
	state.Percentage = pct

	allInstances, err := a.listRunningInstances(ctx, state)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to list MIG instances for %s/%s", state.Location, state.MigName), err)
	}
	if len(allInstances) == 0 {
		return nil, extension_kit.ToError(fmt.Sprintf("MIG %s/%s has no RUNNING instances to recreate", state.Location, state.MigName), nil)
	}
	sort.Strings(allInstances)
	// Use math.Floor (not math.Ceil) so the sample never exceeds the requested
	// percentage. math.Ceil on e.g. 3 * 50 / 100 = 1.5 rounds up to 2 = 67 %,
	// which silently bypasses the confirmHighImpact gate at >50 %. Floor with a
	// >=1 clamp keeps the "always kill at least one" property.
	sampleSize := int(math.Floor(float64(len(allInstances)) * float64(pct) / 100.0))
	if sampleSize < 1 {
		sampleSize = 1
	}
	if sampleSize > len(allInstances) {
		sampleSize = len(allInstances)
	}
	// Second guard: on very small MIGs the >=1 clamp can push the effective
	// ratio above 50 % (e.g. pct=50 on 1 instance → 100 %). Refuse when this
	// happens unless confirmHighImpact was explicitly set — otherwise the
	// safety gate is silently bypassed by MIG size, not by user request.
	if sampleSize*2 > len(allInstances) && !confirmHigh {
		return nil, extension_kit.ExtensionError{
			Title:  "Effective impact exceeds 50%",
			Detail: extutil.Ptr(fmt.Sprintf("%d of %d instance(s) would be affected, because a small MIG rounds up to a full instance. Set \"Allow percentages above 50%%\" to acknowledge.", sampleSize, len(allInstances))),
		}
	}
	perm := a.rng(len(allInstances))
	state.Instances = make([]string, 0, sampleSize)
	for i := 0; i < sampleSize; i++ {
		state.Instances = append(state.Instances, allInstances[perm[i]])
	}
	sort.Strings(state.Instances)
	return &action_kit_api.PrepareResult{
		Messages: extutil.Ptr([]action_kit_api.Message{{
			Level:   extutil.Ptr(action_kit_api.Info),
			Message: fmt.Sprintf("Selected %d of %d RUNNING instance(s) (%d%%) in MIG %s/%s for recreation", sampleSize, len(allInstances), pct, state.Location, state.MigName),
		}}),
	}, nil
}

func (a *migDeleteInstancesAttack) listRunningInstances(ctx context.Context, state *MigDeleteInstancesState) ([]string, error) {
	mig, closer, err := a.migReader(ctx, state)
	if err != nil {
		return nil, err
	}
	defer closer()
	managed, err := mig.managedInstances(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0)
	for _, mi := range managed {
		if mi.GetInstanceStatus() == "RUNNING" && mi.GetInstance() != "" {
			result = append(result, mi.GetInstance())
		}
	}
	return result, nil
}

func (a *migDeleteInstancesAttack) Start(ctx context.Context, state *MigDeleteInstancesState) (*action_kit_api.StartResult, error) {
	if len(state.Instances) == 0 {
		return nil, extension_kit.ToError("No instances selected for recreation", nil)
	}
	var op *computepb.Operation
	switch state.Scope {
	case "zonal":
		client, closer, err := a.zonalClientProvider(ctx, state.ProjectID)
		if err != nil {
			return nil, extension_kit.ToError(fmt.Sprintf("Failed to create MIG client for project %s", state.ProjectID), err)
		}
		defer closer()
		op, err = client.RecreateInstances(ctx, &computepb.RecreateInstancesInstanceGroupManagerRequest{
			Project:              state.ProjectID,
			Zone:                 state.Location,
			InstanceGroupManager: state.MigName,
			InstanceGroupManagersRecreateInstancesRequestResource: &computepb.InstanceGroupManagersRecreateInstancesRequest{
				Instances: state.Instances,
			},
		})
		if err != nil {
			return nil, extension_kit.ToError(fmt.Sprintf("Failed to recreate instances in MIG %s/%s", state.Location, state.MigName), err)
		}
		state.Operation = utils.ComputeOperation{Name: op.GetName(), Project: state.ProjectID, Zone: state.Location}
		state.StartedAt = time.Now()
	case "regional":
		client, closer, err := a.regionalClientProvider(ctx, state.ProjectID)
		if err != nil {
			return nil, extension_kit.ToError(fmt.Sprintf("Failed to create regional MIG client for project %s", state.ProjectID), err)
		}
		defer closer()
		op, err = client.RecreateInstances(ctx, &computepb.RecreateInstancesRegionInstanceGroupManagerRequest{
			Project:              state.ProjectID,
			Region:               state.Location,
			InstanceGroupManager: state.MigName,
			RegionInstanceGroupManagersRecreateRequestResource: &computepb.RegionInstanceGroupManagersRecreateRequest{
				Instances: state.Instances,
			},
		})
		if err != nil {
			return nil, extension_kit.ToError(fmt.Sprintf("Failed to recreate instances in regional MIG %s/%s", state.Location, state.MigName), err)
		}
		state.Operation = utils.ComputeOperation{Name: op.GetName(), Project: state.ProjectID, Region: state.Location}
		state.StartedAt = time.Now()
	default:
		return nil, extension_kit.ToError(fmt.Sprintf("unsupported MIG scope %q", state.Scope), nil)
	}
	if utils.ComputeOperationDone(op) {
		if err := finishMigOperation(state, op); err != nil {
			return nil, err
		}
	}
	return &action_kit_api.StartResult{Messages: migMessages(action_kit_api.Info,
		fmt.Sprintf("Recreation of %d instance(s) in MIG \"%s/%s\" requested; waiting for GCP to recreate them. The MIG's target size is preserved.", len(state.Instances), state.Location, state.MigName))}, nil
}

// Status follows the recreation once per call: first the operation until GCP has finished it, then the recreated
// instances until the MIG has recreated them and they are running again.
func (a *migDeleteInstancesAttack) Status(ctx context.Context, state *MigDeleteInstancesState) (*action_kit_api.StatusResult, error) {
	if state.Finished {
		return &action_kit_api.StatusResult{Completed: true}, nil
	}
	check, err := a.followRecreation(ctx, state, true)
	if err != nil {
		return nil, err
	}
	if check.progress != recreationDone {
		if err := recreationOverdue(state, check); err != nil {
			return nil, err
		}
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	return &action_kit_api.StatusResult{Completed: true, Messages: migMessages(action_kit_api.Info, migOutcomeMessage(state))}, nil
}

// Stop doesn't undo anything: recreated instances can't be brought back. It only reports what became of a
// recreation that was still running when the step was stopped.
func (a *migDeleteInstancesAttack) Stop(ctx context.Context, state *MigDeleteInstancesState) (*action_kit_api.StopResult, error) {
	if state.Finished || state.Operation.Name == "" {
		return nil, nil
	}
	check, err := a.followRecreation(ctx, state, false)
	if err != nil {
		return nil, err
	}
	switch check.progress {
	case recreationRunning:
		return &action_kit_api.StopResult{Messages: migMessages(action_kit_api.Warn,
			fmt.Sprintf("Recreation of instances in MIG \"%s/%s\" is still running in GCP (operation \"%s\"). It can't be cancelled and continues after the step.", state.Location, state.MigName, state.Operation.Name))}, nil
	case recreationRecreating:
		return &action_kit_api.StopResult{Messages: migMessages(action_kit_api.Warn,
			fmt.Sprintf("Recreation of instances in MIG \"%s/%s\" is still running in GCP%s. It can't be cancelled and continues after the step.", state.Location, state.MigName, stillRecreating(check.pending)))}, nil
	default:
		return &action_kit_api.StopResult{Messages: migMessages(action_kit_api.Info, migOutcomeMessage(state))}, nil
	}
}

type recreationProgress int

const (
	// recreationRunning means GCP hasn't finished the RecreateInstances operation yet.
	recreationRunning recreationProgress = iota
	// recreationRecreating means the operation is done, but the MIG is still recreating instances.
	recreationRecreating
	// recreationDone means the recreated instances are running again.
	recreationDone
)

type recreationCheck struct {
	progress recreationProgress
	// unknown is set when a read failed and was tolerated: the recreation is then reported as not progressed.
	unknown bool
	// pending lists the instances still being recreated, if known.
	pending []utils.RecreatingInstance
}

// recreationOverdue returns an error if the recreation isn't done recreationTimeLimit after Start.
func recreationOverdue(state *MigDeleteInstancesState, check recreationCheck) error {
	if check.unknown || state.StartedAt.IsZero() || time.Since(state.StartedAt) < recreationTimeLimit {
		return nil
	}
	detail := fmt.Errorf("operation %q is still running", state.Operation.Name)
	if check.progress == recreationRecreating {
		detail = fmt.Errorf("still being recreated: %s", utils.DescribeRecreatingInstances(check.pending))
	}
	return extension_kit.ToError(fmt.Sprintf("Recreation of %d instance(s) in MIG \"%s/%s\" not done after %s", len(state.Instances), state.Location, state.MigName, utils.DescribeDuration(recreationTimeLimit)), detail)
}

// followRecreation reads the operation once, unless it is already done, and then the MIG's instances once, and
// returns how far the recreation got. A failed operation is returned as error. With tolerateReads (in Status), a
// failed read is tolerated, see utils.ToleratedReadFailure, and the recreation is reported as not progressed;
// otherwise (in Stop) it is returned as error, so the agent retries.
func (a *migDeleteInstancesAttack) followRecreation(ctx context.Context, state *MigDeleteInstancesState, tolerateReads bool) (recreationCheck, error) {
	unchanged := recreationCheck{progress: recreationRunning, unknown: true}
	if state.Operation.Done {
		unchanged.progress = recreationRecreating
	}
	tolerate := func(err error) (recreationCheck, error) {
		if !tolerateReads {
			return unchanged, err
		}
		if err := utils.ToleratedReadFailure(&state.ReadFailures, err, migTarget(state)); err != nil {
			return unchanged, err
		}
		return unchanged, nil
	}

	mig, closer, err := a.migReader(ctx, state)
	if err != nil {
		return tolerate(extension_kit.ToError(fmt.Sprintf("Failed to create MIG client for project %s", state.ProjectID), err))
	}
	defer closer()

	if !state.Operation.Done {
		op, err := mig.operation(ctx)
		if err != nil {
			return tolerate(extension_kit.ToError(fmt.Sprintf("Failed to check operation \"%s\" of MIG \"%s/%s\"", state.Operation.Name, state.Location, state.MigName), err))
		}
		state.ReadFailures = 0
		if !utils.ComputeOperationDone(op) {
			return recreationCheck{progress: recreationRunning}, nil
		}
		if err := finishMigOperation(state, op); err != nil {
			return unchanged, err
		}
	}
	managed, err := mig.managedInstances(ctx)
	if err != nil {
		unchanged.progress = recreationRecreating
		return tolerate(extension_kit.ToError(fmt.Sprintf("Failed to list the instances of MIG \"%s/%s\"", state.Location, state.MigName), err))
	}
	state.ReadFailures = 0
	if pending := utils.InstancesStillRecreating(managed, state.Instances); len(pending) > 0 {
		return recreationCheck{progress: recreationRecreating, pending: pending}, nil
	}
	state.Finished = true
	return recreationCheck{progress: recreationDone}, nil
}

// migReader reads the operation and the instances of a zonal or regional MIG.
type migReader interface {
	operation(ctx context.Context) (*computepb.Operation, error)
	managedInstances(ctx context.Context) ([]*computepb.ManagedInstance, error)
}

// migReader returns a reader using one client for all reads, whatever the MIG's scope.
func (a *migDeleteInstancesAttack) migReader(ctx context.Context, state *MigDeleteInstancesState) (migReader, func(), error) {
	switch state.Scope {
	case "zonal":
		client, closer, err := a.zonalClientProvider(ctx, state.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		return &zonalMigReader{client: client, state: state}, closer, nil
	case "regional":
		client, closer, err := a.regionalClientProvider(ctx, state.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		return &regionalMigReader{client: client, state: state}, closer, nil
	default:
		return nil, nil, fmt.Errorf("unsupported MIG scope %q", state.Scope)
	}
}

type zonalMigReader struct {
	client zonalMigApi
	state  *MigDeleteInstancesState
}

func (r *zonalMigReader) operation(ctx context.Context) (*computepb.Operation, error) {
	return r.client.GetZoneOperation(ctx, &computepb.GetZoneOperationRequest{
		Project:   r.state.Operation.Project,
		Zone:      r.state.Operation.Zone,
		Operation: r.state.Operation.Name,
	})
}

func (r *zonalMigReader) managedInstances(ctx context.Context) ([]*computepb.ManagedInstance, error) {
	return r.client.ListManagedInstances(ctx, &computepb.ListManagedInstancesInstanceGroupManagersRequest{
		Project:              r.state.ProjectID,
		Zone:                 r.state.Location,
		InstanceGroupManager: r.state.MigName,
	})
}

type regionalMigReader struct {
	client regionalMigApi
	state  *MigDeleteInstancesState
}

func (r *regionalMigReader) operation(ctx context.Context) (*computepb.Operation, error) {
	return r.client.GetRegionOperation(ctx, &computepb.GetRegionOperationRequest{
		Project:   r.state.Operation.Project,
		Region:    r.state.Operation.Region,
		Operation: r.state.Operation.Name,
	})
}

func (r *regionalMigReader) managedInstances(ctx context.Context) ([]*computepb.ManagedInstance, error) {
	return r.client.ListManagedInstances(ctx, &computepb.ListManagedInstancesRegionInstanceGroupManagersRequest{
		Project:              r.state.ProjectID,
		Region:               r.state.Location,
		InstanceGroupManager: r.state.MigName,
	})
}

// finishMigOperation marks the operation as done and returns its error, if GCP reported one; a failure ends the step.
func finishMigOperation(state *MigDeleteInstancesState, op *computepb.Operation) error {
	state.Operation.Done = true
	if err := utils.ComputeOperationError(op); err != nil {
		state.Finished = true
		return extension_kit.ToError(fmt.Sprintf("Recreation of instances in MIG \"%s/%s\" failed in GCP (operation \"%s\")", state.Location, state.MigName, state.Operation.Name), err)
	}
	return nil
}

func migTarget(state *MigDeleteInstancesState) string {
	return fmt.Sprintf("MIG %s/%s/%s, operation %s", state.ProjectID, state.Location, state.MigName, state.Operation.Name)
}

// stillRecreating names the instances still being recreated for a message, if they are known.
func stillRecreating(pending []utils.RecreatingInstance) string {
	if len(pending) == 0 {
		return ""
	}
	return "; still being recreated: " + utils.DescribeRecreatingInstances(pending)
}

func migOutcomeMessage(state *MigDeleteInstancesState) string {
	return fmt.Sprintf("MIG \"%s/%s\" recreated %d instance(s).", state.Location, state.MigName, len(state.Instances))
}

func migMessages(level action_kit_api.MessageLevel, message string) *action_kit_api.Messages {
	return extutil.Ptr(action_kit_api.Messages{{Level: extutil.Ptr(level), Message: message}})
}

func mustHave(attrs map[string][]string, key string) string {
	v, ok := attrs[key]
	if !ok || len(v) == 0 {
		return ""
	}
	return v[0]
}

/*
 * Copyright 2023 steadybit GmbH. All rights reserved.
 */

package extvm

import (
	"context"
	"fmt"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2"
	"github.com/rs/zerolog/log"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/action-kit/go/action_kit_sdk"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extbuild"
)

type virtualMachineStateAction struct {
	clientProvider func(ctx context.Context, projectID string) (virtualMachineStateChangeApi, func(), error)
}

var _ action_kit_sdk.Action[VirtualMachineStateChangeState] = (*virtualMachineStateAction)(nil)
var _ action_kit_sdk.ActionWithStatus[VirtualMachineStateChangeState] = (*virtualMachineStateAction)(nil)
var _ action_kit_sdk.ActionWithStop[VirtualMachineStateChangeState] = (*virtualMachineStateAction)(nil)

type VirtualMachineStateChangeState struct {
	ProjectId string
	VmName    string
	Zone      string
	Action    string
	// Operation is the zonal operation GCP started for the state change; the step ends once it is done.
	Operation utils.ComputeOperation
	// ReadFailures counts the failed lookups of the operation in a row, see utils.ToleratedReadFailure.
	ReadFailures int
}

type virtualMachineStateChangeApi interface {
	Delete(ctx context.Context, req *computepb.DeleteInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	Stop(ctx context.Context, req *computepb.StopInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	Reset(ctx context.Context, req *computepb.ResetInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	Suspend(ctx context.Context, req *computepb.SuspendInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	Start(ctx context.Context, req *computepb.StartInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, opts ...gax.CallOption) (*computepb.Operation, error)
}

// vmStateChange describes one value of the "action" parameter: how to request it and how to name it in messages.
type vmStateChange struct {
	label   string // e.g. "Reset", as in "Reset of instance ... requested"
	outcome string // e.g. "reset", as in "Instance ... reset."
	request func(ctx context.Context, client virtualMachineStateChangeApi, state *VirtualMachineStateChangeState) (*computepb.Operation, error)
}

var vmStateChanges = map[string]vmStateChange{
	"reset": {"Reset", "reset", func(ctx context.Context, client virtualMachineStateChangeApi, state *VirtualMachineStateChangeState) (*computepb.Operation, error) {
		return client.Reset(ctx, &computepb.ResetInstanceRequest{Zone: state.Zone, Project: state.ProjectId, Instance: state.VmName})
	}},
	"stop": {"Stop", "stopped", func(ctx context.Context, client virtualMachineStateChangeApi, state *VirtualMachineStateChangeState) (*computepb.Operation, error) {
		return client.Stop(ctx, &computepb.StopInstanceRequest{Zone: state.Zone, Project: state.ProjectId, Instance: state.VmName})
	}},
	"delete": {"Deletion", "deleted", func(ctx context.Context, client virtualMachineStateChangeApi, state *VirtualMachineStateChangeState) (*computepb.Operation, error) {
		return client.Delete(ctx, &computepb.DeleteInstanceRequest{Zone: state.Zone, Project: state.ProjectId, Instance: state.VmName})
	}},
	"suspend": {"Suspension", "suspended", func(ctx context.Context, client virtualMachineStateChangeApi, state *VirtualMachineStateChangeState) (*computepb.Operation, error) {
		return client.Suspend(ctx, &computepb.SuspendInstanceRequest{Zone: state.Zone, Project: state.ProjectId, Instance: state.VmName})
	}},
	"start": {"Start", "started", func(ctx context.Context, client virtualMachineStateChangeApi, state *VirtualMachineStateChangeState) (*computepb.Operation, error) {
		return client.Start(ctx, &computepb.StartInstanceRequest{Zone: state.Zone, Project: state.ProjectId, Instance: state.VmName})
	}},
}

func NewVirtualMachineStateAction() action_kit_sdk.ActionWithStop[VirtualMachineStateChangeState] {
	return &virtualMachineStateAction{defaultClientProvider}
}

func (e *virtualMachineStateAction) NewEmptyState() VirtualMachineStateChangeState {
	return VirtualMachineStateChangeState{}
}

func (e *virtualMachineStateAction) Describe() action_kit_api.ActionDescription {
	return action_kit_api.ActionDescription{
		Id:          VirtualMachineStateActionId,
		Label:       "Change virtual machine state",
		Description: "Reset, stop, suspend, delete or start Google Cloud virtual machines.",
		Version:     extbuild.GetSemverVersionStringOrUnknown(),
		Icon:        new(targetIcon),
		TargetSelection: new(action_kit_api.TargetSelection{
			TargetType: TargetIDVM,
			SelectionTemplates: new([]action_kit_api.TargetSelectionTemplate{
				{
					Label:       "VM name",
					Description: new("Find gcp virtual machine by name"),
					Query:       "gcp-vm.name=\"\"",
				},
				{
					Label:       "Cluster name",
					Description: new("Find gcp virtual machine by cluster name"),
					Query:       "gcp-kubernetes-engine.cluster.name=\"\"",
				},
			}),
		}),
		Technology:  new("GCP"),
		Category:    new("Compute Engine"),
		TimeControl: action_kit_api.TimeControlInternal,
		Kind:        action_kit_api.Attack,
		Parameters: []action_kit_api.ActionParameter{
			{
				Name:        "action",
				Label:       "Action",
				Description: new("The kind of state change operation to execute for the GCP virtual machines."),
				Required:    new(true),
				Type:        action_kit_api.ActionParameterTypeString,
				Options: new([]action_kit_api.ParameterOption{
					action_kit_api.ExplicitParameterOption{
						Label: "Reset",
						Value: "reset",
					},
					action_kit_api.ExplicitParameterOption{
						Label: "Stop",
						Value: "stop",
					},
					action_kit_api.ExplicitParameterOption{
						Label: "Delete",
						Value: "delete",
					},
					action_kit_api.ExplicitParameterOption{
						Label: "Suspend",
						Value: "suspend",
					},
					action_kit_api.ExplicitParameterOption{
						Label: "Start",
						Value: "start",
					},
				}),
			},
		},
		Status: new(action_kit_api.MutatingEndpointReferenceWithCallInterval{CallInterval: new("5s")}),
		Stop:   new(action_kit_api.MutatingEndpointReference{}),
	}
}

func (e *virtualMachineStateAction) Prepare(_ context.Context, state *VirtualMachineStateChangeState, request action_kit_api.PrepareActionRequestBody) (*action_kit_api.PrepareResult, error) {
	vmName := request.Target.Attributes["gcp-vm.name"]
	if len(vmName) == 0 {
		return nil, extension_kit.ToError("Target is missing the \"gcp-vm.name\" attribute", nil)
	}

	zone := request.Target.Attributes["gcp.zone"]
	if len(zone) == 0 {
		return nil, extension_kit.ToError("Target is missing the \"gcp.zone\" attribute", nil)
	}

	projectId := request.Target.Attributes["gcp.project.id"]
	if len(projectId) == 0 {
		return nil, extension_kit.ToError("Target is missing the \"gcp.project.id\" attribute", nil)
	}

	action := request.Config["action"]
	if action == nil {
		return nil, extension_kit.ToError("Missing attack action parameter", nil)
	}

	state.Zone = zone[0]
	state.VmName = vmName[0]
	state.ProjectId = projectId[0]
	state.Action = action.(string)
	return nil, nil
}

func (e *virtualMachineStateAction) Start(ctx context.Context, state *VirtualMachineStateChangeState) (*action_kit_api.StartResult, error) {
	change, ok := vmStateChanges[state.Action]
	if !ok {
		return nil, extension_kit.ToError(fmt.Sprintf("Unknown state change attack \"%s\"", state.Action), nil)
	}

	client, closer, err := e.clientProvider(ctx, state.ProjectId)
	if err != nil {
		return nil, extension_kit.ToError("Failed to initialize gcp client", err)
	}
	defer closer()

	started := time.Now()
	op, err := change.request(ctx, client, state)
	if err != nil {
		// The agent may already have given up on this request: the call is then cancelled
		// by its deadline, and this line is the only record of how long GCP took and why.
		log.Error().Err(err).
			Str("action", state.Action).
			Str("vm", state.VmName).
			Str("zone", state.Zone).
			Str("project", state.ProjectId).
			Dur("duration", time.Since(started)).
			Msg("Failed to change the state of the virtual machine.")
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to execute state change attack \"%s\" on VM \"%s\"", state.Action, state.VmName), err)
	}

	state.Operation = utils.ComputeOperation{Name: op.GetName(), Project: state.ProjectId, Zone: state.Zone}
	if utils.ComputeOperationDone(op) {
		if err := finishVmOperation(state, change, op); err != nil {
			return nil, err
		}
		return &action_kit_api.StartResult{Messages: vmMessages(action_kit_api.Info, vmOutcomeMessage(state, change))}, nil
	}
	return &action_kit_api.StartResult{Messages: vmMessages(action_kit_api.Info,
		fmt.Sprintf("%s of instance \"%s\" requested; waiting for GCP to complete it.", change.label, state.VmName))}, nil
}

// Status looks the operation up once per call and ends the step when GCP has finished it.
func (e *virtualMachineStateAction) Status(ctx context.Context, state *VirtualMachineStateChangeState) (*action_kit_api.StatusResult, error) {
	if state.Operation.Done {
		return &action_kit_api.StatusResult{Completed: true}, nil
	}
	change, op, err := e.lookUpOperation(ctx, state)
	if err != nil {
		if err := utils.ToleratedReadFailure(&state.ReadFailures, err, vmTarget(state)); err != nil {
			return nil, err
		}
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	state.ReadFailures = 0
	if !utils.ComputeOperationDone(op) {
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	if err := finishVmOperation(state, change, op); err != nil {
		return nil, err
	}
	return &action_kit_api.StatusResult{Completed: true, Messages: vmMessages(action_kit_api.Info, vmOutcomeMessage(state, change))}, nil
}

// Stop doesn't undo the state change: a stopped instance stays stopped, a deleted one stays deleted. It only
// reports what became of an operation that was still running when the step was stopped.
func (e *virtualMachineStateAction) Stop(ctx context.Context, state *VirtualMachineStateChangeState) (*action_kit_api.StopResult, error) {
	if state.Operation.Done || state.Operation.Name == "" {
		return nil, nil
	}
	change, op, err := e.lookUpOperation(ctx, state)
	if err != nil {
		if err := utils.ToleratedReadFailure(&state.ReadFailures, err, vmTarget(state)); err != nil {
			return nil, err
		}
		// Treated as still running.
		op = nil
	}
	if !utils.ComputeOperationDone(op) {
		return &action_kit_api.StopResult{Messages: vmMessages(action_kit_api.Warn,
			fmt.Sprintf("%s of instance \"%s\" is still running in GCP (operation \"%s\"). It can't be cancelled and continues after the step.", change.label, state.VmName, state.Operation.Name))}, nil
	}
	if err := finishVmOperation(state, change, op); err != nil {
		return nil, err
	}
	return &action_kit_api.StopResult{Messages: vmMessages(action_kit_api.Info, vmOutcomeMessage(state, change))}, nil
}

func (e *virtualMachineStateAction) lookUpOperation(ctx context.Context, state *VirtualMachineStateChangeState) (vmStateChange, *computepb.Operation, error) {
	change, ok := vmStateChanges[state.Action]
	if !ok {
		return vmStateChange{}, nil, extension_kit.ToError(fmt.Sprintf("Unknown state change attack \"%s\"", state.Action), nil)
	}
	client, closer, err := e.clientProvider(ctx, state.ProjectId)
	if err != nil {
		return change, nil, extension_kit.ToError("Failed to initialize gcp client", err)
	}
	defer closer()
	op, err := client.GetZoneOperation(ctx, &computepb.GetZoneOperationRequest{
		Project:   state.Operation.Project,
		Zone:      state.Operation.Zone,
		Operation: state.Operation.Name,
	})
	if err != nil {
		return change, nil, extension_kit.ToError(fmt.Sprintf("Failed to check operation \"%s\" of instance \"%s\"", state.Operation.Name, state.VmName), err)
	}
	return change, op, nil
}

// finishVmOperation marks the finished operation as reported and returns its error, if GCP reported one.
func finishVmOperation(state *VirtualMachineStateChangeState, change vmStateChange, op *computepb.Operation) error {
	state.Operation.Done = true
	if err := utils.ComputeOperationError(op); err != nil {
		return extension_kit.ToError(fmt.Sprintf("%s of instance \"%s\" failed in GCP (operation \"%s\")", change.label, state.VmName, state.Operation.Name), err)
	}
	return nil
}

func vmTarget(state *VirtualMachineStateChangeState) string {
	return fmt.Sprintf("instance %s/%s/%s, operation %s", state.ProjectId, state.Zone, state.VmName, state.Operation.Name)
}

func vmOutcomeMessage(state *VirtualMachineStateChangeState, change vmStateChange) string {
	return fmt.Sprintf("Instance \"%s\" %s.", state.VmName, change.outcome)
}

func vmMessages(level action_kit_api.MessageLevel, message string) *action_kit_api.Messages {
	return new(action_kit_api.Messages{{Level: new(level), Message: message}})
}

// instancesClient adapts the Compute Engine clients to virtualMachineStateChangeApi.
type instancesClient struct {
	instances  *compute.InstancesClient
	operations *compute.ZoneOperationsClient
}

func (c *instancesClient) Delete(ctx context.Context, req *computepb.DeleteInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return utils.OperationProto(c.instances.Delete(ctx, req, opts...))
}

func (c *instancesClient) Stop(ctx context.Context, req *computepb.StopInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return utils.OperationProto(c.instances.Stop(ctx, req, opts...))
}

func (c *instancesClient) Reset(ctx context.Context, req *computepb.ResetInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return utils.OperationProto(c.instances.Reset(ctx, req, opts...))
}

func (c *instancesClient) Suspend(ctx context.Context, req *computepb.SuspendInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return utils.OperationProto(c.instances.Suspend(ctx, req, opts...))
}

func (c *instancesClient) Start(ctx context.Context, req *computepb.StartInstanceRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return utils.OperationProto(c.instances.Start(ctx, req, opts...))
}

func (c *instancesClient) GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return c.operations.Get(ctx, req, opts...)
}

func defaultClientProvider(ctx context.Context, projectID string) (virtualMachineStateChangeApi, func(), error) {
	access, err := utils.GetGcpAccess(projectID)
	if err != nil {
		return nil, nil, err
	}
	instances, err := newInstancesClientForAccess(ctx, access)
	if err != nil {
		return nil, nil, err
	}
	operations, err := compute.NewZoneOperationsRESTClient(ctx, access.ClientOptions...)
	if err != nil {
		_ = instances.Close()
		return nil, nil, err
	}
	return &instancesClient{instances: instances, operations: operations}, func() {
		_ = instances.Close()
		_ = operations.Close()
	}, nil
}

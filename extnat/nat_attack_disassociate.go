/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extnat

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
	"github.com/steadybit/extension-kit/extutil"
	"google.golang.org/protobuf/proto"
)

// CloudNatDisassociateState captures the entire original NAT proto so the
// attack can restore it byte-identically on stop. We serialise via proto.Marshal
// (base64 in JSON) rather than snapshotting individual fields because a
// LIST_OF_SUBNETWORKS NAT can't survive an empty subnetworks list — the only
// way to disassociate a NAT from all its subnetworks in GCP is to remove the
// NAT entry from the router entirely, then re-add it.
type CloudNatDisassociateState struct {
	ProjectID   string
	Region      string
	RouterName  string
	NatName     string
	NatSnapshot []byte // proto.Marshal of the original computepb.RouterNat
	// SourceMode is the NAT's sourceSubnetworkIpRangesToNat mode, captured for
	// human-readable Prepare/Start/Stop messages. Set to the literal string
	// GCP returned (e.g. LIST_OF_SUBNETWORKS, ALL_SUBNETWORKS_ALL_IP_RANGES).
	SourceMode string
	// SubnetCount is only meaningful when SourceMode is LIST_OF_SUBNETWORKS —
	// the other modes NAT every subnet in the region without populating an
	// explicit list, so this field stays 0 there.
	SubnetCount int
	// RemovalOperation is the regional operation GCP started on Start to remove the NAT. Its Done flag is set
	// once the removal was reported, so it is reported only once.
	RemovalOperation utils.ComputeOperation
	// ReadFailures counts the failed lookups of the removal operation in a row, see utils.ToleratedReadFailure.
	ReadFailures int
}

// routersApi is the part of the Compute Engine API the Cloud NAT attack uses.
type routersApi interface {
	Get(ctx context.Context, req *computepb.GetRouterRequest, opts ...gax.CallOption) (*computepb.Router, error)
	Patch(ctx context.Context, req *computepb.PatchRouterRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	GetRegionOperation(ctx context.Context, req *computepb.GetRegionOperationRequest, opts ...gax.CallOption) (*computepb.Operation, error)
}

// routersClient adapts the Compute Engine clients to routersApi.
type routersClient struct {
	*compute.RoutersClient
	operations *compute.RegionOperationsClient
}

func (c *routersClient) Patch(ctx context.Context, req *computepb.PatchRouterRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return utils.OperationProto(c.RoutersClient.Patch(ctx, req, opts...))
}

func (c *routersClient) GetRegionOperation(ctx context.Context, req *computepb.GetRegionOperationRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return c.operations.Get(ctx, req, opts...)
}

type routersClientProvider func(ctx context.Context, projectID string) (routersApi, func(), error)

const (
	// defaultRestoreWait bounds how long Stop waits for GCP to restore the NAT: the agent gives up on a request
	// after 30 seconds.
	defaultRestoreWait  = 20 * time.Second
	defaultPollInterval = 2 * time.Second
)

type cloudNatDisassociateAttack struct {
	clientProvider routersClientProvider
	restoreWait    time.Duration
	pollInterval   time.Duration
}

var _ action_kit_sdk.Action[CloudNatDisassociateState] = (*cloudNatDisassociateAttack)(nil)
var _ action_kit_sdk.ActionWithStatus[CloudNatDisassociateState] = (*cloudNatDisassociateAttack)(nil)
var _ action_kit_sdk.ActionWithStop[CloudNatDisassociateState] = (*cloudNatDisassociateAttack)(nil)

func NewCloudNatDisassociateAction() action_kit_sdk.ActionWithStop[CloudNatDisassociateState] {
	return &cloudNatDisassociateAttack{
		clientProvider: func(ctx context.Context, projectID string) (routersApi, func(), error) {
			access, err := utils.GetGcpAccess(projectID)
			if err != nil {
				return nil, nil, err
			}
			c, err := compute.NewRoutersRESTClient(ctx, access.ClientOptions...)
			if err != nil {
				return nil, nil, err
			}
			ops, err := compute.NewRegionOperationsRESTClient(ctx, access.ClientOptions...)
			if err != nil {
				_ = c.Close()
				return nil, nil, err
			}
			return &routersClient{RoutersClient: c, operations: ops}, func() {
				_ = c.Close()
				_ = ops.Close()
			}, nil
		},
		restoreWait:  defaultRestoreWait,
		pollInterval: defaultPollInterval,
	}
}

func (a *cloudNatDisassociateAttack) NewEmptyState() CloudNatDisassociateState {
	return CloudNatDisassociateState{}
}

func (a *cloudNatDisassociateAttack) Describe() action_kit_api.ActionDescription {
	return action_kit_api.ActionDescription{
		Id:          CloudNatDisassociateActionId,
		Label:       "Suspend Cloud NAT",
		Description: "Removes the Cloud NAT so VMs in its subnetworks lose internet egress. Restored on stop.",
		Version:     extbuild.GetSemverVersionStringOrUnknown(),
		Icon:        extutil.Ptr(targetIcon),
		TargetSelection: extutil.Ptr(action_kit_api.TargetSelection{
			TargetType: TargetIDCloudNat,
			SelectionTemplates: extutil.Ptr([]action_kit_api.TargetSelectionTemplate{
				{
					Label:       "Router and NAT name",
					Description: extutil.Ptr("Find Cloud NAT by router name and NAT name"),
					Query:       "gcp.cloud-nat.router=\"\" and gcp.cloud-nat.name=\"\"",
				},
			}),
		}),
		Technology:  extutil.Ptr("GCP"),
		Category:    extutil.Ptr("Cloud NAT"),
		TimeControl: action_kit_api.TimeControlExternal,
		Kind:        action_kit_api.Attack,
		Parameters: []action_kit_api.ActionParameter{
			{
				Name:         "duration",
				Label:        "Duration",
				Description:  extutil.Ptr("How long the Cloud NAT stays removed. Restored on stop."),
				Type:         action_kit_api.ActionParameterTypeDuration,
				DefaultValue: extutil.Ptr("60s"),
				Order:        extutil.Ptr(1),
				Required:     extutil.Ptr(true),
			},
		},
		Status: extutil.Ptr(action_kit_api.MutatingEndpointReferenceWithCallInterval{CallInterval: extutil.Ptr("5s")}),
		Stop:   extutil.Ptr(action_kit_api.MutatingEndpointReference{}),
	}
}

func (a *cloudNatDisassociateAttack) Prepare(ctx context.Context, state *CloudNatDisassociateState, request action_kit_api.PrepareActionRequestBody) (*action_kit_api.PrepareResult, error) {
	if err := populatePrepareTarget(state, request); err != nil {
		return nil, err
	}
	router, err := fetchRouter(ctx, a.clientProvider, state)
	if err != nil {
		return nil, err
	}
	nat := findNat(router, state.NatName)
	if nat == nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Cloud NAT %s/%s not found on router — cannot disassociate", state.RouterName, state.NatName), nil)
	}
	blob, err := proto.Marshal(nat)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to snapshot Cloud NAT %s/%s config", state.RouterName, state.NatName), err)
	}
	state.NatSnapshot = blob
	state.SourceMode = nat.GetSourceSubnetworkIpRangesToNat()
	state.SubnetCount = len(nat.GetSubnetworks())
	return &action_kit_api.PrepareResult{
		Messages: extutil.Ptr([]action_kit_api.Message{{
			Level:   extutil.Ptr(action_kit_api.Info),
			Message: fmt.Sprintf("Will remove Cloud NAT %s/%s (%s)", state.RouterName, state.NatName, natCoverageDescription(state.SourceMode, state.SubnetCount)),
		}}),
	}, nil
}

// natCoverageDescription renders a human-readable summary of what the NAT
// covers. For LIST_OF_SUBNETWORKS mode we can say "N subnetwork(s)"; the
// ALL_SUBNETWORKS_* modes don't populate an explicit list, so the subnet
// count alone would misleadingly read as zero.
func natCoverageDescription(sourceMode string, subnetCount int) string {
	switch sourceMode {
	case "LIST_OF_SUBNETWORKS":
		return fmt.Sprintf("attached to %d subnetwork(s)", subnetCount)
	case "ALL_SUBNETWORKS_ALL_IP_RANGES":
		return "NATs every subnetwork in the region"
	case "ALL_SUBNETWORKS_ALL_PRIMARY_IP_RANGES":
		return "NATs the primary IP range of every subnetwork in the region"
	default:
		return fmt.Sprintf("mode=%s", sourceMode)
	}
}

func populatePrepareTarget(state *CloudNatDisassociateState, request action_kit_api.PrepareActionRequestBody) error {
	state.ProjectID = mustHave(request.Target.Attributes, "gcp.project.id")
	state.Region = mustHave(request.Target.Attributes, "gcp.cloud-nat.region")
	state.RouterName = mustHave(request.Target.Attributes, "gcp.cloud-nat.router")
	state.NatName = mustHave(request.Target.Attributes, "gcp.cloud-nat.name")
	if state.ProjectID == "" || state.Region == "" || state.RouterName == "" || state.NatName == "" {
		return extension_kit.ToError("Target is missing one of: gcp.project.id, gcp.cloud-nat.region, gcp.cloud-nat.router, gcp.cloud-nat.name", nil)
	}
	return nil
}

func fetchRouter(ctx context.Context, provider routersClientProvider, state *CloudNatDisassociateState) (*computepb.Router, error) {
	client, closer, err := provider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to create Routers client for project %s", state.ProjectID), err)
	}
	defer closer()
	router, err := client.Get(ctx, &computepb.GetRouterRequest{Project: state.ProjectID, Region: state.Region, Router: state.RouterName})
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to get router %s/%s", state.Region, state.RouterName), err)
	}
	return router, nil
}

// findNat returns the NAT with the given name from the router, or nil if
// absent. Cloud NAT config lives as a repeated field on the router, so we
// scan by name.
func findNat(router *computepb.Router, natName string) *computepb.RouterNat {
	for _, nat := range router.GetNats() {
		if nat.GetName() == natName {
			return nat
		}
	}
	return nil
}

func (a *cloudNatDisassociateAttack) Start(ctx context.Context, state *CloudNatDisassociateState) (*action_kit_api.StartResult, error) {
	client, closer, err := a.clientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to remove Cloud NAT %s/%s", state.RouterName, state.NatName), err)
	}
	defer closer()
	op, err := removeNat(ctx, client, state)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to remove Cloud NAT %s/%s", state.RouterName, state.NatName), err)
	}
	if op == nil {
		// Already removed by a prior Start invocation.
		state.RemovalOperation = utils.ComputeOperation{Done: true}
		return &action_kit_api.StartResult{Messages: natMessages(action_kit_api.Info, natRemovedMessage(state))}, nil
	}
	state.RemovalOperation = utils.ComputeOperation{Name: op.GetName(), Project: state.ProjectID, Region: state.Region}
	if utils.ComputeOperationDone(op) {
		if err := finishNatRemoval(state, op); err != nil {
			return nil, err
		}
		return &action_kit_api.StartResult{Messages: natMessages(action_kit_api.Info, natRemovedMessage(state))}, nil
	}
	return &action_kit_api.StartResult{Messages: natMessages(action_kit_api.Info,
		fmt.Sprintf("Removal of Cloud NAT \"%s/%s\" (%s) requested; the fault is active once GCP has completed it.", state.RouterName, state.NatName, natCoverageDescription(state.SourceMode, state.SubnetCount)))}, nil
}

// Status follows the removal operation until GCP has finished it and reports the removal once. The step itself
// ends with its duration.
func (a *cloudNatDisassociateAttack) Status(ctx context.Context, state *CloudNatDisassociateState) (*action_kit_api.StatusResult, error) {
	if state.RemovalOperation.Done || state.RemovalOperation.Name == "" {
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	client, closer, err := a.clientProvider(ctx, state.ProjectID)
	if err != nil {
		return a.toleratedStatusFailure(state, extension_kit.ToError(fmt.Sprintf("Failed to create Routers client for project %s", state.ProjectID), err))
	}
	defer closer()
	op, err := client.GetRegionOperation(ctx, &computepb.GetRegionOperationRequest{
		Project:   state.RemovalOperation.Project,
		Region:    state.RemovalOperation.Region,
		Operation: state.RemovalOperation.Name,
	})
	if err != nil {
		return a.toleratedStatusFailure(state, extension_kit.ToError(fmt.Sprintf("Failed to check operation \"%s\" of Cloud NAT \"%s/%s\"", state.RemovalOperation.Name, state.RouterName, state.NatName), err))
	}
	state.ReadFailures = 0
	if !utils.ComputeOperationDone(op) {
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	if err := finishNatRemoval(state, op); err != nil {
		return nil, err
	}
	return &action_kit_api.StatusResult{Completed: false, Messages: natMessages(action_kit_api.Info, natRemovedMessage(state))}, nil
}

func (a *cloudNatDisassociateAttack) toleratedStatusFailure(state *CloudNatDisassociateState, err error) (*action_kit_api.StatusResult, error) {
	target := fmt.Sprintf("Cloud NAT %s/%s/%s/%s, operation %s", state.ProjectID, state.Region, state.RouterName, state.NatName, state.RemovalOperation.Name)
	if err := utils.ToleratedReadFailure(&state.ReadFailures, err, target); err != nil {
		return nil, err
	}
	return &action_kit_api.StatusResult{Completed: false}, nil
}

// Stop restores the NAT and waits for GCP to complete the restore, but not longer than restoreWait after sending the
// request, so the call stays within the agent's timeout. A restore that isn't done by then is reported as error, so
// the agent retries the stop; restoring is idempotent.
func (a *cloudNatDisassociateAttack) Stop(ctx context.Context, state *CloudNatDisassociateState) (*action_kit_api.StopResult, error) {
	failed := func(err error) (*action_kit_api.StopResult, error) {
		log.Error().Err(err).Msgf("Failed to restore Cloud NAT %s/%s", state.RouterName, state.NatName)
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to restore Cloud NAT %s/%s", state.RouterName, state.NatName), err)
	}
	client, closer, err := a.clientProvider(ctx, state.ProjectID)
	if err != nil {
		return failed(err)
	}
	defer closer()
	op, err := restoreNat(ctx, client, state)
	if err != nil {
		return failed(err)
	}
	if op != nil {
		op, err = a.waitForRestore(ctx, client, state, op)
		if err != nil {
			return failed(err)
		}
		if !utils.ComputeOperationDone(op) {
			log.Warn().Str("operation", op.GetName()).Msgf("Restore of Cloud NAT %s/%s is still running in GCP", state.RouterName, state.NatName)
			return nil, extension_kit.ToError(fmt.Sprintf("Restore of Cloud NAT \"%s/%s\" is still running in GCP", state.RouterName, state.NatName),
				fmt.Errorf("operation %q isn't done after waiting %s", op.GetName(), a.restoreWaitOrDefault()))
		}
	}
	return &action_kit_api.StopResult{Messages: natMessages(action_kit_api.Info,
		fmt.Sprintf("Cloud NAT \"%s/%s\" restored (%s).", state.RouterName, state.NatName, natCoverageDescription(state.SourceMode, state.SubnetCount)))}, nil
}

// waitForRestore follows the restore operation until GCP has finished it or restoreWait has passed, and returns the
// operation as last seen; one that isn't done yet is still running in GCP. A failed lookup is retried until then.
func (a *cloudNatDisassociateAttack) waitForRestore(ctx context.Context, client routersApi, state *CloudNatDisassociateState, op *computepb.Operation) (*computepb.Operation, error) {
	waitCtx, cancel := context.WithTimeout(ctx, a.restoreWaitOrDefault())
	defer cancel()
	for !utils.ComputeOperationDone(op) {
		select {
		case <-waitCtx.Done():
			return op, nil
		case <-time.After(a.pollIntervalOrDefault()):
		}
		next, err := client.GetRegionOperation(waitCtx, &computepb.GetRegionOperationRequest{
			Project:   state.ProjectID,
			Region:    state.Region,
			Operation: op.GetName(),
		})
		if err != nil {
			if waitCtx.Err() == nil {
				log.Warn().Err(err).Str("operation", op.GetName()).Msgf("Failed to check the restore of Cloud NAT %s/%s; checking again.", state.RouterName, state.NatName)
			}
			continue
		}
		op = next
	}
	if err := utils.ComputeOperationError(op); err != nil {
		return nil, fmt.Errorf("patch router %s in project %s, region %s (operation %q): %w", state.RouterName, state.ProjectID, state.Region, op.GetName(), err)
	}
	return op, nil
}

// finishNatRemoval marks the finished removal as reported and returns its error, if GCP reported one.
func finishNatRemoval(state *CloudNatDisassociateState, op *computepb.Operation) error {
	state.RemovalOperation.Done = true
	if err := utils.ComputeOperationError(op); err != nil {
		return extension_kit.ToError(fmt.Sprintf("Removal of Cloud NAT \"%s/%s\" failed in GCP (operation \"%s\")", state.RouterName, state.NatName, state.RemovalOperation.Name), err)
	}
	return nil
}

func natRemovedMessage(state *CloudNatDisassociateState) string {
	return fmt.Sprintf("Cloud NAT \"%s/%s\" removed (%s); VMs in its subnetworks have no NAT egress until the NAT is restored.", state.RouterName, state.NatName, natCoverageDescription(state.SourceMode, state.SubnetCount))
}

func natMessages(level action_kit_api.MessageLevel, message string) *action_kit_api.Messages {
	return extutil.Ptr(action_kit_api.Messages{{Level: extutil.Ptr(level), Message: message}})
}

func (a *cloudNatDisassociateAttack) restoreWaitOrDefault() time.Duration {
	if a.restoreWait > 0 {
		return a.restoreWait
	}
	return defaultRestoreWait
}

func (a *cloudNatDisassociateAttack) pollIntervalOrDefault() time.Duration {
	if a.pollInterval > 0 {
		return a.pollInterval
	}
	return defaultPollInterval
}

// removeNat fetches the router, drops the target NAT from its Nats[] list,
// and PATCHes. Other NATs sharing the router stay untouched. Re-fetch on
// every call to survive concurrent edits to sibling NATs.
//
// Idempotent: if the NAT is already gone (Start retried after a successful
// removal), we return nil rather than erroring — the desired end state
// (NAT absent) is already achieved. Mirrors restoreNat's replace-or-append
// symmetry.
func removeNat(ctx context.Context, client routersApi, state *CloudNatDisassociateState) (*computepb.Operation, error) {
	router, err := client.Get(ctx, &computepb.GetRouterRequest{Project: state.ProjectID, Region: state.Region, Router: state.RouterName})
	if err != nil {
		return nil, fmt.Errorf("get router: %w", err)
	}
	kept := make([]*computepb.RouterNat, 0, len(router.GetNats()))
	found := false
	for _, nat := range router.GetNats() {
		if nat.GetName() == state.NatName {
			found = true
			continue
		}
		kept = append(kept, nat)
	}
	if !found {
		// Already removed by a prior Start invocation — nothing to do.
		log.Info().Msgf("Cloud NAT %s/%s already absent — treating remove as no-op success", state.RouterName, state.NatName)
		return nil, nil
	}
	router.Nats = kept
	return client.Patch(ctx, &computepb.PatchRouterRequest{
		Project:        state.ProjectID,
		Region:         state.Region,
		Router:         state.RouterName,
		RouterResource: router,
	})
}

// restoreNat fetches the router and re-appends the snapshotted NAT. If a NAT
// with the same name already exists (e.g. Stop retried after a partial
// success), replace it with the snapshot rather than duplicating; if it equals
// the snapshot already, there is nothing to patch and it returns no operation.
// A patch GCP rejects, e.g. because an earlier patch is still pending, is
// returned as error, so the agent retries the stop.
func restoreNat(ctx context.Context, client routersApi, state *CloudNatDisassociateState) (*computepb.Operation, error) {
	if len(state.NatSnapshot) == 0 {
		return nil, fmt.Errorf("no NAT snapshot to restore")
	}
	original := &computepb.RouterNat{}
	if err := proto.Unmarshal(state.NatSnapshot, original); err != nil {
		return nil, fmt.Errorf("unmarshal NAT snapshot: %w", err)
	}
	router, err := client.Get(ctx, &computepb.GetRouterRequest{Project: state.ProjectID, Region: state.Region, Router: state.RouterName})
	if err != nil {
		return nil, fmt.Errorf("get router: %w", err)
	}
	replaced := false
	for i, nat := range router.GetNats() {
		if nat.GetName() == state.NatName {
			if proto.Equal(nat, original) {
				return nil, nil
			}
			router.Nats[i] = original
			replaced = true
			break
		}
	}
	if !replaced {
		router.Nats = append(router.Nats, original)
	}
	op, err := client.Patch(ctx, &computepb.PatchRouterRequest{
		Project:        state.ProjectID,
		Region:         state.Region,
		Router:         state.RouterName,
		RouterResource: router,
	})
	if err != nil {
		return nil, fmt.Errorf("patch router: %w", err)
	}
	return op, nil
}

func mustHave(attrs map[string][]string, key string) string {
	v, ok := attrs[key]
	if !ok || len(v) == 0 {
		return ""
	}
	return v[0]
}

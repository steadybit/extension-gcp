/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extgke

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	container "cloud.google.com/go/container/apiv1"
	"cloud.google.com/go/container/apiv1/containerpb"
	"github.com/googleapis/gax-go/v2"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/action-kit/go/action_kit_sdk"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extbuild"
	"github.com/steadybit/extension-kit/extutil"
	"google.golang.org/api/iterator"
)

// NodePoolTerminateInstancesState captures enough state to execute the recreate-instances attack.
// This attack calls the MIG's RecreateInstances API — VMs are deleted and replaced from the current
// instance template without changing the node pool's targetSize. Pods on the recreated nodes are
// evicted and rescheduled. Not reversible: the original VMs (and their runtime state) are gone; the MIG behind the node
// pool creates new replacements driven by its scaling/heal policies (mirrors the EKS / AKS pattern).
// Replacement time depends on cluster-autoscaler and surge configuration; on a misconfigured pool the
// pool can remain undersized indefinitely.
type NodePoolTerminateInstancesState struct {
	ProjectID    string
	ClusterName  string
	NodePoolName string
	Location     string // GKE cluster location (region or zone)
	Percentage   int
	// InstancesByMig maps "<zone>/<migName>" → list of full instance URLs selected for deletion.
	InstancesByMig map[string][]string
	// Recreations holds one operation per MIG that GCP started on Start; the step ends once all MIGs are stable.
	Recreations []MigRecreation
	// Finished is set once the outcome of the step was reported: all MIGs are stable again, or an operation failed.
	Finished bool
}

// MigRecreation follows the recreation in one MIG of the node pool: first the RecreateInstances operation, whose
// Done flag is set once GCP has finished it, then the MIG until it is stable again.
type MigRecreation struct {
	Mig       string // "<zone>/<migName>"
	Operation utils.ComputeOperation
	Stable    bool
}

type migInstancesApi interface {
	ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesInstanceGroupManagersRequest, opts ...gax.CallOption) *compute.ManagedInstanceIterator
	RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesInstanceGroupManagerRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, opts ...gax.CallOption) (*computepb.Operation, error)
	Get(ctx context.Context, req *computepb.GetInstanceGroupManagerRequest, opts ...gax.CallOption) (*computepb.InstanceGroupManager, error)
}

// migInstancesClient adapts the Compute Engine clients to migInstancesApi.
type migInstancesClient struct {
	*compute.InstanceGroupManagersClient
	operations *compute.ZoneOperationsClient
}

func (c *migInstancesClient) RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesInstanceGroupManagerRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return utils.OperationProto(c.InstanceGroupManagersClient.RecreateInstances(ctx, req, opts...))
}

func (c *migInstancesClient) GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, opts ...gax.CallOption) (*computepb.Operation, error) {
	return c.operations.Get(ctx, req, opts...)
}

type nodePoolTerminateInstancesAttack struct {
	migClientProvider func(ctx context.Context, projectID string) (migInstancesApi, func(), error)
	rng               func(n int) []int
}

var _ action_kit_sdk.Action[NodePoolTerminateInstancesState] = (*nodePoolTerminateInstancesAttack)(nil)
var _ action_kit_sdk.ActionWithStatus[NodePoolTerminateInstancesState] = (*nodePoolTerminateInstancesAttack)(nil)
var _ action_kit_sdk.ActionWithStop[NodePoolTerminateInstancesState] = (*nodePoolTerminateInstancesAttack)(nil)

func NewNodePoolTerminateInstancesAction() action_kit_sdk.ActionWithStop[NodePoolTerminateInstancesState] {
	return &nodePoolTerminateInstancesAttack{
		migClientProvider: func(ctx context.Context, projectID string) (migInstancesApi, func(), error) {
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
			return &migInstancesClient{InstanceGroupManagersClient: c, operations: ops}, func() {
				_ = c.Close()
				_ = ops.Close()
			}, nil
		},
		rng: rand.Perm,
	}
}

func (a *nodePoolTerminateInstancesAttack) NewEmptyState() NodePoolTerminateInstancesState {
	return NodePoolTerminateInstancesState{}
}

func (a *nodePoolTerminateInstancesAttack) Describe() action_kit_api.ActionDescription {
	return action_kit_api.ActionDescription{
		Id:          NodePoolTerminateInstancesActionId,
		Label:       "Recreate GKE node pool instances",
		Description: "Recreates a percentage of node instances in a GKE node pool via the underlying MIG's RecreateInstances API. The node pool's size is preserved (unlike deleteInstances, which shrinks the MIG). Pods reschedule onto surviving or freshly-recreated nodes. Not reversible.",
		Version:     extbuild.GetSemverVersionStringOrUnknown(),
		Icon:        extutil.Ptr(targetIcon),
		TargetSelection: extutil.Ptr(action_kit_api.TargetSelection{
			TargetType: TargetIDNodePool,
			SelectionTemplates: extutil.Ptr([]action_kit_api.TargetSelectionTemplate{
				{
					Label:       "Cluster and node pool name",
					Description: extutil.Ptr("Find GKE node pool by cluster name and node pool name"),
					Query:       "gcp.gke.cluster.name=\"\" and gcp.gke.nodepool.name=\"\"",
				},
			}),
		}),
		Technology:  extutil.Ptr("GCP"),
		Category:    extutil.Ptr("GKE"),
		TimeControl: action_kit_api.TimeControlInternal,
		Kind:        action_kit_api.Attack,
		Parameters: []action_kit_api.ActionParameter{
			{
				Name:         "percentage",
				Label:        "Percentage of instances to recreate",
				Description:  extutil.Ptr("Percentage (1-100) of node pool's instances to recreate. Defaults to 33%."),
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
				Description:  extutil.Ptr("Required to enable percentages above 50%. Acknowledges that more than half the node pool will be recreated simultaneously."),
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

func (a *nodePoolTerminateInstancesAttack) Prepare(ctx context.Context, state *NodePoolTerminateInstancesState, request action_kit_api.PrepareActionRequestBody) (*action_kit_api.PrepareResult, error) {
	state.ProjectID = mustHave(request.Target.Attributes, "gcp.project.id")
	state.ClusterName = mustHave(request.Target.Attributes, attrClusterName)
	state.NodePoolName = mustHave(request.Target.Attributes, "gcp.gke.nodepool.name")
	state.Location = mustHave(request.Target.Attributes, "gcp.gke.cluster.location")
	if state.ProjectID == "" || state.ClusterName == "" || state.NodePoolName == "" || state.Location == "" {
		return nil, extension_kit.ToError("Target is missing one of: gcp.project.id, gcp.gke.cluster.name, gcp.gke.nodepool.name, gcp.gke.cluster.location", nil)
	}
	pct := extutil.ToInt(request.Config["percentage"])
	if pct < 1 || pct > 100 {
		return nil, extension_kit.ToError("Percentage must be between 1 and 100", nil)
	}
	confirmHigh := extutil.ToBool(request.Config["confirmHighImpact"])
	if pct > 50 && !confirmHigh {
		return nil, extension_kit.ExtensionError{
			Title:  "Percentages above 50% require the \"Allow percentages above 50%\" flag",
			Detail: extutil.Ptr("Half the node pool will be recreated at once."),
		}
	}
	state.Percentage = pct

	// Fetch fresh InstanceGroupUrls for the node pool — they may have changed since discovery.
	access, err := utils.GetGcpAccess(state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to get GCP access for project %s", state.ProjectID), err)
	}
	gke, err := container.NewClusterManagerClient(ctx, access.ClientOptions...)
	if err != nil {
		return nil, extension_kit.ToError("Failed to create GKE client", err)
	}
	defer func() { _ = gke.Close() }()
	np, err := gke.GetNodePool(ctx, &containerpb.GetNodePoolRequest{
		Name: fmt.Sprintf("projects/%s/locations/%s/clusters/%s/nodePools/%s", state.ProjectID, state.Location, state.ClusterName, state.NodePoolName),
	})
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to describe GKE node pool %s/%s", state.ClusterName, state.NodePoolName), err)
	}
	if len(np.InstanceGroupUrls) == 0 {
		return nil, extension_kit.ToError(fmt.Sprintf("GKE node pool %s/%s has no underlying instance groups", state.ClusterName, state.NodePoolName), nil)
	}

	migClient, closer, err := a.migClientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to create MIG client for project %s", state.ProjectID), err)
	}
	defer closer()

	type instanceRef struct {
		migZone string
		migName string
		url     string
	}
	allInstances := make([]instanceRef, 0)
	for _, igURL := range np.InstanceGroupUrls {
		zone, name, ok := parseZonalMIGUrl(igURL)
		if !ok {
			// Regional MIGs aren't supported by GKE for node pools, but skip unknown URL shapes defensively.
			continue
		}
		it := migClient.ListManagedInstances(ctx, &computepb.ListManagedInstancesInstanceGroupManagersRequest{
			Project:              state.ProjectID,
			Zone:                 zone,
			InstanceGroupManager: name,
		})
		for {
			mi, err := it.Next()
			if err == iterator.Done {
				break
			}
			if err != nil {
				return nil, extension_kit.ToError(fmt.Sprintf("Failed to list instances of MIG %s/%s", zone, name), err)
			}
			// Only target currently running instances; skip those already being created/deleted/repaired.
			if mi.GetInstanceStatus() != "RUNNING" {
				continue
			}
			if mi.GetInstance() == "" {
				continue
			}
			allInstances = append(allInstances, instanceRef{migZone: zone, migName: name, url: mi.GetInstance()})
		}
	}
	if len(allInstances) == 0 {
		return nil, extension_kit.ToError(fmt.Sprintf("GKE node pool %s/%s has no RUNNING instances to recreate", state.ClusterName, state.NodePoolName), nil)
	}

	// Sort for determinism, then random-sample N%.
	sort.Slice(allInstances, func(i, j int) bool { return allInstances[i].url < allInstances[j].url })
	// Use math.Floor (not math.Ceil) so the sample never exceeds the requested
	// percentage — math.Ceil silently amplifies the effective impact past the
	// 50 % gate on small node pools.
	sampleSize := int(math.Floor(float64(len(allInstances)) * float64(pct) / 100.0))
	if sampleSize < 1 {
		sampleSize = 1
	}
	if sampleSize > len(allInstances) {
		sampleSize = len(allInstances)
	}
	// Small-pool guard: the >=1 clamp can still push the effective ratio above
	// 50 % (e.g. pct=50 on 1 node → 100 %). Refuse unless confirmHighImpact was
	// explicitly set.
	if sampleSize*2 > len(allInstances) && !confirmHigh {
		return nil, extension_kit.ExtensionError{
			Title:  "Effective impact exceeds 50%",
			Detail: extutil.Ptr(fmt.Sprintf("%d of %d node(s) would be affected, because a small node pool rounds up to a full node. Set \"Allow percentages above 50%%\" to acknowledge.", sampleSize, len(allInstances))),
		}
	}
	perm := a.rng(len(allInstances))
	state.InstancesByMig = make(map[string][]string)
	for i := 0; i < sampleSize; i++ {
		ref := allInstances[perm[i]]
		key := fmt.Sprintf("%s/%s", ref.migZone, ref.migName)
		state.InstancesByMig[key] = append(state.InstancesByMig[key], ref.url)
	}
	return &action_kit_api.PrepareResult{
		Messages: extutil.Ptr([]action_kit_api.Message{{
			Level:   extutil.Ptr(action_kit_api.Info),
			Message: fmt.Sprintf("Selected %d of %d RUNNING instance(s) (%d%%) in GKE node pool %s/%s for recreation across %d MIG(s)", sampleSize, len(allInstances), pct, state.ClusterName, state.NodePoolName, len(state.InstancesByMig)),
		}}),
	}, nil
}

func (a *nodePoolTerminateInstancesAttack) Start(ctx context.Context, state *NodePoolTerminateInstancesState) (*action_kit_api.StartResult, error) {
	if len(state.InstancesByMig) == 0 {
		return nil, extension_kit.ToError("No instances selected for recreation", nil)
	}
	client, closer, err := a.migClientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to create MIG client for project %s", state.ProjectID), err)
	}
	defer closer()
	keys := make([]string, 0, len(state.InstancesByMig))
	for key := range state.InstancesByMig {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	state.Recreations = make([]MigRecreation, 0, len(keys))
	// Operations GCP already finished in its response, by index in state.Recreations.
	finished := make([]*computepb.Operation, len(keys))
	for _, key := range keys {
		urls := state.InstancesByMig[key]
		zone, name, _ := strings.Cut(key, "/")
		op, err := client.RecreateInstances(ctx, &computepb.RecreateInstancesInstanceGroupManagerRequest{
			Project:              state.ProjectID,
			Zone:                 zone,
			InstanceGroupManager: name,
			InstanceGroupManagersRecreateInstancesRequestResource: &computepb.InstanceGroupManagersRecreateInstancesRequest{
				Instances: urls,
			},
		})
		if err != nil {
			return nil, extension_kit.ToError(fmt.Sprintf("Failed to recreate instances in MIG %s/%s", zone, name), err)
		}
		state.Recreations = append(state.Recreations, MigRecreation{
			Mig:       key,
			Operation: utils.ComputeOperation{Name: op.GetName(), Project: state.ProjectID, Zone: zone},
		})
		if utils.ComputeOperationDone(op) {
			finished[len(state.Recreations)-1] = op
		}
	}
	for i, op := range finished {
		if op == nil {
			continue
		}
		if err := finishNodePoolOperation(state, &state.Recreations[i], op); err != nil {
			return nil, err
		}
	}
	return &action_kit_api.StartResult{Messages: nodePoolMessages(action_kit_api.Info,
		fmt.Sprintf("Recreation of %d instance(s) in GKE node pool \"%s/%s\" requested; waiting for GCP to recreate them. The node pool's size is preserved.", countInstances(state), state.ClusterName, state.NodePoolName))}, nil
}

// Status follows the recreation in each MIG once per call: first the operation until GCP has finished it, then the
// MIG until it is stable again. The step ends once all MIGs are stable.
func (a *nodePoolTerminateInstancesAttack) Status(ctx context.Context, state *NodePoolTerminateInstancesState) (*action_kit_api.StatusResult, error) {
	if state.Finished || len(state.Recreations) == 0 {
		return &action_kit_api.StatusResult{Completed: true}, nil
	}
	running, unstable, err := a.followRecreations(ctx, state)
	if err != nil {
		return nil, err
	}
	if len(running) > 0 || len(unstable) > 0 {
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	return &action_kit_api.StatusResult{Completed: true, Messages: nodePoolMessages(action_kit_api.Info, nodePoolOutcomeMessage(state))}, nil
}

// Stop doesn't undo anything: recreated nodes can't be brought back. It only reports what became of a recreation
// that was still running when the step was stopped.
func (a *nodePoolTerminateInstancesAttack) Stop(ctx context.Context, state *NodePoolTerminateInstancesState) (*action_kit_api.StopResult, error) {
	if state.Finished || len(state.Recreations) == 0 {
		return nil, nil
	}
	running, unstable, err := a.followRecreations(ctx, state)
	if err != nil {
		return nil, err
	}
	if len(running) > 0 {
		names := make([]string, 0, len(running))
		for _, r := range running {
			names = append(names, fmt.Sprintf("\"%s\"", r.Operation.Name))
		}
		return &action_kit_api.StopResult{Messages: nodePoolMessages(action_kit_api.Warn,
			fmt.Sprintf("Recreation of instances in GKE node pool \"%s/%s\" is still running in GCP (operation %s). It can't be cancelled and continues after the step.", state.ClusterName, state.NodePoolName, strings.Join(names, ", ")))}, nil
	}
	if len(unstable) > 0 {
		migs := make([]string, 0, len(unstable))
		for _, r := range unstable {
			migs = append(migs, fmt.Sprintf("\"%s\"", r.Mig))
		}
		notStable := fmt.Sprintf("MIG %s isn't", migs[0])
		if len(migs) > 1 {
			notStable = fmt.Sprintf("MIGs %s aren't", strings.Join(migs, ", "))
		}
		return &action_kit_api.StopResult{Messages: nodePoolMessages(action_kit_api.Warn,
			fmt.Sprintf("Recreation of instances in GKE node pool \"%s/%s\" is still running in GCP; %s stable yet. It can't be cancelled and continues after the step.", state.ClusterName, state.NodePoolName, notStable))}, nil
	}
	return &action_kit_api.StopResult{Messages: nodePoolMessages(action_kit_api.Info, nodePoolOutcomeMessage(state))}, nil
}

// followRecreations looks up, for each MIG not yet stable, its operation once (unless it is already done) and then
// the MIG once. It reports the first failed operation as error and returns the recreations whose operation is still
// running and those whose MIG isn't stable yet.
func (a *nodePoolTerminateInstancesAttack) followRecreations(ctx context.Context, state *NodePoolTerminateInstancesState) (running, unstable []*MigRecreation, err error) {
	client, closer, err := a.migClientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, nil, extension_kit.ToError(fmt.Sprintf("Failed to create MIG client for project %s", state.ProjectID), err)
	}
	defer closer()
	for i := range state.Recreations {
		r := &state.Recreations[i]
		if r.Stable {
			continue
		}
		if !r.Operation.Done {
			op, err := client.GetZoneOperation(ctx, &computepb.GetZoneOperationRequest{
				Project:   r.Operation.Project,
				Zone:      r.Operation.Zone,
				Operation: r.Operation.Name,
			})
			if err != nil {
				return nil, nil, extension_kit.ToError(fmt.Sprintf("Failed to check operation \"%s\" of MIG \"%s\" in GKE node pool \"%s/%s\"", r.Operation.Name, r.Mig, state.ClusterName, state.NodePoolName), err)
			}
			if !utils.ComputeOperationDone(op) {
				running = append(running, r)
				continue
			}
			if err := finishNodePoolOperation(state, r, op); err != nil {
				return nil, nil, err
			}
		}
		zone, name, _ := strings.Cut(r.Mig, "/")
		mig, err := client.Get(ctx, &computepb.GetInstanceGroupManagerRequest{
			Project:              state.ProjectID,
			Zone:                 zone,
			InstanceGroupManager: name,
		})
		if err != nil {
			return nil, nil, extension_kit.ToError(fmt.Sprintf("Failed to check whether MIG \"%s\" of GKE node pool \"%s/%s\" is stable", r.Mig, state.ClusterName, state.NodePoolName), err)
		}
		if !mig.GetStatus().GetIsStable() {
			unstable = append(unstable, r)
			continue
		}
		r.Stable = true
	}
	if len(running) == 0 && len(unstable) == 0 {
		state.Finished = true
	}
	return running, unstable, nil
}

// finishNodePoolOperation marks the operation as done and returns its error, if GCP reported one; a failure ends the
// step.
func finishNodePoolOperation(state *NodePoolTerminateInstancesState, r *MigRecreation, op *computepb.Operation) error {
	r.Operation.Done = true
	if err := utils.ComputeOperationError(op); err != nil {
		state.Finished = true
		return extension_kit.ToError(fmt.Sprintf("Recreation of instances in MIG \"%s\" of GKE node pool \"%s/%s\" failed in GCP (operation \"%s\")", r.Mig, state.ClusterName, state.NodePoolName, r.Operation.Name), err)
	}
	return nil
}

func countInstances(state *NodePoolTerminateInstancesState) int {
	total := 0
	for _, urls := range state.InstancesByMig {
		total += len(urls)
	}
	return total
}

func nodePoolOutcomeMessage(state *NodePoolTerminateInstancesState) string {
	return fmt.Sprintf("GKE node pool \"%s/%s\" recreated %d instance(s) and is stable again.", state.ClusterName, state.NodePoolName, countInstances(state))
}

func nodePoolMessages(level action_kit_api.MessageLevel, message string) *action_kit_api.Messages {
	return extutil.Ptr(action_kit_api.Messages{{Level: extutil.Ptr(level), Message: message}})
}

// parseZonalMIGUrl extracts (zone, name) from a Compute Engine InstanceGroupManager URL like
// https://www.googleapis.com/compute/v1/projects/<project>/zones/<zone>/instanceGroupManagers/<name>.
func parseZonalMIGUrl(url string) (zone string, name string, ok bool) {
	const zonesMarker = "/zones/"
	const igmMarker = "/instanceGroupManagers/"
	zIdx := strings.Index(url, zonesMarker)
	iIdx := strings.Index(url, igmMarker)
	if zIdx < 0 || iIdx <= zIdx {
		return "", "", false
	}
	zone = url[zIdx+len(zonesMarker) : iIdx]
	name = url[iIdx+len(igmMarker):]
	if zone == "" || name == "" {
		return "", "", false
	}
	return zone, name, true
}

func mustHave(attrs map[string][]string, key string) string {
	v, ok := attrs[key]
	if !ok || len(v) == 0 {
		return ""
	}
	return v[0]
}

/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extgke

import (
	"context"
	"errors"
	"testing"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func gkePrepareReq(attrs map[string][]string, cfg map[string]interface{}) action_kit_api.PrepareActionRequestBody {
	return extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{Attributes: attrs}),
		Config: cfg,
	})
}

var validNodePoolAttrs = map[string][]string{
	"gcp.project.id":           {"proj-a"},
	attrClusterName:            {"prod"},
	"gcp.gke.nodepool.name":    {"default-pool"},
	"gcp.gke.cluster.location": {"europe-west1-b"},
}

func TestNodePoolTerminate_Prepare_MissingRequiredAttr(t *testing.T) {
	for _, drop := range []string{"gcp.project.id", attrClusterName, "gcp.gke.nodepool.name", "gcp.gke.cluster.location"} {
		attrs := map[string][]string{}
		for k, v := range validNodePoolAttrs {
			if k != drop {
				attrs[k] = v
			}
		}
		a := &nodePoolTerminateInstancesAttack{}
		state := NodePoolTerminateInstancesState{}
		_, err := a.Prepare(context.Background(), &state, gkePrepareReq(attrs, map[string]interface{}{"percentage": 33}))
		require.Error(t, err, "dropping %s should fail Prepare", drop)
		assert.Contains(t, err.Error(), "missing")
	}
}

func TestNodePoolTerminate_Prepare_PercentageOutOfRange(t *testing.T) {
	a := &nodePoolTerminateInstancesAttack{}
	state := NodePoolTerminateInstancesState{}

	_, err := a.Prepare(context.Background(), &state, gkePrepareReq(validNodePoolAttrs, map[string]interface{}{"percentage": 0}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Percentage must be between 1 and 100")

	_, err = a.Prepare(context.Background(), &state, gkePrepareReq(validNodePoolAttrs, map[string]interface{}{"percentage": 101}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Percentage must be between 1 and 100")
}

func TestNodePoolTerminate_Prepare_HighImpactGate(t *testing.T) {
	a := &nodePoolTerminateInstancesAttack{}
	state := NodePoolTerminateInstancesState{}
	_, err := a.Prepare(context.Background(), &state, gkePrepareReq(validNodePoolAttrs, map[string]interface{}{"percentage": 75}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Allow percentages above 50%")
}

func TestParseZonalMIGUrl(t *testing.T) {
	// Zonal URL — extract zone and name.
	zone, name, ok := parseZonalMIGUrl("https://www.googleapis.com/compute/v1/projects/proj-a/zones/europe-west1-b/instanceGroupManagers/mig-1")
	assert.True(t, ok)
	assert.Equal(t, "europe-west1-b", zone)
	assert.Equal(t, "mig-1", name)

	// Regional URL — no /zones/ segment.
	_, _, ok = parseZonalMIGUrl("https://www.googleapis.com/compute/v1/projects/proj-a/regions/europe-west1/instanceGroupManagers/rmig")
	assert.False(t, ok)

	// Malformed URL.
	_, _, ok = parseZonalMIGUrl("garbage")
	assert.False(t, ok)
}

func TestNodePoolTerminate_Describe(t *testing.T) {
	a := &nodePoolTerminateInstancesAttack{}
	desc := a.Describe()
	assert.Equal(t, NodePoolTerminateInstancesActionId, desc.Id)
	assert.Equal(t, TargetIDNodePool, desc.TargetSelection.TargetType)
	assert.Equal(t, NodePoolTerminateInstancesState{}, a.NewEmptyState())
}

func TestNodePoolTerminate_NewAction(t *testing.T) {
	a := NewNodePoolTerminateInstancesAction()
	assert.NotNil(t, a)
}

func TestGkeMustHave(t *testing.T) {
	attrs := map[string][]string{
		"present": {"value"},
		"empty":   {},
	}
	assert.Equal(t, "value", mustHave(attrs, "present"))
	assert.Equal(t, "", mustHave(attrs, "missing"))
	assert.Equal(t, "", mustHave(attrs, "empty"))
}

type migInstancesApiMock struct {
	mock.Mock
}

func (m *migInstancesApiMock) ListManagedInstances(_ context.Context, _ *computepb.ListManagedInstancesInstanceGroupManagersRequest, _ ...gax.CallOption) *compute.ManagedInstanceIterator {
	return nil
}

func (m *migInstancesApiMock) RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesInstanceGroupManagerRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func (m *migInstancesApiMock) GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func (m *migInstancesApiMock) Get(ctx context.Context, req *computepb.GetInstanceGroupManagerRequest, _ ...gax.CallOption) (*computepb.InstanceGroupManager, error) {
	args := m.Called(ctx, req)
	mig, _ := args.Get(0).(*computepb.InstanceGroupManager)
	return mig, args.Error(1)
}

func nodePoolOperation(name string, status computepb.Operation_Status) *computepb.Operation {
	return &computepb.Operation{Name: extutil.Ptr(name), Status: status.Enum()}
}

func failedNodePoolOperation(name string) *computepb.Operation {
	op := nodePoolOperation(name, computepb.Operation_DONE)
	op.Error = &computepb.Error{Errors: []*computepb.Errors{{Code: extutil.Ptr("RESOURCE_NOT_READY"), Message: extutil.Ptr("the MIG is being updated")}}}
	return op
}

func nodePoolAttackWith(api *migInstancesApiMock) *nodePoolTerminateInstancesAttack {
	return &nodePoolTerminateInstancesAttack{migClientProvider: func(ctx context.Context, projectID string) (migInstancesApi, func(), error) {
		return api, func() {}, nil
	}}
}

func nodePoolState() *NodePoolTerminateInstancesState {
	return &NodePoolTerminateInstancesState{
		ProjectID:    "proj-a",
		ClusterName:  "prod",
		NodePoolName: "default-pool",
		Location:     "europe-west1",
		InstancesByMig: map[string][]string{
			"europe-west1-b/mig-b": {"vm-b1"},
			"europe-west1-c/mig-c": {"vm-c1", "vm-c2"},
		},
	}
}

func expectRecreate(api *migInstancesApiMock, zone, mig string, op *computepb.Operation) {
	api.On("RecreateInstances", mock.Anything, mock.MatchedBy(func(req *computepb.RecreateInstancesInstanceGroupManagerRequest) bool {
		return req.Project == "proj-a" && req.Zone == zone && req.InstanceGroupManager == mig
	})).Return(op, nil).Once()
}

func expectNodePoolLookup(api *migInstancesApiMock, zone string, op *computepb.Operation) {
	api.On("GetZoneOperation", mock.Anything, mock.MatchedBy(func(req *computepb.GetZoneOperationRequest) bool {
		return req.Project == "proj-a" && req.Zone == zone && req.Operation == op.GetName()
	})).Return(op, nil).Once()
}

func expectNodePoolMig(api *migInstancesApiMock, zone, name string, stable bool) {
	api.On("Get", mock.Anything, mock.MatchedBy(func(req *computepb.GetInstanceGroupManagerRequest) bool {
		return req.Project == "proj-a" && req.Zone == zone && req.InstanceGroupManager == name
	})).Return(&computepb.InstanceGroupManager{Name: extutil.Ptr(name), Status: &computepb.InstanceGroupManagerStatus{IsStable: extutil.Ptr(stable)}}, nil).Once()
}

func startedNodePoolState() *NodePoolTerminateInstancesState {
	state := nodePoolState()
	state.Recreations = []MigRecreation{
		{Mig: "europe-west1-b/mig-b", Operation: utils.ComputeOperation{Name: "op-b", Project: "proj-a", Zone: "europe-west1-b"}},
		{Mig: "europe-west1-c/mig-c", Operation: utils.ComputeOperation{Name: "op-c", Project: "proj-a", Zone: "europe-west1-c"}},
	}
	return state
}

func stabilizingNodePoolState() *NodePoolTerminateInstancesState {
	state := startedNodePoolState()
	state.Recreations[0].Operation.Done = true
	state.Recreations[1].Operation.Done = true
	return state
}

const nodePoolRequested = "Recreation of 3 instance(s) in GKE node pool \"prod/default-pool\" requested; waiting for GCP to recreate them. The node pool's size is preserved."
const nodePoolRecreated = "GKE node pool \"prod/default-pool\" recreated 3 instance(s) and is stable again."

func TestNodePoolTerminate_Start(t *testing.T) {
	// Given
	api := new(migInstancesApiMock)
	expectRecreate(api, "europe-west1-b", "mig-b", nodePoolOperation("op-b", computepb.Operation_RUNNING))
	expectRecreate(api, "europe-west1-c", "mig-c", nodePoolOperation("op-c", computepb.Operation_DONE))
	state := nodePoolState()

	// When
	result, err := nodePoolAttackWith(api).Start(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.Equal(t, nodePoolRequested, (*result.Messages)[0].Message)
	assert.Equal(t, []MigRecreation{
		{Mig: "europe-west1-b/mig-b", Operation: utils.ComputeOperation{Name: "op-b", Project: "proj-a", Zone: "europe-west1-b"}},
		{Mig: "europe-west1-c/mig-c", Operation: utils.ComputeOperation{Name: "op-c", Project: "proj-a", Zone: "europe-west1-c", Done: true}},
	}, state.Recreations)
	assert.False(t, state.Finished)
	api.AssertExpectations(t)
}

func TestNodePoolTerminate_Start_OperationAlreadyFailed(t *testing.T) {
	api := new(migInstancesApiMock)
	expectRecreate(api, "europe-west1-b", "mig-b", failedNodePoolOperation("op-b"))
	expectRecreate(api, "europe-west1-c", "mig-c", nodePoolOperation("op-c", computepb.Operation_RUNNING))

	result, err := nodePoolAttackWith(api).Start(context.Background(), nodePoolState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Equal(t, "Recreation of instances in MIG \"europe-west1-b/mig-b\" of GKE node pool \"prod/default-pool\" failed in GCP (operation \"op-b\"): RESOURCE_NOT_READY: the MIG is being updated", err.Error())
}

func TestNodePoolTerminate_Start_RequestFails(t *testing.T) {
	api := new(migInstancesApiMock)
	api.On("RecreateInstances", mock.Anything, mock.Anything).Return(nil, errors.New("denied")).Once()

	_, err := nodePoolAttackWith(api).Start(context.Background(), nodePoolState())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to recreate instances in MIG europe-west1-b/mig-b")
}

func TestNodePoolTerminate_Status_UntilAllMigsStable(t *testing.T) {
	api := new(migInstancesApiMock)
	state := startedNodePoolState()

	// mig-b's operation is done but the MIG isn't stable yet, mig-c's operation is still running.
	expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_DONE))
	expectNodePoolMig(api, "europe-west1-b", "mig-b", false)
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_RUNNING))

	result, err := nodePoolAttackWith(api).Status(context.Background(), state)

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	assert.True(t, state.Recreations[0].Operation.Done)
	assert.False(t, state.Recreations[0].Stable)
	assert.False(t, state.Recreations[1].Operation.Done)
	api.AssertExpectations(t)

	// mig-b is stable now, mig-c's operation is done but the MIG isn't stable yet.
	expectNodePoolMig(api, "europe-west1-b", "mig-b", true)
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_DONE))
	expectNodePoolMig(api, "europe-west1-c", "mig-c", false)

	result, err = nodePoolAttackWith(api).Status(context.Background(), state)

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.True(t, state.Recreations[0].Stable)
	assert.False(t, state.Recreations[1].Stable)
	api.AssertExpectations(t)

	// mig-c is stable now: only mig-c is looked up, and the step completes.
	expectNodePoolMig(api, "europe-west1-c", "mig-c", true)

	result, err = nodePoolAttackWith(api).Status(context.Background(), state)

	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, nodePoolRecreated, (*result.Messages)[0].Message)
	assert.True(t, state.Finished)
	api.AssertExpectations(t)
	api.AssertNumberOfCalls(t, "GetZoneOperation", 3)
	api.AssertNumberOfCalls(t, "Get", 4)
}

func TestNodePoolTerminate_Status_Failed(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_RUNNING))
	expectNodePoolLookup(api, "europe-west1-c", failedNodePoolOperation("op-c"))
	state := startedNodePoolState()

	result, err := nodePoolAttackWith(api).Status(context.Background(), state)

	assert.Nil(t, result)
	require.Error(t, err)
	var extensionError extension_kit.ExtensionError
	require.ErrorAs(t, err, &extensionError)
	assert.Equal(t, "Recreation of instances in MIG \"europe-west1-c/mig-c\" of GKE node pool \"prod/default-pool\" failed in GCP (operation \"op-c\")", extensionError.Title)
	assert.Equal(t, "RESOURCE_NOT_READY: the MIG is being updated", *extensionError.Detail)
	assert.True(t, state.Finished)
}

func TestNodePoolTerminate_Status_LookupFails(t *testing.T) {
	api := new(migInstancesApiMock)
	api.On("GetZoneOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()

	_, err := nodePoolAttackWith(api).Status(context.Background(), startedNodePoolState())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to check operation \"op-b\" of MIG \"europe-west1-b/mig-b\" in GKE node pool \"prod/default-pool\"")
}

func TestNodePoolTerminate_Status_MigLookupFails(t *testing.T) {
	api := new(migInstancesApiMock)
	api.On("Get", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()

	_, err := nodePoolAttackWith(api).Status(context.Background(), stabilizingNodePoolState())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to check whether MIG \"europe-west1-b/mig-b\" of GKE node pool \"prod/default-pool\" is stable")
}

func TestNodePoolTerminate_Stop_Finished(t *testing.T) {
	api := new(migInstancesApiMock)
	state := stabilizingNodePoolState()
	state.Finished = true

	result, err := nodePoolAttackWith(api).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Nil(t, result)
	api.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
	api.AssertNotCalled(t, "Get", mock.Anything, mock.Anything)
}

func TestNodePoolTerminate_Stop_NotStarted(t *testing.T) {
	result, err := nodePoolAttackWith(new(migInstancesApiMock)).Stop(context.Background(), nodePoolState())

	require.NoError(t, err)
	assert.Nil(t, result)
}

func TestNodePoolTerminate_Stop_OperationRunning(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_RUNNING))
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_RUNNING))

	result, err := nodePoolAttackWith(api).Stop(context.Background(), startedNodePoolState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Equal(t, "Recreation of instances in GKE node pool \"prod/default-pool\" is still running in GCP (operation \"op-b\", \"op-c\"). It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
	api.AssertNotCalled(t, "RecreateInstances", mock.Anything, mock.Anything)
}

func TestNodePoolTerminate_Stop_MigsNotStable(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolMig(api, "europe-west1-b", "mig-b", true)
	expectNodePoolMig(api, "europe-west1-c", "mig-c", false)

	result, err := nodePoolAttackWith(api).Stop(context.Background(), stabilizingNodePoolState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Equal(t, "Recreation of instances in GKE node pool \"prod/default-pool\" is still running in GCP; MIG \"europe-west1-c/mig-c\" isn't stable yet. It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
	api.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
	api.AssertNotCalled(t, "RecreateInstances", mock.Anything, mock.Anything)
}

func TestNodePoolTerminate_Stop_SeveralMigsNotStable(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolMig(api, "europe-west1-b", "mig-b", false)
	expectNodePoolMig(api, "europe-west1-c", "mig-c", false)

	result, err := nodePoolAttackWith(api).Stop(context.Background(), stabilizingNodePoolState())

	require.NoError(t, err)
	assert.Equal(t, "Recreation of instances in GKE node pool \"prod/default-pool\" is still running in GCP; MIGs \"europe-west1-b/mig-b\", \"europe-west1-c/mig-c\" aren't stable yet. It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
}

func TestNodePoolTerminate_Stop_StableMeanwhile(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_DONE))
	expectNodePoolMig(api, "europe-west1-b", "mig-b", true)
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_DONE))
	expectNodePoolMig(api, "europe-west1-c", "mig-c", true)

	result, err := nodePoolAttackWith(api).Stop(context.Background(), startedNodePoolState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Info, *(*result.Messages)[0].Level)
	assert.Equal(t, nodePoolRecreated, (*result.Messages)[0].Message)
}

func TestNodePoolTerminate_Stop_FailedMeanwhile(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", failedNodePoolOperation("op-b"))

	result, err := nodePoolAttackWith(api).Stop(context.Background(), startedNodePoolState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed in GCP (operation \"op-b\")")
}

func TestNodePoolTerminate_DescribeFollowsOperation(t *testing.T) {
	desc := (&nodePoolTerminateInstancesAttack{}).Describe()
	assert.Equal(t, action_kit_api.TimeControlInternal, desc.TimeControl)
	assert.NotNil(t, desc.Status)
	assert.NotNil(t, desc.Stop)
}

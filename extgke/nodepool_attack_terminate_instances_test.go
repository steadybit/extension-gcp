/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extgke

import (
	"context"
	"errors"
	"testing"
	"time"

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

func (m *migInstancesApiMock) ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesInstanceGroupManagersRequest, _ ...gax.CallOption) ([]*computepb.ManagedInstance, error) {
	args := m.Called(ctx, req)
	managed, _ := args.Get(0).([]*computepb.ManagedInstance)
	return managed, args.Error(1)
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

func nodePoolOperation(name string, status computepb.Operation_Status) *computepb.Operation {
	return &computepb.Operation{Name: extutil.Ptr(name), Status: status.Enum()}
}

func failedNodePoolOperation(name string) *computepb.Operation {
	op := nodePoolOperation(name, computepb.Operation_DONE)
	op.Error = &computepb.Error{Errors: []*computepb.Errors{{Code: extutil.Ptr("RESOURCE_NOT_READY"), Message: extutil.Ptr("the MIG is being updated")}}}
	return op
}

func nodeURL(zone, name string) string {
	return "https://www.googleapis.com/compute/v1/projects/proj-a/zones/" + zone + "/instances/" + name
}

func node(zone, name, action, status string) *computepb.ManagedInstance {
	return &computepb.ManagedInstance{Instance: extutil.Ptr(nodeURL(zone, name)), CurrentAction: extutil.Ptr(action), InstanceStatus: extutil.Ptr(status)}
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
			"europe-west1-b/mig-b": {nodeURL("europe-west1-b", "vm-b1")},
			"europe-west1-c/mig-c": {nodeURL("europe-west1-c", "vm-c1"), nodeURL("europe-west1-c", "vm-c2")},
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

func expectNodes(api *migInstancesApiMock, zone, mig string, managed ...*computepb.ManagedInstance) {
	api.On("ListManagedInstances", mock.Anything, mock.MatchedBy(func(req *computepb.ListManagedInstancesInstanceGroupManagersRequest) bool {
		return req.Project == "proj-a" && req.Zone == zone && req.InstanceGroupManager == mig
	})).Return(managed, nil).Once()
}

func expectMigBRecreated(api *migInstancesApiMock) {
	expectNodes(api, "europe-west1-b", "mig-b", node("europe-west1-b", "vm-b1", "NONE", "RUNNING"))
}

func expectMigCRecreated(api *migInstancesApiMock) {
	expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "NONE", "RUNNING"), node("europe-west1-c", "vm-c2", "NONE", "RUNNING"))
}

func startedNodePoolState() *NodePoolTerminateInstancesState {
	state := nodePoolState()
	state.Recreations = []MigRecreation{
		{Mig: "europe-west1-b/mig-b", Operation: utils.ComputeOperation{Name: "op-b", Project: "proj-a", Zone: "europe-west1-b"}},
		{Mig: "europe-west1-c/mig-c", Operation: utils.ComputeOperation{Name: "op-c", Project: "proj-a", Zone: "europe-west1-c"}},
	}
	return state
}

func recreatingNodePoolState() *NodePoolTerminateInstancesState {
	state := startedNodePoolState()
	state.Recreations[0].Operation.Done = true
	state.Recreations[1].Operation.Done = true
	return state
}

const nodePoolRequested = "Recreation of 3 instance(s) in GKE node pool \"prod/default-pool\" requested; waiting for GCP to recreate them. The node pool's size is preserved."
const nodePoolRecreated = "GKE node pool \"prod/default-pool\" recreated 3 instance(s)."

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

func TestNodePoolTerminate_Status_UntilAllInstancesRecreated(t *testing.T) {
	api := new(migInstancesApiMock)
	created := 0
	attack := &nodePoolTerminateInstancesAttack{migClientProvider: func(ctx context.Context, projectID string) (migInstancesApi, func(), error) {
		created++
		return api, func() {}, nil
	}}
	state := startedNodePoolState()

	// mig-b's operation is done but vm-b1 is still being recreated, mig-c's operation is still running.
	expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_DONE))
	expectNodes(api, "europe-west1-b", "mig-b", node("europe-west1-b", "vm-b1", "RECREATING", "STOPPING"))
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_RUNNING))

	result, err := attack.Status(context.Background(), state)

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	assert.True(t, state.Recreations[0].Operation.Done)
	assert.False(t, state.Recreations[0].Recreated)
	assert.False(t, state.Recreations[1].Operation.Done)
	assert.Equal(t, 1, created, "one client per status")
	api.AssertExpectations(t)

	// vm-b1 runs again; mig-c's operation is done but vm-c2 is still being created.
	expectMigBRecreated(api)
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_DONE))
	expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "NONE", "RUNNING"), node("europe-west1-c", "vm-c2", "CREATING", "PROVISIONING"))

	result, err = attack.Status(context.Background(), state)

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.True(t, state.Recreations[0].Recreated)
	assert.False(t, state.Recreations[1].Recreated)
	api.AssertExpectations(t)

	// All instances run again: only mig-c is read, and the step completes.
	expectMigCRecreated(api)

	result, err = attack.Status(context.Background(), state)

	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, nodePoolRecreated, (*result.Messages)[0].Message)
	assert.True(t, state.Finished)
	api.AssertExpectations(t)
	api.AssertNumberOfCalls(t, "GetZoneOperation", 3)
	api.AssertNumberOfCalls(t, "ListManagedInstances", 4)
}

func TestNodePoolTerminate_Status_FailedKeepsFollowingTheOthers(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", failedNodePoolOperation("op-b"))
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_DONE))
	expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "RECREATING", "RUNNING"))
	state := startedNodePoolState()

	result, err := nodePoolAttackWith(api).Status(context.Background(), state)

	assert.Nil(t, result)
	require.Error(t, err)
	var extensionError extension_kit.ExtensionError
	require.ErrorAs(t, err, &extensionError)
	assert.Equal(t, "Recreation of instances in MIG \"europe-west1-b/mig-b\" of GKE node pool \"prod/default-pool\" failed in GCP (operation \"op-b\")", extensionError.Title)
	assert.Equal(t, "RESOURCE_NOT_READY: the MIG is being updated", *extensionError.Detail)
	assert.True(t, state.Recreations[0].Failed)
	assert.True(t, state.Recreations[1].Operation.Done)
	assert.False(t, state.Finished)
	api.AssertExpectations(t)

	// Stop after the failure warns about mig-c, still being recreated, without reporting the failure again.
	expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "RECREATING", "RUNNING"), node("europe-west1-c", "vm-c2", "NONE", "RUNNING"))

	stop, err := nodePoolAttackWith(api).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*stop.Messages)[0].Level)
	assert.Equal(t, "Recreation of instances in GKE node pool \"prod/default-pool\" is still running in GCP (still being recreated: \"vm-c1\" (RECREATING)). It can't be cancelled and continues after the step.", (*stop.Messages)[0].Message)
	api.AssertNotCalled(t, "RecreateInstances", mock.Anything, mock.Anything)
}

func TestNodePoolTerminate_Stop_AfterFailureWhenTheOthersAreDone(t *testing.T) {
	api := new(migInstancesApiMock)
	state := recreatingNodePoolState()
	state.Recreations[0].Failed = true
	expectMigCRecreated(api)

	result, err := nodePoolAttackWith(api).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Nil(t, result)
	api.AssertExpectations(t)
}

func TestNodePoolTerminate_Status_ToleratesTransientReadFailures(t *testing.T) {
	api := new(migInstancesApiMock)
	api.On("ListManagedInstances", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Twice()
	expectMigBRecreated(api)
	expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "RECREATING", "RUNNING"))
	api.On("ListManagedInstances", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Times(3)
	attack := nodePoolAttackWith(api)
	state := recreatingNodePoolState()

	for i := 1; i <= 2; i++ {
		result, err := attack.Status(context.Background(), state)
		require.NoError(t, err)
		assert.False(t, result.Completed)
		assert.Equal(t, i, state.ReadFailures)
	}

	// A call with all reads successful resets the count.
	result, err := attack.Status(context.Background(), state)
	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Equal(t, 0, state.ReadFailures)
	assert.True(t, state.Recreations[0].Recreated)

	_, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	_, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	_, err = attack.Status(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to list the instances of MIG \"europe-west1-c/mig-c\" in GKE node pool \"prod/default-pool\"")
	api.AssertExpectations(t)
}

func TestNodePoolTerminate_Stop_Finished(t *testing.T) {
	api := new(migInstancesApiMock)
	state := recreatingNodePoolState()
	state.Finished = true

	result, err := nodePoolAttackWith(api).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Nil(t, result)
	api.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
	api.AssertNotCalled(t, "ListManagedInstances", mock.Anything, mock.Anything)
}

func TestNodePoolTerminate_Stop_NotStarted(t *testing.T) {
	result, err := nodePoolAttackWith(new(migInstancesApiMock)).Stop(context.Background(), nodePoolState())

	require.NoError(t, err)
	assert.Nil(t, result)
}

func TestNodePoolTerminate_Stop_OperationsRunning(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_RUNNING))
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_RUNNING))

	result, err := nodePoolAttackWith(api).Stop(context.Background(), startedNodePoolState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Equal(t, "Recreation of instances in GKE node pool \"prod/default-pool\" is still running in GCP (operation \"op-b\", \"op-c\"). It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
	api.AssertNotCalled(t, "RecreateInstances", mock.Anything, mock.Anything)
}

func TestNodePoolTerminate_Stop_InstancesStillRecreating(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_RUNNING))
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_DONE))
	expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "VERIFYING", "RUNNING"))

	result, err := nodePoolAttackWith(api).Stop(context.Background(), startedNodePoolState())

	require.NoError(t, err)
	assert.Equal(t, "Recreation of instances in GKE node pool \"prod/default-pool\" is still running in GCP (operation \"op-b\"; still being recreated: \"vm-c1\" (VERIFYING), \"vm-c2\" (not listed)). It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
}

func TestNodePoolTerminate_Stop_ReturnsReadFailure(t *testing.T) {
	// Stop doesn't tolerate a failed read: the error makes the agent retry the stop.
	api := new(migInstancesApiMock)
	api.On("ListManagedInstances", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()

	result, err := nodePoolAttackWith(api).Stop(context.Background(), recreatingNodePoolState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to list the instances of MIG \"europe-west1-b/mig-b\" in GKE node pool \"prod/default-pool\"")
}

func TestNodePoolTerminate_FailureTakesPrecedenceOverAReadFailure(t *testing.T) {
	for name, tolerateReads := range map[string]bool{"status": true, "stop": false} {
		t.Run(name, func(t *testing.T) {
			// mig-b's operation failed, then reading mig-c fails in the same check.
			api := new(migInstancesApiMock)
			expectNodePoolLookup(api, "europe-west1-b", failedNodePoolOperation("op-b"))
			api.On("GetZoneOperation", mock.Anything, mock.MatchedBy(func(req *computepb.GetZoneOperationRequest) bool {
				return req.Operation == "op-c"
			})).Return(nil, errors.New("unavailable")).Once()
			state := startedNodePoolState()

			var err error
			if tolerateReads {
				_, err = nodePoolAttackWith(api).Status(context.Background(), state)
			} else {
				_, err = nodePoolAttackWith(api).Stop(context.Background(), state)
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), "Recreation of instances in MIG \"europe-west1-b/mig-b\" of GKE node pool \"prod/default-pool\" failed in GCP (operation \"op-b\")")
			assert.True(t, state.Recreations[0].Failed)
			assert.Equal(t, 0, state.ReadFailures, "the read failure isn't counted when the failure is returned")
		})
	}
}

func TestNodePoolTerminate_Start_RecordsStartTime(t *testing.T) {
	api := new(migInstancesApiMock)
	expectRecreate(api, "europe-west1-b", "mig-b", nodePoolOperation("op-b", computepb.Operation_RUNNING))
	expectRecreate(api, "europe-west1-c", "mig-c", nodePoolOperation("op-c", computepb.Operation_RUNNING))
	state := nodePoolState()

	_, err := nodePoolAttackWith(api).Start(context.Background(), state)

	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), state.StartedAt, time.Minute)
}

func TestNodePoolTerminate_Status_RecreationTimeLimit(t *testing.T) {
	t.Run("not done in time", func(t *testing.T) {
		api := new(migInstancesApiMock)
		expectNodePoolLookup(api, "europe-west1-b", nodePoolOperation("op-b", computepb.Operation_RUNNING))
		expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_DONE))
		expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "NONE", "RUNNING"), node("europe-west1-c", "vm-c2", "CREATING", "PROVISIONING"))
		state := startedNodePoolState()
		state.StartedAt = time.Now().Add(-31 * time.Minute)

		result, err := nodePoolAttackWith(api).Status(context.Background(), state)

		assert.Nil(t, result)
		var extensionError extension_kit.ExtensionError
		require.ErrorAs(t, err, &extensionError)
		assert.Equal(t, "Recreation of 3 instance(s) in GKE node pool \"prod/default-pool\" not done after 30 minutes", extensionError.Title)
		assert.Equal(t, "operation \"op-b\" still running; still being recreated: \"vm-c2\" (CREATING)", *extensionError.Detail)
	})

	t.Run("shortened limit", func(t *testing.T) {
		previous := recreationTimeLimit
		recreationTimeLimit = time.Minute
		t.Cleanup(func() { recreationTimeLimit = previous })
		api := new(migInstancesApiMock)
		expectMigBRecreated(api)
		expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "RECREATING", "RUNNING"))
		state := recreatingNodePoolState()
		state.StartedAt = time.Now().Add(-2 * time.Minute)

		_, err := nodePoolAttackWith(api).Status(context.Background(), state)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "not done after 1 minute: still being recreated: \"vm-c1\" (RECREATING), \"vm-c2\" (not listed)")
	})

	t.Run("within the limit", func(t *testing.T) {
		api := new(migInstancesApiMock)
		expectMigBRecreated(api)
		expectNodes(api, "europe-west1-c", "mig-c", node("europe-west1-c", "vm-c1", "RECREATING", "RUNNING"))
		state := recreatingNodePoolState()
		state.StartedAt = time.Now().Add(-29 * time.Minute)

		result, err := nodePoolAttackWith(api).Status(context.Background(), state)

		require.NoError(t, err)
		assert.False(t, result.Completed)
	})
}

func TestNodePoolTerminate_Stop_RecreatedMeanwhile(t *testing.T) {
	api := new(migInstancesApiMock)
	expectMigBRecreated(api)
	expectMigCRecreated(api)

	result, err := nodePoolAttackWith(api).Stop(context.Background(), recreatingNodePoolState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Info, *(*result.Messages)[0].Level)
	assert.Equal(t, nodePoolRecreated, (*result.Messages)[0].Message)
}

func TestNodePoolTerminate_Stop_FailedMeanwhile(t *testing.T) {
	api := new(migInstancesApiMock)
	expectNodePoolLookup(api, "europe-west1-b", failedNodePoolOperation("op-b"))
	expectNodePoolLookup(api, "europe-west1-c", nodePoolOperation("op-c", computepb.Operation_RUNNING))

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

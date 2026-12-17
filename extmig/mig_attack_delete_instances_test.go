/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extmig

import (
	"context"
	"errors"
	"testing"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func migPrepareReq(attrs map[string][]string, cfg map[string]interface{}) action_kit_api.PrepareActionRequestBody {
	return extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{Attributes: attrs}),
		Config: cfg,
	})
}

var validMigTargetAttrs = map[string][]string{
	"gcp.project.id":   {"proj-a"},
	"gcp.mig.scope":    {"zonal"},
	"gcp.mig.location": {"europe-west1-a"},
	"gcp.mig.name":     {"web"},
}

func TestMigDelete_Prepare_MissingRequiredAttr(t *testing.T) {
	for _, drop := range []string{"gcp.project.id", "gcp.mig.scope", "gcp.mig.location", "gcp.mig.name"} {
		attrs := map[string][]string{}
		for k, v := range validMigTargetAttrs {
			if k != drop {
				attrs[k] = v
			}
		}
		a := &migDeleteInstancesAttack{}
		state := MigDeleteInstancesState{}
		_, err := a.Prepare(context.Background(), &state, migPrepareReq(attrs, map[string]interface{}{"percentage": 33}))
		require.Error(t, err, "dropping %s should fail Prepare", drop)
	}
}

func TestMigDelete_Prepare_PercentageOutOfRange(t *testing.T) {
	a := &migDeleteInstancesAttack{}
	state := MigDeleteInstancesState{}

	// 0% invalid
	_, err := a.Prepare(context.Background(), &state, migPrepareReq(validMigTargetAttrs, map[string]interface{}{"percentage": 0}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Percentage must be between 1 and 100")

	// 101% invalid
	_, err = a.Prepare(context.Background(), &state, migPrepareReq(validMigTargetAttrs, map[string]interface{}{"percentage": 101}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Percentage must be between 1 and 100")
}

func TestMigDelete_Prepare_HighImpactGate(t *testing.T) {
	a := &migDeleteInstancesAttack{}
	state := MigDeleteInstancesState{}

	// >50% without confirmHighImpact rejected
	_, err := a.Prepare(context.Background(), &state, migPrepareReq(validMigTargetAttrs, map[string]interface{}{"percentage": 51}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Allow percentages above 50%")
}

func TestMigDelete_Describe(t *testing.T) {
	a := &migDeleteInstancesAttack{}
	desc := a.Describe()
	assert.Equal(t, MigDeleteInstancesActionId, desc.Id)
	assert.Equal(t, TargetIDMig, desc.TargetSelection.TargetType)
	assert.Equal(t, MigDeleteInstancesState{}, a.NewEmptyState())
}

func TestMigDelete_NewAction(t *testing.T) {
	a := NewMigDeleteInstancesAction()
	assert.NotNil(t, a)
}

func TestMigDelete_Start_NoInstancesSelected(t *testing.T) {
	a := &migDeleteInstancesAttack{}
	state := &MigDeleteInstancesState{}
	_, err := a.Start(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "No instances selected")
}

func TestMigDelete_ListRunningInstances_UnsupportedScope(t *testing.T) {
	a := &migDeleteInstancesAttack{}
	_, err := a.listRunningInstances(context.Background(), &MigDeleteInstancesState{
		ProjectID: "proj-a", Scope: "unknown", Location: "x", MigName: "y",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported")
}

type zonalMigApiMock struct {
	mock.Mock
}

func (m *zonalMigApiMock) ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesInstanceGroupManagersRequest, _ ...gaxOpt) ([]*computepb.ManagedInstance, error) {
	args := m.Called(ctx, req)
	managed, _ := args.Get(0).([]*computepb.ManagedInstance)
	return managed, args.Error(1)
}

func (m *zonalMigApiMock) RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesInstanceGroupManagerRequest, _ ...gaxOpt) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func (m *zonalMigApiMock) GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, _ ...gaxOpt) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

type regionalMigApiMock struct {
	mock.Mock
}

func (m *regionalMigApiMock) ListManagedInstances(ctx context.Context, req *computepb.ListManagedInstancesRegionInstanceGroupManagersRequest, _ ...gaxOpt) ([]*computepb.ManagedInstance, error) {
	args := m.Called(ctx, req)
	managed, _ := args.Get(0).([]*computepb.ManagedInstance)
	return managed, args.Error(1)
}

func (m *regionalMigApiMock) RecreateInstances(ctx context.Context, req *computepb.RecreateInstancesRegionInstanceGroupManagerRequest, _ ...gaxOpt) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func (m *regionalMigApiMock) GetRegionOperation(ctx context.Context, req *computepb.GetRegionOperationRequest, _ ...gaxOpt) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func migOperation(status computepb.Operation_Status) *computepb.Operation {
	return &computepb.Operation{Name: extutil.Ptr("operation-1"), Status: status.Enum()}
}

func failedMigOperation() *computepb.Operation {
	op := migOperation(computepb.Operation_DONE)
	op.Error = &computepb.Error{Errors: []*computepb.Errors{{Code: extutil.Ptr("RESOURCE_NOT_READY"), Message: extutil.Ptr("the MIG is being updated")}}}
	return op
}

const instancePrefix = "https://www.googleapis.com/compute/v1/projects/proj-a/zones/europe-west1-a/instances/"

func managedInstance(name, action, status string) *computepb.ManagedInstance {
	return &computepb.ManagedInstance{Instance: extutil.Ptr(instancePrefix + name), CurrentAction: extutil.Ptr(action), InstanceStatus: extutil.Ptr(status)}
}

func migAttackWith(zonal *zonalMigApiMock, regional *regionalMigApiMock) *migDeleteInstancesAttack {
	return &migDeleteInstancesAttack{
		zonalClientProvider: func(ctx context.Context, projectID string) (zonalMigApi, func(), error) {
			return zonal, func() {}, nil
		},
		regionalClientProvider: func(ctx context.Context, projectID string) (regionalMigApi, func(), error) {
			return regional, func() {}, nil
		},
	}
}

func zonalMigState() *MigDeleteInstancesState {
	return &MigDeleteInstancesState{ProjectID: "proj-a", Scope: "zonal", Location: "europe-west1-a", MigName: "web", Instances: []string{instancePrefix + "vm-1", instancePrefix + "vm-2"}}
}

func regionalMigState() *MigDeleteInstancesState {
	return &MigDeleteInstancesState{ProjectID: "proj-a", Scope: "regional", Location: "europe-west1", MigName: "web", Instances: []string{instancePrefix + "vm-1"}}
}

const zonalMigRequested = "Recreation of 2 instance(s) in MIG \"europe-west1-a/web\" requested; waiting for GCP to recreate them. The MIG's target size is preserved."
const zonalMigRecreated = "MIG \"europe-west1-a/web\" recreated 2 instance(s)."

func TestMigDelete_Prepare_SamplesRunningInstances(t *testing.T) {
	zonal := new(zonalMigApiMock)
	zonal.On("ListManagedInstances", mock.Anything, mock.MatchedBy(func(req *computepb.ListManagedInstancesInstanceGroupManagersRequest) bool {
		return req.Project == "proj-a" && req.Zone == "europe-west1-a" && req.InstanceGroupManager == "web"
	})).Return([]*computepb.ManagedInstance{
		managedInstance("vm-1", "NONE", "RUNNING"),
		managedInstance("vm-2", "NONE", "RUNNING"),
		managedInstance("vm-3", "CREATING", "STAGING"),
	}, nil)
	attack := migAttackWith(zonal, nil)
	attack.rng = func(n int) []int { return []int{1, 0} }
	state := MigDeleteInstancesState{}

	_, err := attack.Prepare(context.Background(), &state, migPrepareReq(validMigTargetAttrs, map[string]interface{}{"percentage": 50}))

	require.NoError(t, err)
	assert.Equal(t, []string{instancePrefix + "vm-2"}, state.Instances)
}

func TestMigDelete_Start_Zonal(t *testing.T) {
	// Given
	zonal := new(zonalMigApiMock)
	zonal.On("RecreateInstances", mock.Anything, mock.MatchedBy(func(req *computepb.RecreateInstancesInstanceGroupManagerRequest) bool {
		return req.Project == "proj-a" && req.Zone == "europe-west1-a" && req.InstanceGroupManager == "web" &&
			assert.ObjectsAreEqual(zonalMigState().Instances, req.InstanceGroupManagersRecreateInstancesRequestResource.Instances)
	})).Return(migOperation(computepb.Operation_RUNNING), nil)
	state := zonalMigState()

	// When
	result, err := migAttackWith(zonal, nil).Start(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.Equal(t, zonalMigRequested, (*result.Messages)[0].Message)
	assert.Equal(t, utils.ComputeOperation{Name: "operation-1", Project: "proj-a", Zone: "europe-west1-a"}, state.Operation)
	assert.False(t, state.Finished)
	zonal.AssertExpectations(t)
}

func TestMigDelete_Start_Regional(t *testing.T) {
	// Given
	regional := new(regionalMigApiMock)
	regional.On("RecreateInstances", mock.Anything, mock.MatchedBy(func(req *computepb.RecreateInstancesRegionInstanceGroupManagerRequest) bool {
		return req.Project == "proj-a" && req.Region == "europe-west1" && req.InstanceGroupManager == "web"
	})).Return(migOperation(computepb.Operation_PENDING), nil)
	state := regionalMigState()

	// When
	_, err := migAttackWith(nil, regional).Start(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.Equal(t, utils.ComputeOperation{Name: "operation-1", Project: "proj-a", Region: "europe-west1"}, state.Operation)
	regional.AssertExpectations(t)
}

func TestMigDelete_Start_OperationAlreadyDone(t *testing.T) {
	zonal := new(zonalMigApiMock)
	zonal.On("RecreateInstances", mock.Anything, mock.Anything).Return(migOperation(computepb.Operation_DONE), nil)
	state := zonalMigState()

	result, err := migAttackWith(zonal, nil).Start(context.Background(), state)

	require.NoError(t, err)
	assert.Equal(t, zonalMigRequested, (*result.Messages)[0].Message)
	assert.True(t, state.Operation.Done)
	assert.False(t, state.Finished, "the step still waits for the instances")
}

func TestMigDelete_Start_OperationAlreadyFailed(t *testing.T) {
	zonal := new(zonalMigApiMock)
	zonal.On("RecreateInstances", mock.Anything, mock.Anything).Return(failedMigOperation(), nil)

	result, err := migAttackWith(zonal, nil).Start(context.Background(), zonalMigState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Equal(t, "Recreation of instances in MIG \"europe-west1-a/web\" failed in GCP (operation \"operation-1\"): RESOURCE_NOT_READY: the MIG is being updated", err.Error())
}

func TestMigDelete_Start_RequestFails(t *testing.T) {
	zonal := new(zonalMigApiMock)
	zonal.On("RecreateInstances", mock.Anything, mock.Anything).Return(nil, errors.New("denied"))

	_, err := migAttackWith(zonal, nil).Start(context.Background(), zonalMigState())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to recreate instances in MIG europe-west1-a/web")
}

func startedZonalMigState() *MigDeleteInstancesState {
	state := zonalMigState()
	state.Operation = utils.ComputeOperation{Name: "operation-1", Project: "proj-a", Zone: "europe-west1-a"}
	return state
}

func recreatingZonalMigState() *MigDeleteInstancesState {
	state := startedZonalMigState()
	state.Operation.Done = true
	return state
}

func startedRegionalMigState() *MigDeleteInstancesState {
	state := regionalMigState()
	state.Operation = utils.ComputeOperation{Name: "operation-1", Project: "proj-a", Region: "europe-west1"}
	return state
}

func expectZonalLookup(zonal *zonalMigApiMock, op *computepb.Operation) {
	zonal.On("GetZoneOperation", mock.Anything, mock.MatchedBy(func(req *computepb.GetZoneOperationRequest) bool {
		return req.Project == "proj-a" && req.Zone == "europe-west1-a" && req.Operation == "operation-1"
	})).Return(op, nil).Once()
}

func expectZonalInstances(zonal *zonalMigApiMock, managed ...*computepb.ManagedInstance) {
	zonal.On("ListManagedInstances", mock.Anything, mock.MatchedBy(func(req *computepb.ListManagedInstancesInstanceGroupManagersRequest) bool {
		return req.Project == "proj-a" && req.Zone == "europe-west1-a" && req.InstanceGroupManager == "web"
	})).Return(managed, nil).Once()
}

func countingMigAttack(zonal *zonalMigApiMock, created *int) *migDeleteInstancesAttack {
	return &migDeleteInstancesAttack{zonalClientProvider: func(ctx context.Context, projectID string) (zonalMigApi, func(), error) {
		*created++
		return zonal, func() {}, nil
	}}
}

func TestMigDelete_Status_OperationRunning(t *testing.T) {
	zonal := new(zonalMigApiMock)
	expectZonalLookup(zonal, migOperation(computepb.Operation_RUNNING))

	result, err := migAttackWith(zonal, nil).Status(context.Background(), startedZonalMigState())

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	zonal.AssertExpectations(t)
	zonal.AssertNotCalled(t, "ListManagedInstances", mock.Anything, mock.Anything)
}

func TestMigDelete_Status_OperationDoneInstancesStillRecreating(t *testing.T) {
	zonal := new(zonalMigApiMock)
	expectZonalLookup(zonal, migOperation(computepb.Operation_DONE))
	expectZonalInstances(zonal, managedInstance("vm-1", "RECREATING", "RUNNING"), managedInstance("vm-2", "NONE", "RUNNING"), managedInstance("vm-3", "NONE", "RUNNING"))
	state := startedZonalMigState()
	created := 0

	result, err := countingMigAttack(zonal, &created).Status(context.Background(), state)

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	assert.True(t, state.Operation.Done)
	assert.False(t, state.Finished)
	assert.Equal(t, 1, created, "one client for both reads")
	zonal.AssertExpectations(t)
}

func TestMigDelete_Status_InstancesRecreated(t *testing.T) {
	zonal := new(zonalMigApiMock)
	// Another instance of the MIG that isn't done doesn't hold up the step.
	expectZonalInstances(zonal, managedInstance("vm-1", "NONE", "RUNNING"), managedInstance("vm-2", "NONE", "RUNNING"), managedInstance("vm-3", "REFRESHING", "RUNNING"))
	state := recreatingZonalMigState()

	result, err := migAttackWith(zonal, nil).Status(context.Background(), state)

	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, zonalMigRecreated, (*result.Messages)[0].Message)
	assert.True(t, state.Finished)
	zonal.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)

	// A later status reads nothing.
	result, err = migAttackWith(zonal, nil).Status(context.Background(), state)
	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Nil(t, result.Messages)
	zonal.AssertExpectations(t)
}

func TestMigDelete_Status_InstanceNotRunningOrMissing(t *testing.T) {
	for name, managed := range map[string][]*computepb.ManagedInstance{
		"missing":     {managedInstance("vm-1", "NONE", "RUNNING")},
		"not running": {managedInstance("vm-1", "NONE", "RUNNING"), managedInstance("vm-2", "NONE", "STAGING")},
	} {
		t.Run(name, func(t *testing.T) {
			zonal := new(zonalMigApiMock)
			expectZonalInstances(zonal, managed...)

			result, err := migAttackWith(zonal, nil).Status(context.Background(), recreatingZonalMigState())

			require.NoError(t, err)
			assert.False(t, result.Completed)
		})
	}
}

func TestMigDelete_Status_RegionalRecreated(t *testing.T) {
	regional := new(regionalMigApiMock)
	regional.On("GetRegionOperation", mock.Anything, mock.MatchedBy(func(req *computepb.GetRegionOperationRequest) bool {
		return req.Project == "proj-a" && req.Region == "europe-west1" && req.Operation == "operation-1"
	})).Return(migOperation(computepb.Operation_DONE), nil).Once()
	regional.On("ListManagedInstances", mock.Anything, mock.MatchedBy(func(req *computepb.ListManagedInstancesRegionInstanceGroupManagersRequest) bool {
		return req.Project == "proj-a" && req.Region == "europe-west1" && req.InstanceGroupManager == "web"
	})).Return([]*computepb.ManagedInstance{managedInstance("vm-1", "NONE", "RUNNING")}, nil).Once()

	result, err := migAttackWith(nil, regional).Status(context.Background(), startedRegionalMigState())

	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, "MIG \"europe-west1/web\" recreated 1 instance(s).", (*result.Messages)[0].Message)
	regional.AssertExpectations(t)
}

func TestMigDelete_Status_Failed(t *testing.T) {
	regional := new(regionalMigApiMock)
	regional.On("GetRegionOperation", mock.Anything, mock.Anything).Return(failedMigOperation(), nil).Once()
	state := startedRegionalMigState()

	result, err := migAttackWith(nil, regional).Status(context.Background(), state)

	assert.Nil(t, result)
	require.Error(t, err)
	var extensionError extension_kit.ExtensionError
	require.ErrorAs(t, err, &extensionError)
	assert.Equal(t, "Recreation of instances in MIG \"europe-west1/web\" failed in GCP (operation \"operation-1\")", extensionError.Title)
	assert.Equal(t, "RESOURCE_NOT_READY: the MIG is being updated", *extensionError.Detail)
	assert.True(t, state.Finished)
	regional.AssertNotCalled(t, "ListManagedInstances", mock.Anything, mock.Anything)
}

func TestMigDelete_Status_ToleratesTransientReadFailures(t *testing.T) {
	zonal := new(zonalMigApiMock)
	zonal.On("GetZoneOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()
	expectZonalLookup(zonal, migOperation(computepb.Operation_DONE))
	zonal.On("ListManagedInstances", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Times(3)
	attack := migAttackWith(zonal, nil)
	state := startedZonalMigState()

	// The operation read fails once: the step goes on.
	result, err := attack.Status(context.Background(), state)
	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Equal(t, 1, state.ReadFailures)

	// The operation read succeeds (reset), then the instance list fails: 1st failure.
	result, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.True(t, state.Operation.Done)
	assert.Equal(t, 1, state.ReadFailures)

	// 2nd failure in a row is tolerated, the 3rd is reported.
	_, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	_, err = attack.Status(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to list the instances of MIG \"europe-west1-a/web\"")
	zonal.AssertExpectations(t)
}

func TestMigDelete_Stop_AlreadyFinished(t *testing.T) {
	zonal := new(zonalMigApiMock)
	state := recreatingZonalMigState()
	state.Finished = true

	result, err := migAttackWith(zonal, nil).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Nil(t, result)
	zonal.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
	zonal.AssertNotCalled(t, "ListManagedInstances", mock.Anything, mock.Anything)
}

func TestMigDelete_Stop_NotStarted(t *testing.T) {
	result, err := migAttackWith(new(zonalMigApiMock), nil).Stop(context.Background(), zonalMigState())

	require.NoError(t, err)
	assert.Nil(t, result)
}

func TestMigDelete_Stop_OperationRunning(t *testing.T) {
	zonal := new(zonalMigApiMock)
	expectZonalLookup(zonal, migOperation(computepb.Operation_RUNNING))

	result, err := migAttackWith(zonal, nil).Stop(context.Background(), startedZonalMigState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Equal(t, "Recreation of instances in MIG \"europe-west1-a/web\" is still running in GCP (operation \"operation-1\"). It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
	zonal.AssertNotCalled(t, "RecreateInstances", mock.Anything, mock.Anything)
}

func TestMigDelete_Stop_InstancesStillRecreating(t *testing.T) {
	zonal := new(zonalMigApiMock)
	expectZonalInstances(zonal, managedInstance("vm-1", "RECREATING", "STOPPING"))

	result, err := migAttackWith(zonal, nil).Stop(context.Background(), recreatingZonalMigState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Equal(t, "Recreation of instances in MIG \"europe-west1-a/web\" is still running in GCP; still being recreated: \"vm-1\" (RECREATING), \"vm-2\" (not listed). It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
	zonal.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
	zonal.AssertNotCalled(t, "RecreateInstances", mock.Anything, mock.Anything)
}

func TestMigDelete_Stop_ReturnsReadFailure(t *testing.T) {
	// Stop doesn't tolerate a failed read: the error makes the agent retry the stop.
	zonal := new(zonalMigApiMock)
	zonal.On("ListManagedInstances", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()

	result, err := migAttackWith(zonal, nil).Stop(context.Background(), recreatingZonalMigState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to list the instances of MIG \"europe-west1-a/web\"")
}

func TestMigDelete_Start_RecordsStartTime(t *testing.T) {
	zonal := new(zonalMigApiMock)
	zonal.On("RecreateInstances", mock.Anything, mock.Anything).Return(migOperation(computepb.Operation_RUNNING), nil)
	state := zonalMigState()

	_, err := migAttackWith(zonal, nil).Start(context.Background(), state)

	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), state.StartedAt, time.Minute)
}

func TestMigDelete_Status_RecreationTimeLimit(t *testing.T) {
	t.Run("instances not running again in time", func(t *testing.T) {
		zonal := new(zonalMigApiMock)
		expectZonalInstances(zonal, managedInstance("vm-1", "NONE", "RUNNING"), managedInstance("vm-2", "VERIFYING", "RUNNING"))
		state := recreatingZonalMigState()
		state.StartedAt = time.Now().Add(-31 * time.Minute)

		result, err := migAttackWith(zonal, nil).Status(context.Background(), state)

		assert.Nil(t, result)
		var extensionError extension_kit.ExtensionError
		require.ErrorAs(t, err, &extensionError)
		assert.Equal(t, "Recreation of 2 instance(s) in MIG \"europe-west1-a/web\" not done after 30 minutes", extensionError.Title)
		assert.Equal(t, "still being recreated: \"vm-2\" (VERIFYING)", *extensionError.Detail)
	})

	t.Run("operation still running with a shortened limit", func(t *testing.T) {
		previous := recreationTimeLimit
		recreationTimeLimit = 2 * time.Minute
		t.Cleanup(func() { recreationTimeLimit = previous })
		zonal := new(zonalMigApiMock)
		expectZonalLookup(zonal, migOperation(computepb.Operation_RUNNING))
		state := startedZonalMigState()
		state.StartedAt = time.Now().Add(-3 * time.Minute)

		_, err := migAttackWith(zonal, nil).Status(context.Background(), state)

		var extensionError extension_kit.ExtensionError
		require.ErrorAs(t, err, &extensionError)
		assert.Equal(t, "Recreation of 2 instance(s) in MIG \"europe-west1-a/web\" not done after 2 minutes", extensionError.Title)
		assert.Equal(t, "operation \"operation-1\" is still running", *extensionError.Detail)
	})

	t.Run("within the limit", func(t *testing.T) {
		zonal := new(zonalMigApiMock)
		expectZonalInstances(zonal, managedInstance("vm-1", "RECREATING", "RUNNING"))
		state := recreatingZonalMigState()
		state.StartedAt = time.Now().Add(-29 * time.Minute)

		result, err := migAttackWith(zonal, nil).Status(context.Background(), state)

		require.NoError(t, err)
		assert.False(t, result.Completed)
	})

	t.Run("done after the limit", func(t *testing.T) {
		zonal := new(zonalMigApiMock)
		expectZonalInstances(zonal, managedInstance("vm-1", "NONE", "RUNNING"), managedInstance("vm-2", "NONE", "RUNNING"))
		state := recreatingZonalMigState()
		state.StartedAt = time.Now().Add(-31 * time.Minute)

		result, err := migAttackWith(zonal, nil).Status(context.Background(), state)

		require.NoError(t, err)
		assert.True(t, result.Completed)
	})
}

func TestMigDelete_Stop_RecreatedMeanwhile(t *testing.T) {
	zonal := new(zonalMigApiMock)
	expectZonalLookup(zonal, migOperation(computepb.Operation_DONE))
	expectZonalInstances(zonal, managedInstance("vm-1", "NONE", "RUNNING"), managedInstance("vm-2", "NONE", "RUNNING"))

	result, err := migAttackWith(zonal, nil).Stop(context.Background(), startedZonalMigState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Info, *(*result.Messages)[0].Level)
	assert.Equal(t, zonalMigRecreated, (*result.Messages)[0].Message)
}

func TestMigDelete_Stop_FailedMeanwhile(t *testing.T) {
	zonal := new(zonalMigApiMock)
	expectZonalLookup(zonal, failedMigOperation())

	result, err := migAttackWith(zonal, nil).Stop(context.Background(), startedZonalMigState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed in GCP")
}

func TestMigDelete_DescribeFollowsOperation(t *testing.T) {
	desc := (&migDeleteInstancesAttack{}).Describe()
	assert.Equal(t, action_kit_api.TimeControlInternal, desc.TimeControl)
	assert.NotNil(t, desc.Status)
	assert.NotNil(t, desc.Stop)
}

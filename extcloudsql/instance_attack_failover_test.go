/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extcloudsql

import (
	"context"
	"errors"
	"testing"

	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/sqladmin/v1"
)

func TestCloudSqlFailover_Prepare_Success(t *testing.T) {
	a := &cloudSqlFailoverAttack{}
	state := CloudSqlFailoverState{}
	req := extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{
			Attributes: map[string][]string{
				"gcp.project.id":                 {"proj-a"},
				"gcp.cloudsql.instance.name":     {"primary"},
				"gcp.cloudsql.availability-type": {"REGIONAL"},
			},
		}),
	})
	res, err := a.Prepare(context.Background(), &state, req)
	require.NoError(t, err)
	assert.Nil(t, res)
	assert.Equal(t, "proj-a", state.ProjectID)
	assert.Equal(t, "primary", state.InstanceName)
}

func TestCloudSqlFailover_Prepare_MissingProjectID(t *testing.T) {
	a := &cloudSqlFailoverAttack{}
	state := CloudSqlFailoverState{}
	req := extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{
			Attributes: map[string][]string{
				"gcp.cloudsql.instance.name":     {"primary"},
				"gcp.cloudsql.availability-type": {"REGIONAL"},
			},
		}),
	})
	_, err := a.Prepare(context.Background(), &state, req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gcp.project.id")
}

func TestCloudSqlFailover_Prepare_NonRegionalRejected(t *testing.T) {
	a := &cloudSqlFailoverAttack{}
	state := CloudSqlFailoverState{}
	req := extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{
			Attributes: map[string][]string{
				"gcp.project.id":                 {"proj-a"},
				"gcp.cloudsql.instance.name":     {"primary"},
				"gcp.cloudsql.availability-type": {"ZONAL"},
			},
		}),
	})
	_, err := a.Prepare(context.Background(), &state, req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "REGIONAL")
}

func TestCloudSqlFailover_Prepare_MissingAvailabilityType(t *testing.T) {
	a := &cloudSqlFailoverAttack{}
	state := CloudSqlFailoverState{}
	req := extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{
			Attributes: map[string][]string{
				"gcp.project.id":             {"proj-a"},
				"gcp.cloudsql.instance.name": {"primary"},
			},
		}),
	})
	_, err := a.Prepare(context.Background(), &state, req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "REGIONAL")
}

func TestCloudSqlFailover_Describe(t *testing.T) {
	a := &cloudSqlFailoverAttack{}
	desc := a.Describe()
	assert.Equal(t, InstanceFailoverActionId, desc.Id)
	assert.Equal(t, TargetIDInstance, desc.TargetSelection.TargetType)
	assert.Equal(t, CloudSqlFailoverState{}, a.NewEmptyState())
}

func TestCloudSqlFailover_NewInstanceFailoverAction(t *testing.T) {
	a := NewInstanceFailoverAction()
	assert.NotNil(t, a)
}

func TestMustHave(t *testing.T) {
	attrs := map[string][]string{
		"present": {"value"},
		"empty":   {},
	}
	assert.Equal(t, "value", mustHave(attrs, "present"))
	assert.Equal(t, "", mustHave(attrs, "missing"))
	assert.Equal(t, "", mustHave(attrs, "empty"))
}

type cloudSqlApiMock struct {
	mock.Mock
}

func (m *cloudSqlApiMock) GetInstance(_ context.Context, project, instance string) (*sqladmin.DatabaseInstance, error) {
	args := m.Called(project, instance)
	inst, _ := args.Get(0).(*sqladmin.DatabaseInstance)
	return inst, args.Error(1)
}

func (m *cloudSqlApiMock) Failover(_ context.Context, project, instance string, request *sqladmin.InstancesFailoverRequest) (*sqladmin.Operation, error) {
	args := m.Called(project, instance, request)
	op, _ := args.Get(0).(*sqladmin.Operation)
	return op, args.Error(1)
}

func (m *cloudSqlApiMock) GetOperation(_ context.Context, project, operation string) (*sqladmin.Operation, error) {
	args := m.Called(project, operation)
	op, _ := args.Get(0).(*sqladmin.Operation)
	return op, args.Error(1)
}

func sqlAttackWith(api *cloudSqlApiMock) *cloudSqlFailoverAttack {
	return &cloudSqlFailoverAttack{clientProvider: func(ctx context.Context, projectID string) (cloudSqlApi, error) {
		return api, nil
	}}
}

func failedSqlOperation() *sqladmin.Operation {
	return &sqladmin.Operation{Name: "op-1", Status: "DONE", Error: &sqladmin.OperationErrors{Errors: []*sqladmin.OperationError{
		{Code: "INTERNAL_ERROR", Message: "failover failed"},
	}}}
}

func expectFailover(api *cloudSqlApiMock, op *sqladmin.Operation) {
	api.On("GetInstance", "proj-a", "primary").Return(&sqladmin.DatabaseInstance{Settings: &sqladmin.Settings{SettingsVersion: 7}}, nil)
	api.On("Failover", "proj-a", "primary", mock.MatchedBy(func(req *sqladmin.InstancesFailoverRequest) bool {
		return req.FailoverContext.SettingsVersion == 7
	})).Return(op, nil)
}

func TestCloudSqlFailover_Start(t *testing.T) {
	// Given
	api := new(cloudSqlApiMock)
	expectFailover(api, &sqladmin.Operation{Name: "op-1", Status: "PENDING"})
	state := &CloudSqlFailoverState{ProjectID: "proj-a", InstanceName: "primary"}

	// When
	result, err := sqlAttackWith(api).Start(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.Equal(t, "Failover of Cloud SQL instance \"primary\" requested; waiting for GCP to complete it.", (*result.Messages)[0].Message)
	assert.Equal(t, "op-1", state.OperationName)
	assert.False(t, state.OperationDone)
	api.AssertExpectations(t)
}

func TestCloudSqlFailover_Start_OperationAlreadyDone(t *testing.T) {
	api := new(cloudSqlApiMock)
	expectFailover(api, &sqladmin.Operation{Name: "op-1", Status: "DONE"})
	state := &CloudSqlFailoverState{ProjectID: "proj-a", InstanceName: "primary"}

	result, err := sqlAttackWith(api).Start(context.Background(), state)

	require.NoError(t, err)
	assert.Equal(t, "Cloud SQL instance \"primary\" failed over to its standby.", (*result.Messages)[0].Message)
	assert.True(t, state.OperationDone)
}

func TestCloudSqlFailover_Start_OperationAlreadyFailed(t *testing.T) {
	api := new(cloudSqlApiMock)
	expectFailover(api, failedSqlOperation())

	result, err := sqlAttackWith(api).Start(context.Background(), &CloudSqlFailoverState{ProjectID: "proj-a", InstanceName: "primary"})

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Equal(t, "Failover of Cloud SQL instance \"primary\" failed in GCP (operation \"op-1\"): INTERNAL_ERROR: failover failed", err.Error())
}

func TestCloudSqlFailover_Start_RequestFails(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetInstance", "proj-a", "primary").Return(&sqladmin.DatabaseInstance{Settings: &sqladmin.Settings{SettingsVersion: 7}}, nil)
	api.On("Failover", "proj-a", "primary", mock.Anything).Return(nil, errors.New("denied"))

	_, err := sqlAttackWith(api).Start(context.Background(), &CloudSqlFailoverState{ProjectID: "proj-a", InstanceName: "primary"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to trigger Cloud SQL failover for primary")
}

func startedSqlState() *CloudSqlFailoverState {
	return &CloudSqlFailoverState{ProjectID: "proj-a", InstanceName: "primary", OperationName: "op-1"}
}

func TestCloudSqlFailover_Status_Running(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(&sqladmin.Operation{Name: "op-1", Status: "RUNNING"}, nil).Once()

	result, err := sqlAttackWith(api).Status(context.Background(), startedSqlState())

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	api.AssertExpectations(t)
}

func TestCloudSqlFailover_Status_Done(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(&sqladmin.Operation{Name: "op-1", Status: "DONE"}, nil).Once()
	state := startedSqlState()

	result, err := sqlAttackWith(api).Status(context.Background(), state)

	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, "Cloud SQL instance \"primary\" failed over to its standby.", (*result.Messages)[0].Message)
	assert.True(t, state.OperationDone)

	// A later status doesn't look the operation up again.
	result, err = sqlAttackWith(api).Status(context.Background(), state)
	require.NoError(t, err)
	assert.True(t, result.Completed)
	api.AssertExpectations(t)
}

func TestCloudSqlFailover_Status_Failed(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(failedSqlOperation(), nil).Once()

	result, err := sqlAttackWith(api).Status(context.Background(), startedSqlState())

	assert.Nil(t, result)
	require.Error(t, err)
	var extensionError extension_kit.ExtensionError
	require.ErrorAs(t, err, &extensionError)
	assert.Equal(t, "Failover of Cloud SQL instance \"primary\" failed in GCP (operation \"op-1\")", extensionError.Title)
	assert.Equal(t, "INTERNAL_ERROR: failover failed", *extensionError.Detail)
}

func TestCloudSqlFailover_Status_ToleratesTransientLookupFailures(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(nil, errors.New("unavailable")).Twice()
	api.On("GetOperation", "proj-a", "op-1").Return(&sqladmin.Operation{Name: "op-1", Status: "RUNNING"}, nil).Once()
	api.On("GetOperation", "proj-a", "op-1").Return(nil, errors.New("unavailable")).Times(3)
	attack := sqlAttackWith(api)
	state := startedSqlState()

	for i := 1; i <= 2; i++ {
		result, err := attack.Status(context.Background(), state)
		require.NoError(t, err)
		assert.False(t, result.Completed)
		assert.Equal(t, i, state.ReadFailures)
	}
	_, err := attack.Status(context.Background(), state)
	require.NoError(t, err)
	assert.Equal(t, 0, state.ReadFailures)

	_, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	_, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	_, err = attack.Status(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to check operation \"op-1\" of Cloud SQL instance \"primary\"")
	api.AssertExpectations(t)
}

func TestCloudSqlFailover_Stop_ReturnsLookupFailure(t *testing.T) {
	// Stop doesn't tolerate a failed lookup: the error makes the agent retry the stop.
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(nil, errors.New("unavailable")).Once()

	result, err := sqlAttackWith(api).Stop(context.Background(), startedSqlState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to check operation \"op-1\" of Cloud SQL instance \"primary\"")
}

func TestCloudSqlFailover_Stop_AlreadyDone(t *testing.T) {
	api := new(cloudSqlApiMock)
	state := startedSqlState()
	state.OperationDone = true

	result, err := sqlAttackWith(api).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Nil(t, result)
	api.AssertNotCalled(t, "GetOperation", mock.Anything, mock.Anything)
}

func TestCloudSqlFailover_Stop_Running(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(&sqladmin.Operation{Name: "op-1", Status: "RUNNING"}, nil).Once()

	result, err := sqlAttackWith(api).Stop(context.Background(), startedSqlState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Equal(t, "Failover of Cloud SQL instance \"primary\" is still running in GCP (operation \"op-1\"). It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
}

func TestCloudSqlFailover_Stop_DoneMeanwhile(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(&sqladmin.Operation{Name: "op-1", Status: "DONE"}, nil).Once()

	result, err := sqlAttackWith(api).Stop(context.Background(), startedSqlState())

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Info, *(*result.Messages)[0].Level)
	assert.Equal(t, "Cloud SQL instance \"primary\" failed over to its standby.", (*result.Messages)[0].Message)
}

func TestCloudSqlFailover_Stop_FailedMeanwhile(t *testing.T) {
	api := new(cloudSqlApiMock)
	api.On("GetOperation", "proj-a", "op-1").Return(failedSqlOperation(), nil).Once()

	result, err := sqlAttackWith(api).Stop(context.Background(), startedSqlState())

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed in GCP (operation \"op-1\")")
}

func TestCloudSqlFailover_DescribeFollowsOperation(t *testing.T) {
	desc := (&cloudSqlFailoverAttack{}).Describe()
	assert.Equal(t, action_kit_api.TimeControlInternal, desc.TimeControl)
	assert.NotNil(t, desc.Status)
	assert.NotNil(t, desc.Stop)
}

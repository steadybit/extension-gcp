package extvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestGcpVirtualMachineStateAction_Prepare(t *testing.T) {
	action := virtualMachineStateAction{}

	tests := []struct {
		name        string
		requestBody action_kit_api.PrepareActionRequestBody
		wantedError error
		wantedState *VirtualMachineStateChangeState
	}{
		{
			name: "Should return config",
			requestBody: extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
				Config: map[string]any{
					"action": "stop",
				},
				Target: new(action_kit_api.Target{
					Attributes: map[string][]string{
						"gcp-vm.name":    {"my-vm"},
						"gcp.project.id": {"42"},
						"gcp.zone":       {"us-central1-a	"},
					},
				}),
			}),

			wantedState: &VirtualMachineStateChangeState{
				VmName:    "my-vm",
				Action:    "stop",
				ProjectId: "42",
				Zone:      "us-central1-a	",
			},
		},
		{
			name: "Should return error if project id is missing",
			requestBody: extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
				Config: map[string]any{
					"action": "stop",
				},
				Target: new(action_kit_api.Target{
					Attributes: map[string][]string{
						"gcp-vm.name": {"my-vm"},
						"gcp.zone":    {"us-central1-a	"},
					},
				}),
			}),
			wantedError: extension_kit.ToError("Target is missing the \"gcp.project.id\" attribute", nil),
		},
		{
			name: "Should return error if vm name is missing",
			requestBody: extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
				Config: map[string]any{
					"action": "stop",
				},
				Target: new(action_kit_api.Target{
					Attributes: map[string][]string{
						"gcp.project.id": {"42"},
						"gcp.zone":       {"us-central1-a	"},
					},
				}),
			}),
			wantedError: extension_kit.ToError("Target is missing the \"gcp-vm.name\" attribute", nil),
		},
		{
			name: "Should return error if zone is missing",
			requestBody: extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
				Config: map[string]any{
					"action": "stop",
				},
				Target: new(action_kit_api.Target{
					Attributes: map[string][]string{
						"gcp-vm.name":    {"my-vm"},
						"gcp.project.id": {"42"},
					},
				}),
			}),
			wantedError: extension_kit.ToError("Target is missing the \"gcp.zone\" attribute", nil),
		},
		{
			name: "Should return error if action is missing",
			requestBody: extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
				Config: map[string]any{},
				Target: new(action_kit_api.Target{
					Attributes: map[string][]string{
						"gcp-vm.name":    {"my-vm"},
						"gcp.project.id": {"42"},
						"gcp.zone":       {"us-central1-a	"},
					},
				}),
			}),
			wantedError: extension_kit.ToError("Missing attack action parameter", nil),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			//Given
			state := action.NewEmptyState()
			request := tt.requestBody
			//When
			_, err := action.Prepare(context.Background(), &state, request)

			//Then
			if tt.wantedError != nil {
				assert.EqualError(t, err, tt.wantedError.Error())
			}
			if tt.wantedState != nil {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantedState.Zone, state.Zone)
				assert.Equal(t, tt.wantedState.VmName, state.VmName)
				assert.Equal(t, tt.wantedState.ProjectId, state.ProjectId)
				assert.EqualValues(t, tt.wantedState.Action, state.Action)
			}
		})
	}
}

type gcpClientApiMock struct {
	mock.Mock
}

func (m *gcpClientApiMock) operation(args mock.Arguments) (*computepb.Operation, error) {
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func (m *gcpClientApiMock) Delete(ctx context.Context, req *computepb.DeleteInstanceRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	return m.operation(m.Called(ctx, req))
}

func (m *gcpClientApiMock) Stop(ctx context.Context, req *computepb.StopInstanceRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	return m.operation(m.Called(ctx, req))
}

func (m *gcpClientApiMock) Reset(ctx context.Context, req *computepb.ResetInstanceRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	return m.operation(m.Called(ctx, req))
}

func (m *gcpClientApiMock) Suspend(ctx context.Context, req *computepb.SuspendInstanceRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	return m.operation(m.Called(ctx, req))
}

func (m *gcpClientApiMock) Start(ctx context.Context, req *computepb.StartInstanceRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	return m.operation(m.Called(ctx, req))
}

func (m *gcpClientApiMock) GetZoneOperation(ctx context.Context, req *computepb.GetZoneOperationRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	return m.operation(m.Called(ctx, req))
}

func runningOperation() *computepb.Operation {
	return &computepb.Operation{Name: new("operation-1"), Status: computepb.Operation_RUNNING.Enum()}
}

func doneOperation() *computepb.Operation {
	return &computepb.Operation{Name: new("operation-1"), Status: computepb.Operation_DONE.Enum()}
}

func failedOperation() *computepb.Operation {
	op := doneOperation()
	op.Error = &computepb.Error{Errors: []*computepb.Errors{{Code: new("ZONE_RESOURCE_POOL_EXHAUSTED"), Message: new("not enough resources")}}}
	return op
}

func vmActionWith(api *gcpClientApiMock) *virtualMachineStateAction {
	return &virtualMachineStateAction{clientProvider: func(ctx context.Context, projectID string) (virtualMachineStateChangeApi, func(), error) {
		return api, func() {}, nil
	}}
}

func vmState(action string) *VirtualMachineStateChangeState {
	return &VirtualMachineStateChangeState{
		ProjectId: "42",
		VmName:    "my-vm",
		Zone:      "us-central1-a",
		Action:    action,
	}
}

func matchesVm(t *testing.T) func(project, zone, instance string) bool {
	return func(project, zone, instance string) bool {
		require.Equal(t, "42", project)
		require.Equal(t, "us-central1-a", zone)
		require.Equal(t, "my-vm", instance)
		return true
	}
}

func TestGcpVirtualMachineStateAction_StartRequestsEachStateChange(t *testing.T) {
	tests := []struct {
		action  string
		method  string
		matcher func(t *testing.T) any
		message string
	}{
		{"reset", "Reset", func(t *testing.T) any {
			return mock.MatchedBy(func(req *computepb.ResetInstanceRequest) bool {
				return matchesVm(t)(req.Project, req.Zone, req.Instance)
			})
		}, "Reset of instance \"my-vm\" requested; waiting for GCP to complete it."},
		{"stop", "Stop", func(t *testing.T) any {
			return mock.MatchedBy(func(req *computepb.StopInstanceRequest) bool {
				return matchesVm(t)(req.Project, req.Zone, req.Instance)
			})
		}, "Stop of instance \"my-vm\" requested; waiting for GCP to complete it."},
		{"delete", "Delete", func(t *testing.T) any {
			return mock.MatchedBy(func(req *computepb.DeleteInstanceRequest) bool {
				return matchesVm(t)(req.Project, req.Zone, req.Instance)
			})
		}, "Deletion of instance \"my-vm\" requested; waiting for GCP to complete it."},
		{"suspend", "Suspend", func(t *testing.T) any {
			return mock.MatchedBy(func(req *computepb.SuspendInstanceRequest) bool {
				return matchesVm(t)(req.Project, req.Zone, req.Instance)
			})
		}, "Suspension of instance \"my-vm\" requested; waiting for GCP to complete it."},
		{"start", "Start", func(t *testing.T) any {
			return mock.MatchedBy(func(req *computepb.StartInstanceRequest) bool {
				return matchesVm(t)(req.Project, req.Zone, req.Instance)
			})
		}, "Start of instance \"my-vm\" requested; waiting for GCP to complete it."},
	}
	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			// Given
			api := new(gcpClientApiMock)
			api.On(tt.method, mock.Anything, tt.matcher(t)).Return(runningOperation(), nil)
			action := vmActionWith(api)
			state := vmState(tt.action)

			// When
			result, err := action.Start(context.Background(), state)

			// Then
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Len(t, *result.Messages, 1)
			assert.Equal(t, tt.message, (*result.Messages)[0].Message)
			assert.Equal(t, utils.ComputeOperation{Name: "operation-1", Project: "42", Zone: "us-central1-a"}, state.Operation)
			api.AssertExpectations(t)
		})
	}
}

func TestGcpVirtualMachineStateAction_StartWithOperationAlreadyDone(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	api.On("Stop", mock.Anything, mock.Anything).Return(doneOperation(), nil)
	action := vmActionWith(api)
	state := vmState("stop")

	// When
	result, err := action.Start(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.Equal(t, "Instance \"my-vm\" stopped.", (*result.Messages)[0].Message)
	assert.True(t, state.Operation.Done)

	status, err := action.Status(context.Background(), state)
	require.NoError(t, err)
	assert.True(t, status.Completed)
	assert.Nil(t, status.Messages)
	api.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
}

func TestGcpVirtualMachineStateAction_StartWithOperationAlreadyFailed(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	api.On("Delete", mock.Anything, mock.Anything).Return(failedOperation(), nil)
	action := vmActionWith(api)

	// When
	result, err := action.Start(context.Background(), vmState("delete"))

	// Then
	assert.Nil(t, result)
	require.Error(t, err)
	assert.Equal(t, "Deletion of instance \"my-vm\" failed in GCP (operation \"operation-1\"): ZONE_RESOURCE_POOL_EXHAUSTED: not enough resources", err.Error())
}

func TestGcpVirtualMachineStateAction_StartWithUnknownAction(t *testing.T) {
	_, err := vmActionWith(new(gcpClientApiMock)).Start(context.Background(), vmState("explode"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Unknown state change attack \"explode\"")
}

func startedVmState(action string) *VirtualMachineStateChangeState {
	state := vmState(action)
	state.Operation = utils.ComputeOperation{Name: "operation-1", Project: "42", Zone: "us-central1-a"}
	return state
}

func expectOperationLookup(api *gcpClientApiMock, op *computepb.Operation, err error) {
	api.On("GetZoneOperation", mock.Anything, mock.MatchedBy(func(req *computepb.GetZoneOperationRequest) bool {
		return req.Project == "42" && req.Zone == "us-central1-a" && req.Operation == "operation-1"
	})).Return(op, err).Once()
}

func TestGcpVirtualMachineStateAction_StatusWhileRunning(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	expectOperationLookup(api, runningOperation(), nil)
	state := startedVmState("reset")

	// When
	result, err := vmActionWith(api).Status(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	assert.False(t, state.Operation.Done)
	api.AssertExpectations(t)
}

func TestGcpVirtualMachineStateAction_StatusWhenDone(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	expectOperationLookup(api, doneOperation(), nil)
	state := startedVmState("reset")

	// When
	result, err := vmActionWith(api).Status(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, "Instance \"my-vm\" reset.", (*result.Messages)[0].Message)
	assert.Equal(t, action_kit_api.Info, *(*result.Messages)[0].Level)
	assert.True(t, state.Operation.Done)
	api.AssertExpectations(t)
}

func TestGcpVirtualMachineStateAction_StatusWhenFailed(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	expectOperationLookup(api, failedOperation(), nil)
	state := startedVmState("suspend")

	// When
	result, err := vmActionWith(api).Status(context.Background(), state)

	// Then
	assert.Nil(t, result)
	require.Error(t, err)
	var extensionError extension_kit.ExtensionError
	require.ErrorAs(t, err, &extensionError)
	assert.Equal(t, "Suspension of instance \"my-vm\" failed in GCP (operation \"operation-1\")", extensionError.Title)
	assert.Equal(t, "ZONE_RESOURCE_POOL_EXHAUSTED: not enough resources", *extensionError.Detail)
	assert.True(t, state.Operation.Done)
}

func TestGcpVirtualMachineStateAction_StatusToleratesTransientLookupFailures(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	api.On("GetZoneOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Twice()
	expectOperationLookup(api, runningOperation(), nil)
	api.On("GetZoneOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Times(3)
	action := vmActionWith(api)
	state := startedVmState("reset")

	// When two lookups fail in a row, the step goes on.
	for i := 1; i <= 2; i++ {
		result, err := action.Status(context.Background(), state)
		require.NoError(t, err)
		assert.False(t, result.Completed)
		assert.Equal(t, i, state.ReadFailures)
	}

	// A successful lookup resets the count.
	result, err := action.Status(context.Background(), state)
	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Equal(t, 0, state.ReadFailures)

	// The third failure in a row is reported.
	_, err = action.Status(context.Background(), state)
	require.NoError(t, err)
	_, err = action.Status(context.Background(), state)
	require.NoError(t, err)
	_, err = action.Status(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to check operation \"operation-1\" of instance \"my-vm\"")
	api.AssertExpectations(t)
}

func TestGcpVirtualMachineStateAction_StopTreatsLookupFailureAsRunning(t *testing.T) {
	api := new(gcpClientApiMock)
	api.On("GetZoneOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()

	result, err := vmActionWith(api).Stop(context.Background(), startedVmState("stop"))

	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Contains(t, (*result.Messages)[0].Message, "is still running in GCP")
}

func TestGcpVirtualMachineStateAction_StopReportsThirdLookupFailure(t *testing.T) {
	api := new(gcpClientApiMock)
	api.On("GetZoneOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()
	state := startedVmState("stop")
	state.ReadFailures = 2

	_, err := vmActionWith(api).Stop(context.Background(), state)

	require.Error(t, err)
}

func TestGcpVirtualMachineStateAction_StopWhenAlreadyDone(t *testing.T) {
	api := new(gcpClientApiMock)
	state := startedVmState("stop")
	state.Operation.Done = true

	result, err := vmActionWith(api).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Nil(t, result)
	api.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
}

func TestGcpVirtualMachineStateAction_StopWithoutOperation(t *testing.T) {
	api := new(gcpClientApiMock)

	result, err := vmActionWith(api).Stop(context.Background(), vmState("stop"))

	require.NoError(t, err)
	assert.Nil(t, result)
	api.AssertNotCalled(t, "GetZoneOperation", mock.Anything, mock.Anything)
}

func TestGcpVirtualMachineStateAction_StopWhileRunning(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	expectOperationLookup(api, runningOperation(), nil)

	// When
	result, err := vmActionWith(api).Stop(context.Background(), startedVmState("delete"))

	// Then
	require.NoError(t, err)
	require.Len(t, *result.Messages, 1)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Equal(t, "Deletion of instance \"my-vm\" is still running in GCP (operation \"operation-1\"). It can't be cancelled and continues after the step.", (*result.Messages)[0].Message)
	api.AssertNotCalled(t, "Start", mock.Anything, mock.Anything)
}

func TestGcpVirtualMachineStateAction_StopWhenDoneMeanwhile(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	expectOperationLookup(api, doneOperation(), nil)
	state := startedVmState("stop")

	// When
	result, err := vmActionWith(api).Stop(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.Equal(t, "Instance \"my-vm\" stopped.", (*result.Messages)[0].Message)
	assert.True(t, state.Operation.Done)
}

func TestGcpVirtualMachineStateAction_StopWhenFailedMeanwhile(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	expectOperationLookup(api, failedOperation(), nil)

	// When
	result, err := vmActionWith(api).Stop(context.Background(), startedVmState("stop"))

	// Then
	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Stop of instance \"my-vm\" failed in GCP (operation \"operation-1\")")
}

func TestGcpVirtualMachineStateAction_Describe(t *testing.T) {
	desc := (&virtualMachineStateAction{}).Describe()
	assert.Equal(t, action_kit_api.TimeControlInternal, desc.TimeControl)
	assert.NotNil(t, desc.Status)
	assert.NotNil(t, desc.Stop)
}

func TestStartVirtualMachineStateChangeForwardsError(t *testing.T) {
	// Given
	api := new(gcpClientApiMock)
	api.On("Stop", mock.Anything, mock.MatchedBy(func(req *computepb.StopInstanceRequest) bool {
		require.Equal(t, "42", req.Project)
		require.Equal(t, "us-central1-a", req.Zone)
		require.Equal(t, "my-vm", req.Instance)
		return true
	})).Return(nil, errors.New("expected"))
	action := vmActionWith(api)

	// When
	result, err := action.Start(context.Background(), vmState("stop"))

	// Then
	assert.Error(t, err, "Failed to execute state change attack")
	assert.Nil(t, result)

	api.AssertExpectations(t)
}

func TestStartVirtualMachineStateChangeLogsFailure(t *testing.T) {
	// Given
	var logs bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&logs)
	t.Cleanup(func() { log.Logger = previous })

	api := new(gcpClientApiMock)
	api.On("Start", mock.Anything, mock.Anything).Return(nil, context.DeadlineExceeded)
	action := vmActionWith(api)

	// When
	_, err := action.Start(context.Background(), vmState("start"))

	// Then
	require.Error(t, err)
	var entry map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
	assert.Equal(t, "error", entry["level"])
	assert.Equal(t, "context deadline exceeded", entry["error"])
	assert.Equal(t, "start", entry["action"])
	assert.Equal(t, "my-vm", entry["vm"])
	assert.Equal(t, "us-central1-a", entry["zone"])
	assert.Equal(t, "42", entry["project"])
	assert.Contains(t, entry, "duration")
}

func TestStartVirtualMachineStateChangeClosesClient(t *testing.T) {
	for _, failure := range []error{nil, errors.New("expected")} {
		// Given
		api := new(gcpClientApiMock)
		var op *computepb.Operation
		if failure == nil {
			op = runningOperation()
		}
		api.On("Start", mock.Anything, mock.Anything).Return(op, failure)
		closed := 0
		action := virtualMachineStateAction{clientProvider: func(ctx context.Context, projectID string) (virtualMachineStateChangeApi, func(), error) {
			return api, func() { closed++ }, nil
		}}

		// When
		_, _ = action.Start(context.Background(), vmState("start"))

		// Then
		assert.Equal(t, 1, closed, "client closed once when the call returns %v", failure)
	}
}

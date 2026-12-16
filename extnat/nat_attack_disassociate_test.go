/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extnat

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
	"google.golang.org/protobuf/proto"
)

func natPrepareReq(attrs map[string][]string) action_kit_api.PrepareActionRequestBody {
	return extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{Attributes: attrs}),
	})
}

var validNatAttrs = map[string][]string{
	"gcp.project.id":       {"proj-a"},
	"gcp.cloud-nat.region": {"europe-west1"},
	"gcp.cloud-nat.router": {"main-router"},
	"gcp.cloud-nat.name":   {"main-nat"},
}

func TestNatDisassociate_Prepare_MissingRequiredAttr(t *testing.T) {
	for _, drop := range []string{"gcp.project.id", "gcp.cloud-nat.region", "gcp.cloud-nat.router", "gcp.cloud-nat.name"} {
		attrs := map[string][]string{}
		for k, v := range validNatAttrs {
			if k != drop {
				attrs[k] = v
			}
		}
		a := &cloudNatDisassociateAttack{}
		state := CloudNatDisassociateState{}
		_, err := a.Prepare(context.Background(), &state, natPrepareReq(attrs))
		require.Error(t, err, "dropping %s should fail Prepare", drop)
		assert.Contains(t, err.Error(), "missing")
	}
}

func TestNatDisassociate_Describe(t *testing.T) {
	a := &cloudNatDisassociateAttack{}
	desc := a.Describe()
	assert.Equal(t, CloudNatDisassociateActionId, desc.Id)
	assert.Equal(t, TargetIDCloudNat, desc.TargetSelection.TargetType)
	assert.NotNil(t, desc.Stop)
	assert.Equal(t, CloudNatDisassociateState{}, a.NewEmptyState())
}

func TestNatDisassociate_NewAction(t *testing.T) {
	a := NewCloudNatDisassociateAction()
	assert.NotNil(t, a)
}

func TestFindNat_Found(t *testing.T) {
	target := &computepb.RouterNat{
		Name: ptr("target-nat"),
		Subnetworks: []*computepb.RouterNatSubnetworkToNat{
			{Name: ptr("subnet-a"), SourceIpRangesToNat: []string{"ALL_IP_RANGES"}},
			{Name: ptr("subnet-b"), SecondaryIpRangeNames: []string{"secondary-1"}},
		},
	}
	router := &computepb.Router{
		Nats: []*computepb.RouterNat{
			{Name: ptr("other-nat"), Subnetworks: []*computepb.RouterNatSubnetworkToNat{{Name: ptr("other-subnet")}}},
			target,
		},
	}
	nat := findNat(router, "target-nat")
	require.NotNil(t, nat)
	assert.Equal(t, "target-nat", nat.GetName())
	assert.Len(t, nat.GetSubnetworks(), 2)
}

func TestFindNat_NotFound(t *testing.T) {
	router := &computepb.Router{
		Nats: []*computepb.RouterNat{{Name: ptr("other-nat")}},
	}
	assert.Nil(t, findNat(router, "missing"))
}

func TestPopulatePrepareTarget(t *testing.T) {
	// Success
	state := &CloudNatDisassociateState{}
	err := populatePrepareTarget(state, natPrepareReq(validNatAttrs))
	require.NoError(t, err)
	assert.Equal(t, "proj-a", state.ProjectID)
	assert.Equal(t, "main-nat", state.NatName)

	// Missing attribute fails.
	err = populatePrepareTarget(&CloudNatDisassociateState{}, natPrepareReq(map[string][]string{"gcp.project.id": {"p"}}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
}

// TestNatSnapshotRoundTrip verifies proto.Marshal → proto.Unmarshal round-trips
// preserve every NAT field the attack cares about — otherwise Stop would
// restore a subtly-different NAT than Prepare captured.
func TestNatSnapshotRoundTrip(t *testing.T) {
	original := &computepb.RouterNat{
		Name:                          ptr("prod-nat"),
		SourceSubnetworkIpRangesToNat: ptr("LIST_OF_SUBNETWORKS"),
		NatIpAllocateOption:           ptr("MANUAL_ONLY"),
		NatIps:                        []string{"projects/p/regions/r/addresses/nat-ip-1"},
		Subnetworks: []*computepb.RouterNatSubnetworkToNat{
			{Name: ptr("subnet-a"), SourceIpRangesToNat: []string{"ALL_IP_RANGES"}},
			{Name: ptr("subnet-b"), SecondaryIpRangeNames: []string{"secondary-1"}},
		},
		MinPortsPerVm: ptrI32(64),
		LogConfig:     &computepb.RouterNatLogConfig{Enable: ptrBool(true)},
	}

	blob, err := proto.Marshal(original)
	require.NoError(t, err)
	require.NotEmpty(t, blob)

	restored := &computepb.RouterNat{}
	require.NoError(t, proto.Unmarshal(blob, restored))

	// proto.Equal ignores nil vs empty-slice subtleties and does the deep
	// comparison we actually care about.
	assert.True(t, proto.Equal(original, restored), "restored NAT differs from original")
	// Belt-and-suspenders spot checks in case proto.Equal is too lenient.
	assert.Equal(t, "prod-nat", restored.GetName())
	assert.Equal(t, "LIST_OF_SUBNETWORKS", restored.GetSourceSubnetworkIpRangesToNat())
	assert.Len(t, restored.GetSubnetworks(), 2)
	assert.Equal(t, "subnet-a", restored.GetSubnetworks()[0].GetName())
	assert.Equal(t, int32(64), restored.GetMinPortsPerVm())
}

func ptrBool(b bool) *bool { return &b }

type routersApiMock struct {
	mock.Mock
}

func (m *routersApiMock) Get(ctx context.Context, req *computepb.GetRouterRequest, _ ...gax.CallOption) (*computepb.Router, error) {
	args := m.Called(ctx, req)
	router, _ := args.Get(0).(*computepb.Router)
	return router, args.Error(1)
}

func (m *routersApiMock) Patch(ctx context.Context, req *computepb.PatchRouterRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func (m *routersApiMock) GetRegionOperation(ctx context.Context, req *computepb.GetRegionOperationRequest, _ ...gax.CallOption) (*computepb.Operation, error) {
	args := m.Called(ctx, req)
	op, _ := args.Get(0).(*computepb.Operation)
	return op, args.Error(1)
}

func natAttackWith(api *routersApiMock) *cloudNatDisassociateAttack {
	return &cloudNatDisassociateAttack{
		clientProvider: func(ctx context.Context, projectID string) (routersApi, func(), error) {
			return api, func() {}, nil
		},
		restoreWait:  200 * time.Millisecond,
		pollInterval: 10 * time.Millisecond,
	}
}

func natOperation(name string, status computepb.Operation_Status) *computepb.Operation {
	return &computepb.Operation{Name: ptr(name), Status: status.Enum()}
}

func failedNatOperation(name string) *computepb.Operation {
	op := natOperation(name, computepb.Operation_DONE)
	op.Error = &computepb.Error{Errors: []*computepb.Errors{{Code: ptr("RESOURCE_NOT_READY"), Message: ptr("the router is being updated")}}}
	return op
}

func natState(t *testing.T) *CloudNatDisassociateState {
	blob, err := proto.Marshal(&computepb.RouterNat{Name: ptr("main-nat"), SourceSubnetworkIpRangesToNat: ptr("ALL_SUBNETWORKS_ALL_IP_RANGES")})
	require.NoError(t, err)
	return &CloudNatDisassociateState{
		ProjectID:   "proj-a",
		Region:      "europe-west1",
		RouterName:  "main-router",
		NatName:     "main-nat",
		NatSnapshot: blob,
		SourceMode:  "ALL_SUBNETWORKS_ALL_IP_RANGES",
	}
}

func routerWith(natNames ...string) *computepb.Router {
	router := &computepb.Router{Name: ptr("main-router")}
	for _, name := range natNames {
		router.Nats = append(router.Nats, &computepb.RouterNat{Name: ptr(name)})
	}
	return router
}

func expectRouter(api *routersApiMock, router *computepb.Router) {
	api.On("Get", mock.Anything, mock.MatchedBy(func(req *computepb.GetRouterRequest) bool {
		return req.Project == "proj-a" && req.Region == "europe-west1" && req.Router == "main-router"
	})).Return(router, nil).Once()
}

func natNames(router *computepb.Router) []string {
	names := make([]string, 0, len(router.GetNats()))
	for _, nat := range router.GetNats() {
		names = append(names, nat.GetName())
	}
	return names
}

func expectPatch(api *routersApiMock, wantNats []string, op *computepb.Operation) {
	api.On("Patch", mock.Anything, mock.MatchedBy(func(req *computepb.PatchRouterRequest) bool {
		return req.Project == "proj-a" && req.Region == "europe-west1" && req.Router == "main-router" &&
			assert.ObjectsAreEqual(wantNats, natNames(req.RouterResource))
	})).Return(op, nil).Once()
}

func expectNatLookup(api *routersApiMock, op *computepb.Operation) {
	api.On("GetRegionOperation", mock.Anything, mock.MatchedBy(func(req *computepb.GetRegionOperationRequest) bool {
		return req.Project == "proj-a" && req.Region == "europe-west1" && req.Operation == op.GetName()
	})).Return(op, nil).Once()
}

func TestNatDisassociate_Start(t *testing.T) {
	// Given
	api := new(routersApiMock)
	expectRouter(api, routerWith("other-nat", "main-nat"))
	expectPatch(api, []string{"other-nat"}, natOperation("op-remove", computepb.Operation_RUNNING))
	state := natState(t)

	// When
	result, err := natAttackWith(api).Start(context.Background(), state)

	// Then
	require.NoError(t, err)
	assert.Equal(t, "Removal of Cloud NAT \"main-router/main-nat\" (NATs every subnetwork in the region) requested; the fault is active once GCP has completed it.", (*result.Messages)[0].Message)
	assert.Equal(t, utils.ComputeOperation{Name: "op-remove", Project: "proj-a", Region: "europe-west1"}, state.RemovalOperation)
	api.AssertExpectations(t)
}

func TestNatDisassociate_Start_OperationAlreadyDone(t *testing.T) {
	api := new(routersApiMock)
	expectRouter(api, routerWith("main-nat"))
	expectPatch(api, []string{}, natOperation("op-remove", computepb.Operation_DONE))
	state := natState(t)

	result, err := natAttackWith(api).Start(context.Background(), state)

	require.NoError(t, err)
	assert.Equal(t, "Cloud NAT \"main-router/main-nat\" removed (NATs every subnetwork in the region); VMs in its subnetworks have no NAT egress until the NAT is restored.", (*result.Messages)[0].Message)
	assert.True(t, state.RemovalOperation.Done)
}

func TestNatDisassociate_Start_OperationAlreadyFailed(t *testing.T) {
	api := new(routersApiMock)
	expectRouter(api, routerWith("main-nat"))
	expectPatch(api, []string{}, failedNatOperation("op-remove"))

	result, err := natAttackWith(api).Start(context.Background(), natState(t))

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Equal(t, "Removal of Cloud NAT \"main-router/main-nat\" failed in GCP (operation \"op-remove\"): RESOURCE_NOT_READY: the router is being updated", err.Error())
}

func TestNatDisassociate_Start_AlreadyRemoved(t *testing.T) {
	api := new(routersApiMock)
	expectRouter(api, routerWith("other-nat"))
	state := natState(t)

	result, err := natAttackWith(api).Start(context.Background(), state)

	require.NoError(t, err)
	assert.Contains(t, (*result.Messages)[0].Message, "removed")
	assert.True(t, state.RemovalOperation.Done)
	api.AssertNotCalled(t, "Patch", mock.Anything, mock.Anything)
}

func startedNatState(t *testing.T) *CloudNatDisassociateState {
	state := natState(t)
	state.RemovalOperation = utils.ComputeOperation{Name: "op-remove", Project: "proj-a", Region: "europe-west1"}
	return state
}

func TestNatDisassociate_Status_Running(t *testing.T) {
	api := new(routersApiMock)
	expectNatLookup(api, natOperation("op-remove", computepb.Operation_RUNNING))

	result, err := natAttackWith(api).Status(context.Background(), startedNatState(t))

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	api.AssertExpectations(t)
}

func TestNatDisassociate_Status_DoneReportedOnce(t *testing.T) {
	api := new(routersApiMock)
	expectNatLookup(api, natOperation("op-remove", computepb.Operation_DONE))
	state := startedNatState(t)

	result, err := natAttackWith(api).Status(context.Background(), state)

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Equal(t, "Cloud NAT \"main-router/main-nat\" removed (NATs every subnetwork in the region); VMs in its subnetworks have no NAT egress until the NAT is restored.", (*result.Messages)[0].Message)
	assert.True(t, state.RemovalOperation.Done)

	result, err = natAttackWith(api).Status(context.Background(), state)

	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)
	api.AssertExpectations(t)
}

func TestNatDisassociate_Status_Failed(t *testing.T) {
	api := new(routersApiMock)
	expectNatLookup(api, failedNatOperation("op-remove"))

	result, err := natAttackWith(api).Status(context.Background(), startedNatState(t))

	assert.Nil(t, result)
	require.Error(t, err)
	var extensionError extension_kit.ExtensionError
	require.ErrorAs(t, err, &extensionError)
	assert.Equal(t, "Removal of Cloud NAT \"main-router/main-nat\" failed in GCP (operation \"op-remove\")", extensionError.Title)
	assert.Equal(t, "RESOURCE_NOT_READY: the router is being updated", *extensionError.Detail)
}

func TestNatDisassociate_Status_ToleratesTransientLookupFailures(t *testing.T) {
	api := new(routersApiMock)
	api.On("GetRegionOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Twice()
	expectNatLookup(api, natOperation("op-remove", computepb.Operation_RUNNING))
	api.On("GetRegionOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Times(3)
	attack := natAttackWith(api)
	state := startedNatState(t)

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
	assert.Contains(t, err.Error(), "Failed to check operation \"op-remove\" of Cloud NAT \"main-router/main-nat\"")
	api.AssertExpectations(t)
}

const natRestored = "Cloud NAT \"main-router/main-nat\" restored (NATs every subnetwork in the region)."

func TestNatDisassociate_Stop_RestoreCompletes(t *testing.T) {
	// Given
	api := new(routersApiMock)
	expectRouter(api, routerWith("other-nat"))
	expectPatch(api, []string{"other-nat", "main-nat"}, natOperation("op-restore", computepb.Operation_RUNNING))
	expectNatLookup(api, natOperation("op-restore", computepb.Operation_RUNNING))
	expectNatLookup(api, natOperation("op-restore", computepb.Operation_DONE))

	// When
	result, err := natAttackWith(api).Stop(context.Background(), startedNatState(t))

	// Then
	require.NoError(t, err)
	assert.Equal(t, action_kit_api.Info, *(*result.Messages)[0].Level)
	assert.Equal(t, natRestored, (*result.Messages)[0].Message)
	api.AssertExpectations(t)
}

func TestNatDisassociate_Stop_WaitToleratesLookupFailures(t *testing.T) {
	api := new(routersApiMock)
	expectRouter(api, routerWith())
	expectPatch(api, []string{"main-nat"}, natOperation("op-restore", computepb.Operation_RUNNING))
	api.On("GetRegionOperation", mock.Anything, mock.Anything).Return(nil, errors.New("unavailable")).Once()
	expectNatLookup(api, natOperation("op-restore", computepb.Operation_DONE))

	result, err := natAttackWith(api).Stop(context.Background(), startedNatState(t))

	require.NoError(t, err)
	assert.Equal(t, natRestored, (*result.Messages)[0].Message)
	api.AssertExpectations(t)
}

func TestNatDisassociate_Stop_WaitLimitStartsAfterTheRequest(t *testing.T) {
	// Given a patch request that takes longer than the wait limit
	api := new(routersApiMock)
	expectRouter(api, routerWith())
	api.On("Patch", mock.Anything, mock.Anything).After(300*time.Millisecond).Return(natOperation("op-restore", computepb.Operation_RUNNING), nil).Once()
	expectNatLookup(api, natOperation("op-restore", computepb.Operation_DONE))

	// When
	result, err := natAttackWith(api).Stop(context.Background(), startedNatState(t))

	// Then the wait still follows the operation
	require.NoError(t, err)
	assert.Equal(t, natRestored, (*result.Messages)[0].Message)
	api.AssertExpectations(t)
}

func TestNatDisassociate_Stop_RestoreFails(t *testing.T) {
	api := new(routersApiMock)
	expectRouter(api, routerWith())
	expectPatch(api, []string{"main-nat"}, natOperation("op-restore", computepb.Operation_RUNNING))
	expectNatLookup(api, failedNatOperation("op-restore"))

	result, err := natAttackWith(api).Stop(context.Background(), startedNatState(t))

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to restore Cloud NAT main-router/main-nat")
	assert.Contains(t, err.Error(), "RESOURCE_NOT_READY: the router is being updated")
}

func TestNatDisassociate_Stop_RestoreStillRunningIsAnError(t *testing.T) {
	// Given
	api := new(routersApiMock)
	expectRouter(api, routerWith("main-nat"))
	expectPatch(api, []string{"main-nat"}, natOperation("op-restore", computepb.Operation_RUNNING))
	api.On("GetRegionOperation", mock.Anything, mock.Anything).Return(natOperation("op-restore", computepb.Operation_RUNNING), nil)

	// When
	started := time.Now()
	result, err := natAttackWith(api).Stop(context.Background(), startedNatState(t))

	// Then
	assert.Less(t, time.Since(started), 2*time.Second)
	assert.Nil(t, result)
	require.Error(t, err)
	var extensionError extension_kit.ExtensionError
	require.ErrorAs(t, err, &extensionError)
	assert.Equal(t, "Restore of Cloud NAT \"main-router/main-nat\" is still running in GCP", extensionError.Title)
	assert.Equal(t, "operation \"op-restore\" isn't done after waiting 200ms", *extensionError.Detail)
}

func TestNatDisassociate_Stop_RetryWhileEarlierRestorePending(t *testing.T) {
	// The earlier patch hasn't been applied yet, so GCP rejects the new one.
	api := new(routersApiMock)
	expectRouter(api, routerWith())
	api.On("Patch", mock.Anything, mock.Anything).Return(nil, errors.New("googleapi: Error 400: The resource 'main-router' is not ready, resourceNotReady")).Once()

	result, err := natAttackWith(api).Stop(context.Background(), startedNatState(t))

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to restore Cloud NAT main-router/main-nat")
	assert.Contains(t, err.Error(), "resourceNotReady")
}

func TestNatDisassociate_Stop_RetryAfterEarlierRestoreCompleted(t *testing.T) {
	// The router already has the NAT as snapshotted: nothing to patch.
	api := new(routersApiMock)
	state := startedNatState(t)
	restored := &computepb.RouterNat{}
	require.NoError(t, proto.Unmarshal(state.NatSnapshot, restored))
	expectRouter(api, &computepb.Router{Name: ptr("main-router"), Nats: []*computepb.RouterNat{{Name: ptr("other-nat")}, restored}})

	result, err := natAttackWith(api).Stop(context.Background(), state)

	require.NoError(t, err)
	assert.Equal(t, natRestored, (*result.Messages)[0].Message)
	api.AssertNotCalled(t, "Patch", mock.Anything, mock.Anything)
}

func TestNatDisassociate_Stop_RequestFails(t *testing.T) {
	api := new(routersApiMock)
	expectRouter(api, routerWith())
	api.On("Patch", mock.Anything, mock.Anything).Return(nil, errors.New("denied")).Once()

	_, err := natAttackWith(api).Stop(context.Background(), startedNatState(t))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to restore Cloud NAT main-router/main-nat")
}

func TestNatDisassociate_DefaultWaits(t *testing.T) {
	a := &cloudNatDisassociateAttack{}
	assert.Equal(t, 20*time.Second, a.restoreWaitOrDefault())
	assert.Equal(t, 2*time.Second, a.pollIntervalOrDefault())
	assert.NotNil(t, a.Describe().Status)
}

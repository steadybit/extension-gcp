/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extmemorystore

import (
	"context"
	"errors"
	"net"
	"testing"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	redis "cloud.google.com/go/redis/apiv1"
	"cloud.google.com/go/redis/apiv1/redispb"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/extension-kit/extutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/anypb"
)

func redisReq(attrs map[string][]string, cfg map[string]interface{}) action_kit_api.PrepareActionRequestBody {
	return extutil.JsonMangle(action_kit_api.PrepareActionRequestBody{
		Target: extutil.Ptr(action_kit_api.Target{Attributes: attrs}),
		Config: cfg,
	})
}

var validRedisAttrs = map[string][]string{
	"gcp.project.id":              {"proj-a"},
	"gcp.memorystore.instance.id": {"cache-01"},
	"gcp.memorystore.region":      {"europe-west1"},
	attrTier:                      {"STANDARD_HA"},
}

func TestRedisFailover_Prepare_Success(t *testing.T) {
	a := &redisFailoverAttack{}
	state := RedisFailoverState{}
	_, err := a.Prepare(context.Background(), &state, redisReq(validRedisAttrs, map[string]interface{}{"dataProtectionMode": "LIMITED_DATA_LOSS"}))
	require.NoError(t, err)
	assert.Equal(t, "proj-a", state.ProjectID)
	assert.Equal(t, "cache-01", state.InstanceID)
	assert.Equal(t, "projects/proj-a/locations/europe-west1/instances/cache-01", state.InstanceName)
	assert.Equal(t, "LIMITED_DATA_LOSS", state.DataProtectionMode)
}

func TestRedisFailover_Prepare_ForceMode(t *testing.T) {
	a := &redisFailoverAttack{}
	state := RedisFailoverState{}
	_, err := a.Prepare(context.Background(), &state, redisReq(validRedisAttrs, map[string]interface{}{"dataProtectionMode": "FORCE_DATA_LOSS"}))
	require.NoError(t, err)
	assert.Equal(t, "FORCE_DATA_LOSS", state.DataProtectionMode)
}

func TestRedisFailover_Prepare_MissingRequiredAttr(t *testing.T) {
	for _, drop := range []string{"gcp.project.id", "gcp.memorystore.instance.id", "gcp.memorystore.region"} {
		attrs := map[string][]string{}
		for k, v := range validRedisAttrs {
			if k != drop {
				attrs[k] = v
			}
		}
		a := &redisFailoverAttack{}
		state := RedisFailoverState{}
		_, err := a.Prepare(context.Background(), &state, redisReq(attrs, map[string]interface{}{"dataProtectionMode": "LIMITED_DATA_LOSS"}))
		require.Error(t, err, "dropping %s should fail Prepare", drop)
	}
}

func TestRedisFailover_Prepare_NonHATierRejected(t *testing.T) {
	attrs := map[string][]string{}
	for k, v := range validRedisAttrs {
		attrs[k] = v
	}
	attrs[attrTier] = []string{"BASIC"}

	a := &redisFailoverAttack{}
	state := RedisFailoverState{}
	_, err := a.Prepare(context.Background(), &state, redisReq(attrs, map[string]interface{}{"dataProtectionMode": "LIMITED_DATA_LOSS"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "STANDARD_HA")
}

func TestRedisFailover_Prepare_MissingTierRejected(t *testing.T) {
	attrs := map[string][]string{}
	for k, v := range validRedisAttrs {
		if k != attrTier {
			attrs[k] = v
		}
	}

	a := &redisFailoverAttack{}
	state := RedisFailoverState{}
	_, err := a.Prepare(context.Background(), &state, redisReq(attrs, map[string]interface{}{"dataProtectionMode": "LIMITED_DATA_LOSS"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "STANDARD_HA")
}

func TestRedisFailover_Prepare_UnknownDataProtectionMode(t *testing.T) {
	a := &redisFailoverAttack{}
	state := RedisFailoverState{}
	_, err := a.Prepare(context.Background(), &state, redisReq(validRedisAttrs, map[string]interface{}{"dataProtectionMode": "force_data_loss"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Unknown dataProtectionMode")
}

func TestRedisFailover_Describe(t *testing.T) {
	a := &redisFailoverAttack{}
	desc := a.Describe()
	assert.Equal(t, RedisFailoverActionId, desc.Id)
	assert.Equal(t, TargetIDRedisInstance, desc.TargetSelection.TargetType)
	assert.Equal(t, RedisFailoverState{}, a.NewEmptyState())
}

func TestRedisFailover_NewAction(t *testing.T) {
	a := NewRedisFailoverAction()
	assert.NotNil(t, a)
}

func TestMustHaveAttr(t *testing.T) {
	attrs := map[string][]string{
		"present": {"value"},
		"empty":   {},
	}
	assert.Equal(t, "value", mustHaveAttr(attrs, "present"))
	assert.Equal(t, "", mustHaveAttr(attrs, "missing"))
	assert.Equal(t, "", mustHaveAttr(attrs, "empty"))
}

const redisInstanceName = "projects/proj-a/locations/europe-west1/instances/cache-01"

type redisApiMock struct {
	mock.Mock
}

func (m *redisApiMock) GetInstance(_ context.Context, name string) (*redispb.Instance, error) {
	args := m.Called(name)
	instance, _ := args.Get(0).(*redispb.Instance)
	return instance, args.Error(1)
}

func (m *redisApiMock) Failover(_ context.Context, name string, mode redispb.FailoverInstanceRequest_DataProtectionMode) (*redisOperation, error) {
	args := m.Called(name, mode)
	op, _ := args.Get(0).(*redisOperation)
	return op, args.Error(1)
}

func (m *redisApiMock) GetOperation(_ context.Context, name string) (*redisOperation, error) {
	args := m.Called(name)
	op, _ := args.Get(0).(*redisOperation)
	return op, args.Error(1)
}

func redisAttackWith(api redisApi) *redisFailoverAttack {
	return &redisFailoverAttack{clientProvider: func(context.Context, string) (redisApi, func(), error) {
		return api, func() {}, nil
	}}
}

func preparedRedisState() *RedisFailoverState {
	return &RedisFailoverState{ProjectID: "proj-a", InstanceID: "cache-01", InstanceName: redisInstanceName, DataProtectionMode: "FORCE_DATA_LOSS"}
}

func startedRedisState() *RedisFailoverState {
	state := preparedRedisState()
	state.PrimaryZone = "europe-west1-b"
	state.OperationName = "op-1"
	return state
}

func doneRedisOperation(zone string) *redisOperation {
	return &redisOperation{Name: "op-1", Done: true, Instance: &redispb.Instance{CurrentLocationId: zone}}
}

func TestRedisFailover_Start(t *testing.T) {
	api := new(redisApiMock)
	api.On("GetInstance", redisInstanceName).Return(&redispb.Instance{CurrentLocationId: "europe-west1-b"}, nil)
	api.On("Failover", redisInstanceName, redispb.FailoverInstanceRequest_FORCE_DATA_LOSS).Return(&redisOperation{Name: "op-1"}, nil).Once()
	state := preparedRedisState()

	result, err := redisAttackWith(api).Start(context.Background(), state)

	require.NoError(t, err)
	assert.Equal(t, "Failover of Memorystore Redis instance \"cache-01\" requested; waiting for GCP to complete it.", (*result.Messages)[0].Message)
	assert.Equal(t, "op-1", state.OperationName)
	assert.Equal(t, "europe-west1-b", state.PrimaryZone)
	assert.False(t, state.OperationDone)
	api.AssertExpectations(t)
}

func TestRedisFailover_Start_UnreadableInstanceDoesNotStopTheAttack(t *testing.T) {
	api := new(redisApiMock)
	api.On("GetInstance", redisInstanceName).Return(nil, errors.New("denied"))
	api.On("Failover", redisInstanceName, mock.Anything).Return(doneRedisOperation("europe-west1-c"), nil).Once()
	state := preparedRedisState()

	result, err := redisAttackWith(api).Start(context.Background(), state)

	require.NoError(t, err)
	assert.Equal(t, "GCP completed the failover of Memorystore Redis instance \"cache-01\".", (*result.Messages)[0].Message)
	assert.True(t, state.OperationDone)
}

func TestRedisFailover_Start_RequestFails(t *testing.T) {
	api := new(redisApiMock)
	api.On("GetInstance", redisInstanceName).Return(&redispb.Instance{}, nil)
	api.On("Failover", redisInstanceName, mock.Anything).Return(nil, errors.New("denied"))

	_, err := redisAttackWith(api).Start(context.Background(), preparedRedisState())

	require.Error(t, err)
	assert.Equal(t, "Failed to trigger Memorystore failover for cache-01: denied", err.Error())
}

func TestRedisFailover_Status_FollowsOperation(t *testing.T) {
	api := new(redisApiMock)
	api.On("GetOperation", "op-1").Return(&redisOperation{Name: "op-1"}, nil).Once()
	api.On("GetOperation", "op-1").Return(doneRedisOperation("europe-west1-c"), nil).Once()
	attack := redisAttackWith(api)
	state := startedRedisState()

	result, err := attack.Status(context.Background(), state)
	require.NoError(t, err)
	assert.False(t, result.Completed)
	assert.Nil(t, result.Messages)

	result, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, action_kit_api.Info, *(*result.Messages)[0].Level)
	assert.Equal(t, "Memorystore Redis instance \"cache-01\" failed over: the primary moved from zone \"europe-west1-b\" to \"europe-west1-c\".", (*result.Messages)[0].Message)

	// A later status or stop doesn't look the operation up again.
	result, err = attack.Status(context.Background(), state)
	require.NoError(t, err)
	assert.True(t, result.Completed)
	stopped, err := attack.Stop(context.Background(), state)
	require.NoError(t, err)
	assert.Nil(t, stopped)
	api.AssertExpectations(t)
}

func TestRedisFailover_Status_WarnsIfPrimaryDidNotMove(t *testing.T) {
	api := new(redisApiMock)
	api.On("GetOperation", "op-1").Return(doneRedisOperation("europe-west1-b"), nil).Once()

	result, err := redisAttackWith(api).Status(context.Background(), startedRedisState())

	require.NoError(t, err)
	assert.True(t, result.Completed)
	assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
	assert.Contains(t, (*result.Messages)[0].Message, "the primary is still in zone \"europe-west1-b\"")
}

func TestRedisFailover_Status_Failed(t *testing.T) {
	api := new(redisApiMock)
	api.On("GetOperation", "op-1").Return(&redisOperation{Name: "op-1", Done: true, Err: errors.New("internal")}, nil).Once()
	state := startedRedisState()

	result, err := redisAttackWith(api).Status(context.Background(), state)

	assert.Nil(t, result)
	require.Error(t, err)
	assert.Equal(t, "Failover of Memorystore Redis instance \"cache-01\" failed in GCP (operation \"op-1\"): internal", err.Error())
	assert.True(t, state.OperationDone)
}

func TestRedisFailover_Status_ToleratesTransientLookupFailures(t *testing.T) {
	api := new(redisApiMock)
	api.On("GetOperation", "op-1").Return(nil, errors.New("unavailable")).Times(3)
	attack := redisAttackWith(api)
	state := startedRedisState()

	for range 2 {
		result, err := attack.Status(context.Background(), state)
		require.NoError(t, err)
		assert.False(t, result.Completed)
	}
	_, err := attack.Status(context.Background(), state)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Failed to check operation \"op-1\" of Memorystore Redis instance \"cache-01\"")
	assert.False(t, state.OperationDone)
}

func TestRedisFailover_Stop(t *testing.T) {
	t.Run("not started", func(t *testing.T) {
		result, err := redisAttackWith(new(redisApiMock)).Stop(context.Background(), preparedRedisState())
		require.NoError(t, err)
		assert.Nil(t, result)
	})
	t.Run("still running", func(t *testing.T) {
		api := new(redisApiMock)
		api.On("GetOperation", "op-1").Return(&redisOperation{Name: "op-1"}, nil)
		result, err := redisAttackWith(api).Stop(context.Background(), startedRedisState())
		require.NoError(t, err)
		assert.Equal(t, action_kit_api.Warn, *(*result.Messages)[0].Level)
		assert.Contains(t, (*result.Messages)[0].Message, "is still running in GCP (operation \"op-1\")")
	})
	t.Run("done meanwhile", func(t *testing.T) {
		api := new(redisApiMock)
		api.On("GetOperation", "op-1").Return(doneRedisOperation("europe-west1-c"), nil)
		result, err := redisAttackWith(api).Stop(context.Background(), startedRedisState())
		require.NoError(t, err)
		assert.Contains(t, (*result.Messages)[0].Message, "failed over")
	})
	t.Run("lookup fails, so the agent retries", func(t *testing.T) {
		api := new(redisApiMock)
		api.On("GetOperation", "op-1").Return(nil, errors.New("unavailable"))
		_, err := redisAttackWith(api).Stop(context.Background(), startedRedisState())
		require.Error(t, err)
	})
}

func TestRedisFailover_DescribeFollowsOperation(t *testing.T) {
	desc := (&redisFailoverAttack{}).Describe()
	assert.Equal(t, action_kit_api.TimeControlInternal, desc.TimeControl)
	assert.NotNil(t, desc.Status)
	assert.NotNil(t, desc.Stop)
}

// operationsServer answers GetOperation for the real client, to test how redisClient reads operations.
type operationsServer struct {
	longrunningpb.UnimplementedOperationsServer
	op  *longrunningpb.Operation
	err error
}

func (s *operationsServer) GetOperation(context.Context, *longrunningpb.GetOperationRequest) (*longrunningpb.Operation, error) {
	return s.op, s.err
}

func TestRedisClient_GetOperation(t *testing.T) {
	instance, err := anypb.New(&redispb.Instance{CurrentLocationId: "europe-west1-c"})
	require.NoError(t, err)
	fake := &operationsServer{}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	longrunningpb.RegisterOperationsServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	client, err := redis.NewCloudRedisClient(context.Background(), option.WithEndpoint(listener.Addr().String()), option.WithoutAuthentication(),
		option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())))
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	api := &redisClient{client: client}

	fake.op = &longrunningpb.Operation{Name: "op-1"}
	op, err := api.GetOperation(context.Background(), "op-1")
	require.NoError(t, err)
	assert.False(t, op.Done)

	fake.op = &longrunningpb.Operation{Name: "op-1", Done: true, Result: &longrunningpb.Operation_Response{Response: instance}}
	op, err = api.GetOperation(context.Background(), "op-1")
	require.NoError(t, err)
	assert.True(t, op.Done)
	require.NoError(t, op.Err)
	assert.Equal(t, "europe-west1-c", op.Instance.GetCurrentLocationId())

	fake.op = &longrunningpb.Operation{Name: "op-1", Done: true, Result: &longrunningpb.Operation_Error{Error: &status.Status{Code: int32(codes.Internal), Message: "failover failed"}}}
	op, err = api.GetOperation(context.Background(), "op-1")
	require.NoError(t, err)
	assert.True(t, op.Done)
	assert.ErrorContains(t, op.Err, "failover failed")

	fake.op, fake.err = nil, grpcstatus.Error(codes.PermissionDenied, "denied")
	_, err = api.GetOperation(context.Background(), "op-1")
	assert.ErrorContains(t, err, "denied")
}

/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extmemorystore

import (
	"context"
	"errors"
	"fmt"

	redis "cloud.google.com/go/redis/apiv1"
	"cloud.google.com/go/redis/apiv1/redispb"
	"github.com/rs/zerolog/log"
	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/action-kit/go/action_kit_sdk"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extbuild"
	"github.com/steadybit/extension-kit/extutil"
)

// RedisFailoverState holds enough to trigger a failover and to follow it. Only STANDARD_HA tier instances support
// failover. It is not reversible: it exercises the same code path as a real zonal outage on the primary node.
type RedisFailoverState struct {
	ProjectID          string
	InstanceName       string // fully-qualified: projects/<p>/locations/<region>/instances/<id>
	InstanceID         string
	DataProtectionMode string
	// PrimaryZone is the zone of the primary before the failover, empty if it couldn't be read.
	PrimaryZone string
	// OperationName is the operation GCP started for the failover; the step ends once it is done.
	OperationName string
	// OperationDone is set once the operation's outcome was reported.
	OperationDone bool
	// ReadFailures counts the failed lookups of the operation in a row, see utils.ToleratedReadFailure.
	ReadFailures int
}

// redisOperation is the state of a failover operation in GCP.
type redisOperation struct {
	Name string
	Done bool
	// Instance is the instance after a successful operation.
	Instance *redispb.Instance
	// Err is the error GCP reported for a failed operation.
	Err error
}

// redisApi is the part of the Memorystore for Redis API the failover attack uses. An error means that the request
// failed; the error of a failed operation is in redisOperation.Err.
type redisApi interface {
	GetInstance(ctx context.Context, name string) (*redispb.Instance, error)
	Failover(ctx context.Context, name string, mode redispb.FailoverInstanceRequest_DataProtectionMode) (*redisOperation, error)
	GetOperation(ctx context.Context, name string) (*redisOperation, error)
}

// redisClient adapts the Memorystore client to redisApi.
type redisClient struct {
	client *redis.CloudRedisClient
}

func (c *redisClient) GetInstance(ctx context.Context, name string) (*redispb.Instance, error) {
	return c.client.GetInstance(ctx, &redispb.GetInstanceRequest{Name: name})
}

func (c *redisClient) Failover(ctx context.Context, name string, mode redispb.FailoverInstanceRequest_DataProtectionMode) (*redisOperation, error) {
	op, err := c.client.FailoverInstance(ctx, &redispb.FailoverInstanceRequest{Name: name, DataProtectionMode: mode})
	if err != nil {
		return nil, err
	}
	if !op.Done() {
		return &redisOperation{Name: op.Name()}, nil
	}
	// Poll doesn't send a request for an operation that is already done, it only unpacks the outcome.
	return pollRedisOperation(ctx, op)
}

func (c *redisClient) GetOperation(ctx context.Context, name string) (*redisOperation, error) {
	return pollRedisOperation(ctx, c.client.FailoverInstanceOperation(name))
}

// pollRedisOperation reads the operation once. Poll returns an error both if the read failed and if the operation
// did; only in the latter case is the operation done.
func pollRedisOperation(ctx context.Context, op *redis.FailoverInstanceOperation) (*redisOperation, error) {
	instance, err := op.Poll(ctx)
	if err != nil && !op.Done() {
		return nil, err
	}
	return &redisOperation{Name: op.Name(), Done: op.Done(), Instance: instance, Err: err}, nil
}

type redisFailoverAttack struct {
	clientProvider func(ctx context.Context, projectID string) (redisApi, func(), error)
}

var _ action_kit_sdk.Action[RedisFailoverState] = (*redisFailoverAttack)(nil)
var _ action_kit_sdk.ActionWithStatus[RedisFailoverState] = (*redisFailoverAttack)(nil)
var _ action_kit_sdk.ActionWithStop[RedisFailoverState] = (*redisFailoverAttack)(nil)

func NewRedisFailoverAction() action_kit_sdk.ActionWithStop[RedisFailoverState] {
	return &redisFailoverAttack{
		clientProvider: func(ctx context.Context, projectID string) (redisApi, func(), error) {
			access, err := utils.GetGcpAccess(projectID)
			if err != nil {
				return nil, nil, err
			}
			c, err := redis.NewCloudRedisClient(ctx, access.ClientOptions...)
			if err != nil {
				return nil, nil, err
			}
			return &redisClient{client: c}, func() { _ = c.Close() }, nil
		},
	}
}

func (a *redisFailoverAttack) NewEmptyState() RedisFailoverState { return RedisFailoverState{} }

func (a *redisFailoverAttack) Describe() action_kit_api.ActionDescription {
	return action_kit_api.ActionDescription{
		Id:          RedisFailoverActionId,
		Label:       "Memorystore for Redis failover",
		Description: "Fails over a STANDARD_HA Memorystore Redis instance's primary to its replica. Not reversible.",
		Version:     extbuild.GetSemverVersionStringOrUnknown(),
		Icon:        extutil.Ptr(targetIcon),
		TargetSelection: extutil.Ptr(action_kit_api.TargetSelection{
			TargetType: TargetIDRedisInstance,
			SelectionTemplates: extutil.Ptr([]action_kit_api.TargetSelectionTemplate{
				{
					Label:       "Instance ID",
					Description: extutil.Ptr("Find Memorystore Redis instance by ID"),
					Query:       "gcp.memorystore.instance.id=\"\"",
				},
			}),
		}),
		Technology:  extutil.Ptr("GCP"),
		Category:    extutil.Ptr("Memorystore"),
		TimeControl: action_kit_api.TimeControlInternal,
		Kind:        action_kit_api.Attack,
		Parameters: []action_kit_api.ActionParameter{
			{
				Name:         "dataProtectionMode",
				Label:        "Data protection mode",
				Description:  extutil.Ptr("LIMITED_DATA_LOSS waits for in-flight writes to flush to the replica before failing over; FORCE_DATA_LOSS fails over immediately and may lose recent writes."),
				Type:         action_kit_api.ActionParameterTypeString,
				DefaultValue: extutil.Ptr("LIMITED_DATA_LOSS"),
				Order:        extutil.Ptr(1),
				Required:     extutil.Ptr(true),
				Options: extutil.Ptr([]action_kit_api.ParameterOption{
					action_kit_api.ExplicitParameterOption{Label: "Limited data loss (graceful)", Value: "LIMITED_DATA_LOSS"},
					action_kit_api.ExplicitParameterOption{Label: "Force data loss (immediate)", Value: "FORCE_DATA_LOSS"},
				}),
			},
		},
		Status: extutil.Ptr(action_kit_api.MutatingEndpointReferenceWithCallInterval{CallInterval: extutil.Ptr("5s")}),
		Stop:   extutil.Ptr(action_kit_api.MutatingEndpointReference{}),
	}
}

// dataProtectionFromString maps the parameter value to the SDK enum. Both
// legal values are matched explicitly and the caller must pre-validate — an
// unknown value returns (UNSPECIFIED, false) so we can error out instead of
// silently downgrading a FORCE_DATA_LOSS request to LIMITED_DATA_LOSS.
func dataProtectionFromString(s string) (redispb.FailoverInstanceRequest_DataProtectionMode, bool) {
	switch s {
	case "FORCE_DATA_LOSS":
		return redispb.FailoverInstanceRequest_FORCE_DATA_LOSS, true
	case "LIMITED_DATA_LOSS":
		return redispb.FailoverInstanceRequest_LIMITED_DATA_LOSS, true
	default:
		return redispb.FailoverInstanceRequest_DATA_PROTECTION_MODE_UNSPECIFIED, false
	}
}

func (a *redisFailoverAttack) Prepare(_ context.Context, state *RedisFailoverState, request action_kit_api.PrepareActionRequestBody) (*action_kit_api.PrepareResult, error) {
	state.ProjectID = mustHaveAttr(request.Target.Attributes, "gcp.project.id")
	state.InstanceID = mustHaveAttr(request.Target.Attributes, "gcp.memorystore.instance.id")
	region := mustHaveAttr(request.Target.Attributes, "gcp.memorystore.region")
	if state.ProjectID == "" || state.InstanceID == "" || region == "" {
		return nil, extension_kit.ToError("Target is missing one of: gcp.project.id, gcp.memorystore.instance.id, gcp.memorystore.region", nil)
	}
	if tier := request.Target.Attributes[attrTier]; len(tier) == 0 || tier[0] != "STANDARD_HA" {
		return nil, extension_kit.ToError(fmt.Sprintf("Memorystore instance %s is not STANDARD_HA; failover requires a high-availability instance", state.InstanceID), nil)
	}
	state.InstanceName = fmt.Sprintf("projects/%s/locations/%s/instances/%s", state.ProjectID, region, state.InstanceID)
	state.DataProtectionMode = extutil.ToString(request.Config["dataProtectionMode"])
	// Validate the enum at Prepare so the user sees the error before we start.
	// Silently downgrading to LIMITED_DATA_LOSS (the previous default-branch
	// behaviour) would let a stale UI or typo hide a request for the destructive
	// FORCE_DATA_LOSS mode.
	if _, ok := dataProtectionFromString(state.DataProtectionMode); !ok {
		return nil, extension_kit.ToError(fmt.Sprintf("Unknown dataProtectionMode %q; expected FORCE_DATA_LOSS or LIMITED_DATA_LOSS", state.DataProtectionMode), nil)
	}
	return nil, nil
}

func (a *redisFailoverAttack) Start(ctx context.Context, state *RedisFailoverState) (*action_kit_api.StartResult, error) {
	client, closer, err := a.clientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to initialize CloudRedis client for project %s", state.ProjectID), err)
	}
	defer closer()
	mode, ok := dataProtectionFromString(state.DataProtectionMode)
	if !ok {
		// Prepare validated this — belt & suspenders for a rehydrated / mutated state.
		return nil, extension_kit.ToError(fmt.Sprintf("Unknown dataProtectionMode %q at Start; expected FORCE_DATA_LOSS or LIMITED_DATA_LOSS", state.DataProtectionMode), nil)
	}
	// Only needed to tell afterwards whether the primary moved, so a failed read doesn't stop the attack.
	if instance, err := client.GetInstance(ctx, state.InstanceName); err != nil {
		log.Warn().Err(err).Str("target", redisTarget(state)).Msg("Failed to read the primary's zone before the failover; the step can't check whether it moved.")
	} else {
		state.PrimaryZone = instance.GetCurrentLocationId()
	}
	op, err := client.Failover(ctx, state.InstanceName, mode)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to trigger Memorystore failover for %s", state.InstanceID), err)
	}
	state.OperationName = op.Name
	if op.Done {
		messages, err := finishRedisOperation(state, op)
		if err != nil {
			return nil, err
		}
		return &action_kit_api.StartResult{Messages: messages}, nil
	}
	return &action_kit_api.StartResult{Messages: redisMessages(action_kit_api.Info,
		fmt.Sprintf("Failover of Memorystore Redis instance \"%s\" requested; waiting for GCP to complete it.", state.InstanceID))}, nil
}

// Status looks the operation up once per call and ends the step when GCP has finished the failover.
func (a *redisFailoverAttack) Status(ctx context.Context, state *RedisFailoverState) (*action_kit_api.StatusResult, error) {
	if state.OperationDone {
		return &action_kit_api.StatusResult{Completed: true}, nil
	}
	op, err := a.lookUpOperation(ctx, state)
	if err != nil {
		if err := utils.ToleratedReadFailure(&state.ReadFailures, err, redisTarget(state)); err != nil {
			return nil, err
		}
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	state.ReadFailures = 0
	if !op.Done {
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	messages, err := finishRedisOperation(state, op)
	if err != nil {
		return nil, err
	}
	return &action_kit_api.StatusResult{Completed: true, Messages: messages}, nil
}

// Stop doesn't undo the failover, which isn't reversible. It only reports what became of an operation that was still
// running when the step was stopped.
func (a *redisFailoverAttack) Stop(ctx context.Context, state *RedisFailoverState) (*action_kit_api.StopResult, error) {
	if state.OperationDone || state.OperationName == "" {
		return nil, nil
	}
	// A failed lookup is returned as error, so the agent retries the stop.
	op, err := a.lookUpOperation(ctx, state)
	if err != nil {
		return nil, err
	}
	if !op.Done {
		return &action_kit_api.StopResult{Messages: redisMessages(action_kit_api.Warn,
			fmt.Sprintf("Failover of Memorystore Redis instance \"%s\" is still running in GCP (operation \"%s\"). It can't be cancelled and continues after the step.", state.InstanceID, state.OperationName))}, nil
	}
	messages, err := finishRedisOperation(state, op)
	if err != nil {
		return nil, err
	}
	return &action_kit_api.StopResult{Messages: messages}, nil
}

func (a *redisFailoverAttack) lookUpOperation(ctx context.Context, state *RedisFailoverState) (*redisOperation, error) {
	client, closer, err := a.clientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to initialize CloudRedis client for project %s", state.ProjectID), err)
	}
	defer closer()
	op, err := client.GetOperation(ctx, state.OperationName)
	if err == nil && op == nil {
		err = errors.New("memorystore returned no operation")
	}
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to check operation \"%s\" of Memorystore Redis instance \"%s\"", state.OperationName, state.InstanceID), err)
	}
	return op, nil
}

// finishRedisOperation marks the finished operation as reported and returns its outcome: an error if GCP reported one,
// a message otherwise. GCP can complete the operation without promoting a replica, e.g. with LIMITED_DATA_LOSS if the
// replica isn't caught up, so an unchanged primary zone is reported as a warning. It is no error, because an instance
// with several replicas may have one in the primary's zone.
func finishRedisOperation(state *RedisFailoverState, op *redisOperation) (*action_kit_api.Messages, error) {
	state.OperationDone = true
	if op.Err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failover of Memorystore Redis instance \"%s\" failed in GCP (operation \"%s\")", state.InstanceID, state.OperationName), op.Err)
	}
	zone := op.Instance.GetCurrentLocationId()
	switch {
	case zone == "" || state.PrimaryZone == "":
		return redisMessages(action_kit_api.Info, fmt.Sprintf("GCP completed the failover of Memorystore Redis instance \"%s\".", state.InstanceID)), nil
	case zone == state.PrimaryZone:
		return redisMessages(action_kit_api.Warn, fmt.Sprintf("GCP completed the failover of Memorystore Redis instance \"%s\", but the primary is still in zone \"%s\", so it may not have failed over. With \"Limited data loss (graceful)\", this happens if the replica isn't caught up.", state.InstanceID, zone)), nil
	default:
		return redisMessages(action_kit_api.Info, fmt.Sprintf("Memorystore Redis instance \"%s\" failed over: the primary moved from zone \"%s\" to \"%s\".", state.InstanceID, state.PrimaryZone, zone)), nil
	}
}

func redisTarget(state *RedisFailoverState) string {
	return fmt.Sprintf("Memorystore Redis instance %s, operation %s", state.InstanceName, state.OperationName)
}

func redisMessages(level action_kit_api.MessageLevel, message string) *action_kit_api.Messages {
	return extutil.Ptr(action_kit_api.Messages{{Level: extutil.Ptr(level), Message: message}})
}

func mustHaveAttr(attrs map[string][]string, key string) string {
	v, ok := attrs[key]
	if !ok || len(v) == 0 {
		return ""
	}
	return v[0]
}

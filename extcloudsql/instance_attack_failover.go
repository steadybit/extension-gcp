/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extcloudsql

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/action-kit/go/action_kit_sdk"
	"github.com/steadybit/extension-gcp/utils"
	extension_kit "github.com/steadybit/extension-kit"
	"github.com/steadybit/extension-kit/extbuild"
	"github.com/steadybit/extension-kit/extutil"
	"google.golang.org/api/sqladmin/v1"
)

// CloudSqlFailoverState holds enough to trigger a failover and to follow it. The failover is not reversible: Cloud SQL
// promotes the standby to primary and rebuilds a new HA standby behind it. Cloud SQL only supports failover on HA
// (REGIONAL availability_type) instances.
type CloudSqlFailoverState struct {
	ProjectID    string
	InstanceName string
	// OperationName is the Cloud SQL operation GCP started for the failover; the step ends once it is done.
	OperationName string
	// OperationDone is set once the operation's outcome was reported.
	OperationDone bool
	// ReadFailures counts the failed lookups of the operation in a row, see utils.ToleratedReadFailure.
	ReadFailures int
}

// cloudSqlApi is the part of the Cloud SQL Admin API the failover attack uses.
type cloudSqlApi interface {
	GetInstance(ctx context.Context, project, instance string) (*sqladmin.DatabaseInstance, error)
	Failover(ctx context.Context, project, instance string, request *sqladmin.InstancesFailoverRequest) (*sqladmin.Operation, error)
	GetOperation(ctx context.Context, project, operation string) (*sqladmin.Operation, error)
}

// sqlAdminClient adapts the Cloud SQL Admin service to cloudSqlApi.
type sqlAdminClient struct {
	svc *sqladmin.Service
}

func (c *sqlAdminClient) GetInstance(ctx context.Context, project, instance string) (*sqladmin.DatabaseInstance, error) {
	return c.svc.Instances.Get(project, instance).Context(ctx).Do()
}

func (c *sqlAdminClient) Failover(ctx context.Context, project, instance string, request *sqladmin.InstancesFailoverRequest) (*sqladmin.Operation, error) {
	return c.svc.Instances.Failover(project, instance, request).Context(ctx).Do()
}

func (c *sqlAdminClient) GetOperation(ctx context.Context, project, operation string) (*sqladmin.Operation, error) {
	return c.svc.Operations.Get(project, operation).Context(ctx).Do()
}

type cloudSqlFailoverAttack struct {
	clientProvider func(ctx context.Context, projectID string) (cloudSqlApi, error)
}

var _ action_kit_sdk.Action[CloudSqlFailoverState] = (*cloudSqlFailoverAttack)(nil)
var _ action_kit_sdk.ActionWithStatus[CloudSqlFailoverState] = (*cloudSqlFailoverAttack)(nil)
var _ action_kit_sdk.ActionWithStop[CloudSqlFailoverState] = (*cloudSqlFailoverAttack)(nil)

func NewInstanceFailoverAction() action_kit_sdk.ActionWithStop[CloudSqlFailoverState] {
	return &cloudSqlFailoverAttack{
		clientProvider: func(ctx context.Context, projectID string) (cloudSqlApi, error) {
			access, err := utils.GetGcpAccess(projectID)
			if err != nil {
				return nil, err
			}
			svc, err := sqladmin.NewService(ctx, access.ClientOptions...)
			if err != nil {
				return nil, err
			}
			return &sqlAdminClient{svc: svc}, nil
		},
	}
}

func (a *cloudSqlFailoverAttack) NewEmptyState() CloudSqlFailoverState {
	return CloudSqlFailoverState{}
}

func (a *cloudSqlFailoverAttack) Describe() action_kit_api.ActionDescription {
	return action_kit_api.ActionDescription{
		Id:          InstanceFailoverActionId,
		Label:       "Trigger Cloud SQL failover",
		Description: "Fails over a REGIONAL Cloud SQL HA instance to its standby. Not reversible.",
		Version:     extbuild.GetSemverVersionStringOrUnknown(),
		Icon:        extutil.Ptr(targetIcon),
		TargetSelection: extutil.Ptr(action_kit_api.TargetSelection{
			TargetType: TargetIDInstance,
			SelectionTemplates: extutil.Ptr([]action_kit_api.TargetSelectionTemplate{
				{
					Label:       "Cloud SQL instance name",
					Description: extutil.Ptr("Find Cloud SQL instance by name"),
					Query:       "gcp.cloudsql.instance.name=\"\"",
				},
			}),
		}),
		Technology:  extutil.Ptr("GCP"),
		Category:    extutil.Ptr("Cloud SQL"),
		TimeControl: action_kit_api.TimeControlInternal,
		Kind:        action_kit_api.Attack,
		Parameters:  []action_kit_api.ActionParameter{},
		Status:      extutil.Ptr(action_kit_api.MutatingEndpointReferenceWithCallInterval{CallInterval: extutil.Ptr("5s")}),
		Stop:        extutil.Ptr(action_kit_api.MutatingEndpointReference{}),
	}
}

func (a *cloudSqlFailoverAttack) Prepare(_ context.Context, state *CloudSqlFailoverState, request action_kit_api.PrepareActionRequestBody) (*action_kit_api.PrepareResult, error) {
	state.ProjectID = mustHave(request.Target.Attributes, "gcp.project.id")
	state.InstanceName = mustHave(request.Target.Attributes, "gcp.cloudsql.instance.name")
	if state.ProjectID == "" || state.InstanceName == "" {
		return nil, extension_kit.ToError("Target is missing one of: gcp.project.id, gcp.cloudsql.instance.name", nil)
	}
	if availability := request.Target.Attributes["gcp.cloudsql.availability-type"]; len(availability) == 0 || availability[0] != "REGIONAL" {
		return nil, extension_kit.ToError(fmt.Sprintf("Cloud SQL instance %s is not REGIONAL (HA); failover requires a high-availability instance", state.InstanceName), nil)
	}
	return nil, nil
}

func (a *cloudSqlFailoverAttack) Start(ctx context.Context, state *CloudSqlFailoverState) (*action_kit_api.StartResult, error) {
	client, err := a.clientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to initialize Cloud SQL client for project %s", state.ProjectID), err)
	}
	// The Failover API rejects an empty body with `Missing parameter: Failover
	// Context`. The FailoverContext must carry the instance's current
	// settingsVersion — GCP uses it as an optimistic-concurrency fingerprint
	// and fails the request if the instance was mutated between our Get and
	// our Failover call.
	inst, err := client.GetInstance(ctx, state.ProjectID, state.InstanceName)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to fetch Cloud SQL instance %s to read settingsVersion", state.InstanceName), err)
	}
	if inst.Settings == nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Cloud SQL instance %s has no Settings — cannot compute failover context", state.InstanceName), nil)
	}
	op, err := client.Failover(ctx, state.ProjectID, state.InstanceName, &sqladmin.InstancesFailoverRequest{
		FailoverContext: &sqladmin.FailoverContext{
			Kind:            "sql#failoverContext",
			SettingsVersion: inst.Settings.SettingsVersion,
		},
	})
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to trigger Cloud SQL failover for %s", state.InstanceName), err)
	}
	if op == nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Cloud SQL returned no operation for the failover of instance \"%s\"", state.InstanceName), nil)
	}
	state.OperationName = op.Name
	if op.Status == sqlOperationDone {
		if err := finishSqlOperation(state, op); err != nil {
			return nil, err
		}
		return &action_kit_api.StartResult{Messages: sqlMessages(action_kit_api.Info, sqlOutcomeMessage(state))}, nil
	}
	return &action_kit_api.StartResult{Messages: sqlMessages(action_kit_api.Info,
		fmt.Sprintf("Failover of Cloud SQL instance \"%s\" requested; waiting for GCP to complete it.", state.InstanceName))}, nil
}

// Status looks the operation up once per call and ends the step when Cloud SQL has finished the failover.
func (a *cloudSqlFailoverAttack) Status(ctx context.Context, state *CloudSqlFailoverState) (*action_kit_api.StatusResult, error) {
	if state.OperationDone {
		return &action_kit_api.StatusResult{Completed: true}, nil
	}
	op, err := a.lookUpOperation(ctx, state)
	if err != nil {
		if err := utils.ToleratedReadFailure(&state.ReadFailures, err, sqlTarget(state)); err != nil {
			return nil, err
		}
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	state.ReadFailures = 0
	if op.Status != sqlOperationDone {
		return &action_kit_api.StatusResult{Completed: false}, nil
	}
	if err := finishSqlOperation(state, op); err != nil {
		return nil, err
	}
	return &action_kit_api.StatusResult{Completed: true, Messages: sqlMessages(action_kit_api.Info, sqlOutcomeMessage(state))}, nil
}

// Stop doesn't undo the failover, which isn't reversible. It only reports what became of an operation that was still
// running when the step was stopped.
func (a *cloudSqlFailoverAttack) Stop(ctx context.Context, state *CloudSqlFailoverState) (*action_kit_api.StopResult, error) {
	if state.OperationDone || state.OperationName == "" {
		return nil, nil
	}
	op, err := a.lookUpOperation(ctx, state)
	if err != nil {
		if err := utils.ToleratedReadFailure(&state.ReadFailures, err, sqlTarget(state)); err != nil {
			return nil, err
		}
		// Treated as still running.
		op = &sqladmin.Operation{}
	}
	if op.Status != sqlOperationDone {
		return &action_kit_api.StopResult{Messages: sqlMessages(action_kit_api.Warn,
			fmt.Sprintf("Failover of Cloud SQL instance \"%s\" is still running in GCP (operation \"%s\"). It can't be cancelled and continues after the step.", state.InstanceName, state.OperationName))}, nil
	}
	if err := finishSqlOperation(state, op); err != nil {
		return nil, err
	}
	return &action_kit_api.StopResult{Messages: sqlMessages(action_kit_api.Info, sqlOutcomeMessage(state))}, nil
}

const sqlOperationDone = "DONE"

func (a *cloudSqlFailoverAttack) lookUpOperation(ctx context.Context, state *CloudSqlFailoverState) (*sqladmin.Operation, error) {
	client, err := a.clientProvider(ctx, state.ProjectID)
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to initialize Cloud SQL client for project %s", state.ProjectID), err)
	}
	op, err := client.GetOperation(ctx, state.ProjectID, state.OperationName)
	if err == nil && op == nil {
		err = errors.New("cloud sql returned no operation")
	}
	if err != nil {
		return nil, extension_kit.ToError(fmt.Sprintf("Failed to check operation \"%s\" of Cloud SQL instance \"%s\"", state.OperationName, state.InstanceName), err)
	}
	return op, nil
}

// finishSqlOperation marks the finished operation as reported and returns its error, if Cloud SQL reported one.
func finishSqlOperation(state *CloudSqlFailoverState, op *sqladmin.Operation) error {
	state.OperationDone = true
	if op.Error != nil && len(op.Error.Errors) > 0 {
		parts := make([]string, 0, len(op.Error.Errors))
		for _, e := range op.Error.Errors {
			parts = append(parts, fmt.Sprintf("%s: %s", e.Code, e.Message))
		}
		return extension_kit.ToError(fmt.Sprintf("Failover of Cloud SQL instance \"%s\" failed in GCP (operation \"%s\")", state.InstanceName, state.OperationName), errors.New(strings.Join(parts, "; ")))
	}
	return nil
}

func sqlTarget(state *CloudSqlFailoverState) string {
	return fmt.Sprintf("Cloud SQL instance %s/%s, operation %s", state.ProjectID, state.InstanceName, state.OperationName)
}

func sqlOutcomeMessage(state *CloudSqlFailoverState) string {
	return fmt.Sprintf("Cloud SQL instance \"%s\" failed over to its standby.", state.InstanceName)
}

func sqlMessages(level action_kit_api.MessageLevel, message string) *action_kit_api.Messages {
	return extutil.Ptr(action_kit_api.Messages{{Level: extutil.Ptr(level), Message: message}})
}

func mustHave(attrs map[string][]string, key string) string {
	v, ok := attrs[key]
	if !ok || len(v) == 0 {
		return ""
	}
	return v[0]
}

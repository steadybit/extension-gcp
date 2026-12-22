/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extcloudsql

import (
	"context"
	"google.golang.org/api/option"
	"google.golang.org/api/sqladmin/v1"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/extension-kit/extutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// sqlAnswering returns an attack whose Cloud SQL API answers the failover with the given operation.
func sqlAnswering(t *testing.T, operation string) cloudSqlFailoverAttack {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"settings":{"settingsVersion":"7"}}`))
			return
		}
		_, _ = w.Write([]byte(operation))
	}))
	t.Cleanup(server.Close)
	return cloudSqlFailoverAttack{clientProvider: func(ctx context.Context, _ string) (*sqladmin.Service, error) {
		return sqladmin.NewService(ctx, option.WithEndpoint(server.URL), option.WithoutAuthentication())
	}}
}

func TestCloudSqlFailover_Start_ReportsOperation(t *testing.T) {
	a := sqlAnswering(t, `{"name":"op-1","status":"PENDING"}`)
	result, err := a.Start(context.Background(), &CloudSqlFailoverState{ProjectID: "p", InstanceName: "db"})
	require.NoError(t, err)
	assert.Equal(t, `Failover triggered for Cloud SQL instance db. GCP runs it as operation "op-1" (status PENDING).`, (*result.Messages)[0].Message)
}

func TestCloudSqlFailover_Start_AlreadyFailed(t *testing.T) {
	a := sqlAnswering(t, `{"name":"op-1","status":"DONE","error":{"errors":[{"code":"INTERNAL","message":"no standby"}]}}`)
	_, err := a.Start(context.Background(), &CloudSqlFailoverState{ProjectID: "p", InstanceName: "db"})
	assert.ErrorContains(t, err, "INTERNAL: no standby")
}

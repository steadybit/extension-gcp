/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extmig

import (
	compute "cloud.google.com/go/compute/apiv1"
	"context"
	"google.golang.org/api/option"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/steadybit/action-kit/go/action_kit_api/v2"
	"github.com/steadybit/extension-kit/extutil"
	"github.com/stretchr/testify/assert"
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

// gcpAnswering returns client options for a server that answers every request with the given body.
func gcpAnswering(t *testing.T, body string) []option.ClientOption {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return []option.ClientOption{option.WithEndpoint(server.URL), option.WithoutAuthentication()}
}

func TestMigDelete_Start_ReportsOperation(t *testing.T) {
	tests := []struct {
		name, scope, body, want, wantErr string
	}{
		{name: "zonal", scope: "zonal", body: `{"name":"op-1","status":"RUNNING"}`, want: `GCP runs it as operation "op-1" (status RUNNING).`},
		{name: "regional", scope: "regional", body: `{"name":"op-1","status":"PENDING"}`, want: `GCP runs it as operation "op-1" (status PENDING).`},
		{name: "failed", scope: "zonal", body: `{"name":"op-1","status":"DONE","error":{"errors":[{"code":"QUOTA","message":"exceeded"}]}}`, wantErr: "QUOTA: exceeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := gcpAnswering(t, tt.body)
			a := &migDeleteInstancesAttack{
				zonalClientProvider: func(ctx context.Context, _ string) (zonalMigApi, func(), error) {
					c, err := compute.NewInstanceGroupManagersRESTClient(ctx, options...)
					return c, func() {}, err
				},
				regionalClientProvider: func(ctx context.Context, _ string) (regionalMigApi, func(), error) {
					c, err := compute.NewRegionInstanceGroupManagersRESTClient(ctx, options...)
					return c, func() {}, err
				},
			}
			result, err := a.Start(context.Background(), &MigDeleteInstancesState{ProjectID: "p", Scope: tt.scope, Location: "l", MigName: "mig", Instances: []string{"i-1"}})
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, (*result.Messages)[0].Message, tt.want)
		})
	}
}

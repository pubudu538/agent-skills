/*
 * Table tests for the policy.
 *
 * Worth writing during a migration specifically because they let you pin the
 * Synapse behavior you are replacing: one case per behavior the old mediator
 * had, including its error paths. That turns "we think this matches" into
 * something checkable, and it is far cheaper than discovering a difference
 * through a client bug report.
 */

package mypolicy

import (
	"context"
	"testing"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		params  map[string]interface{}
		wantErr bool
	}{
		{
			name:   "valid config",
			params: map[string]interface{}{"headerName": "X-Tenant"},
		},
		{
			name:    "missing headerName",
			params:  map[string]interface{}{},
			wantErr: true,
		},
		{
			name:    "empty headerName",
			params:  map[string]interface{}{"headerName": "   "},
			wantErr: true,
		},
		{
			name:    "wrong type",
			params:  map[string]interface{}{"headerName": 42},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.params)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestMode(t *testing.T) {
	p := &MyPolicy{headerName: "x-tenant"}
	mode := p.Mode()

	// Body modes are asserted deliberately: buffering is inherited by the whole
	// policy chain, so an accidental change here degrades every other policy on
	// the API. Pinning it makes that regression visible in review.
	if mode.RequestBodyMode != policy.BodyModeSkip {
		t.Errorf("RequestBodyMode = %v, want %v — buffering affects the whole chain",
			mode.RequestBodyMode, policy.BodyModeSkip)
	}
	if mode.RequestHeaderMode != policy.HeaderModeProcess {
		t.Errorf("RequestHeaderMode = %v, want %v",
			mode.RequestHeaderMode, policy.HeaderModeProcess)
	}
}

func TestGetPolicy(t *testing.T) {
	meta := policy.PolicyMetadata{
		APIName:    "TestAPI",
		APIVersion: "v1",
		AttachedTo: policy.LevelAPI,
	}

	p, err := GetPolicy(meta, map[string]interface{}{"headerName": "X-Tenant"})
	if err != nil {
		t.Fatalf("GetPolicy() unexpected error: %v", err)
	}
	if p == nil {
		t.Fatal("GetPolicy() returned nil policy")
	}

	// Bad config must fail at configuration time rather than per request.
	if _, err := GetPolicy(meta, map[string]interface{}{}); err == nil {
		t.Error("GetPolicy() accepted invalid config; expected an error")
	}
}

// Exercising the phase methods requires constructing the SDK context structs.
// Their exact construction depends on the sdk/core version you pinned, so build
// these against the version in go.mod — check the SDK's own tests, or the tests
// in github.com/wso2/gateway-controllers/policies/<any-policy>, for the current
// pattern rather than guessing at field names.
func TestOnRequestHeaders(t *testing.T) {
	t.Skip("fill in using the context construction pattern from your pinned sdk/core version")

	p := &MyPolicy{headerName: "x-tenant"}
	_ = p
	_ = context.Background()

	// Cases worth covering, mirroring the Synapse behavior being replaced:
	//   - required header present  -> UpstreamRequestHeaderModifications
	//   - required header absent   -> ImmediateResponse with the expected status
	//   - header name differing in case -> still matches (lowercase normalization)
	//   - Metadata written for the response phase to read
}

/*
 * Custom policy template for the WSO2 API Platform Gateway.
 *
 * Migrating a Synapse mediator or a Java class mediator? Rename the package and
 * the module (go.mod), then delete every phase you do not need — a phase you
 * keep but leave empty still costs the gateway a call, and a body phase you keep
 * unnecessarily forces the whole policy chain to buffer.
 */

package mypolicy

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// MyPolicy holds only immutable, precomputed configuration.
//
// One instance is shared across all concurrent requests on a route, so any
// mutable field here is a data race and can leak one caller's data into
// another's request. Per-request state belongs in SharedContext.Metadata,
// which is also the closest equivalent to a Synapse <property>.
type MyPolicy struct {
	headerName string
}

// GetPolicy is the factory the gateway calls once per route at configuration
// time — not per request. Precompute anything expensive here: compiled regexes,
// parsed templates, HTTP clients. This is the cheapest performance win
// available, since the work happens once instead of on every request.
func GetPolicy(
	metadata policy.PolicyMetadata,
	params map[string]interface{},
) (policy.Policy, error) {
	if err := Validate(params); err != nil {
		return nil, err
	}

	headerName, _ := params["headerName"].(string)

	slog.Debug("initializing my-policy",
		"api", metadata.APIName,
		"version", metadata.APIVersion,
		"attachedTo", metadata.AttachedTo,
	)

	return &MyPolicy{
		headerName: strings.ToLower(headerName),
	}, nil
}

// Validate rejects bad configuration before traffic reaches the policy.
//
// This is a repository convention rather than an SDK interface — the gateway
// will not call it for you, which is why GetPolicy calls it above. Most
// constraints belong in policy-definition.yaml, where the control plane
// enforces them before your Go runs; keep only cross-field rules here.
func Validate(params map[string]interface{}) error {
	headerName, ok := params["headerName"].(string)
	if !ok || strings.TrimSpace(headerName) == "" {
		return fmt.Errorf("headerName is required and must be a non-empty string")
	}
	return nil
}

// firstHeader returns the first value of a header, or "" if absent.
//
// Headers.Get returns []string because HTTP permits repeated headers, and almost
// every conversion wants a single value — so this helper appears in most policies,
// including the built-in ones. Names must be lowercase: the gateway normalizes
// them, so Get("Content-Type") does not match.
func firstHeader(h *policy.Headers, name string) string {
	if h == nil {
		return ""
	}
	if vals := h.Get(name); len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// Mode declares which phases this policy participates in. It is authoritative:
// the gateway reads it at chain-build time to decide whether to buffer bodies,
// and a phase you do not declare here is never invoked even if the method exists.
//
// Declare the narrowest mode that works. BodyModeBuffer makes the *entire* chain
// buffer, so one careless declaration slows down every other policy on the API.
// Synapse buffered unconditionally and hid this cost; here it is yours to manage.
func (p *MyPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip, // BodyModeBuffer to read/rewrite the body
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

// OnRequestHeaders runs before the request body is available.
//
// Synapse equivalents: <header>, <property scope="transport">, and the
// header-only parts of a class mediator's mediate(). Routing changes belong here
// too — Path, Host, Method, and UpstreamName are all settable at this phase
// because routing does not need the body.
func (p *MyPolicy) OnRequestHeaders(
	ctx context.Context,
	reqCtx *policy.RequestHeaderContext,
	params map[string]interface{},
) policy.RequestHeaderAction {
	// Headers are read-only here: Get, Has, GetAll, Iterate. Mutate by
	// returning modifications. Names are lowercase (HTTP/2 normalization) —
	// Java code that compared "Content-Type" case-sensitively silently stops
	// matching after migration.
	if !reqCtx.Headers.Has(p.headerName) {
		// A Synapse <makefault> or `return false` from a Java mediator becomes
		// an ImmediateResponse, which stops the rest of the chain. There is no
		// fault sequence to fall back on, so choose the status and body
		// deliberately — and keep the shape consistent across your policies,
		// or clients parsing error codes will see drift.
		return policy.ImmediateResponse{
			StatusCode: 400,
			Headers:    map[string]string{"content-type": "application/json"},
			Body:       []byte(fmt.Sprintf(`{"code":400,"message":"missing %s header"}`, p.headerName)),
		}
	}

	// Pass state to later policies and into the response phase. This map is the
	// analogue of a Synapse <property scope="default">.
	reqCtx.Metadata["myPolicy.seen"] = true

	return policy.UpstreamRequestHeaderModifications{
		HeadersToSet: map[string]string{
			"x-processed-by": "my-policy",
		},
		// HeadersToAppend map[string][]string
		// HeadersToRemove []string
		// Path, Host, Method *string
		// UpstreamName *string
		// QueryParametersToAdd map[string][]string
		// AnalyticsMetadata map[string]any
	}
}

// OnRequestBody receives the complete buffered request body.
//
// Requires RequestBodyMode: BodyModeBuffer in Mode(). Synapse equivalents:
// <payloadFactory>, <enrich>, <jsontransform>, and body-touching class mediators.
//
// Delete this method (and set BodyModeSkip) if you do not need the body.
func (p *MyPolicy) OnRequestBody(
	ctx context.Context,
	reqCtx *policy.RequestContext,
	params map[string]interface{},
) policy.RequestAction {
	// Always guard: a body may be absent (GET), empty, or unbuffered. Present
	// can be true with nil Content for a genuinely empty body.
	if reqCtx.Body == nil || !reqCtx.Body.Present || len(reqCtx.Body.Content) == 0 {
		return policy.UpstreamRequestModifications{} // zero value = passthrough
	}

	// Transform reqCtx.Body.Content here. For JSON field access, the SDK offers
	// utils.ExtractStringValueFromJsonpath and utils.SetValueAtJSONPath in
	// github.com/wso2/api-platform/sdk/core/utils — the closest thing to
	// Synapse's json-eval().

	return policy.UpstreamRequestModifications{
		// Body: transformed, // nil = passthrough; []byte{} = clear the body
	}
}

// OnResponseHeaders runs before the response body is available.
// Synapse equivalent: out-sequence header mediation.
func (p *MyPolicy) OnResponseHeaders(
	ctx context.Context,
	respCtx *policy.ResponseHeaderContext,
	params map[string]interface{},
) policy.ResponseHeaderAction {
	return policy.DownstreamResponseHeaderModifications{}
}

// OnResponseBody receives the complete buffered response body.
// Requires ResponseBodyMode: BodyModeBuffer. Can also change the status code.
func (p *MyPolicy) OnResponseBody(
	ctx context.Context,
	respCtx *policy.ResponseContext,
	params map[string]interface{},
) policy.ResponseAction {
	if respCtx.ResponseBody == nil || !respCtx.ResponseBody.Present {
		return policy.DownstreamResponseModifications{}
	}

	// State written during the request phase is still here.
	if seen, ok := respCtx.Metadata["myPolicy.seen"].(bool); ok && seen {
		slog.Info("my-policy completed",
			"requestID", respCtx.RequestID,
			"api", respCtx.APIName,
			"status", respCtx.ResponseStatus,
		)
	}

	return policy.DownstreamResponseModifications{
		// Body: transformed,
		// StatusCode: &code,
	}
}

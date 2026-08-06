# Worked conversions

Four complete conversions, source artifact to finished Go. Match the closest one and adapt
rather than starting from the template alone — these carry the idioms (parameter reads, the
first-header helper, error responses, cross-phase state) that the SDK reference only
describes in the abstract.

Contents:
- [Shared helper: reading one header value](#shared-helper-reading-one-header-value)
- [1. Synapse sequence → header-phase policy](#1-synapse-sequence--header-phase-policy)
- [2. Synapse payloadFactory/enrich → body-phase policy](#2-synapse-payloadfactoryenrich--body-phase-policy)
- [3. Java AbstractMediator → Go policy](#3-java-abstractmediator--go-policy)
- [4. Java AbstractHandler → both phases with shared state](#4-java-abstracthandler--both-phases-with-shared-state)
- [Conversion checklist](#conversion-checklist)

## Shared helper: reading one header value

`Headers.Get` returns `[]string`, because HTTP allows repeated headers. Nearly every
conversion wants the first value, so define this once per policy — the built-in policies do
the same:

```go
func firstHeader(h *policy.Headers, name string) string {
	if h == nil {
		return ""
	}
	if vals := h.Get(name); len(vals) > 0 {
		return vals[0]
	}
	return ""
}
```

Header names are lowercase in the gateway (HTTP/2 normalization). Look up `"x-tenant-id"`,
not `"X-Tenant-Id"`.

## 1. Synapse sequence → header-phase policy

**Source** — `Sequences/in-sequence/tenant-header.xml`. Note it does four things, not one:
reads a header, branches, injects two headers, and has an error path.

```xml
<sequence name="tenant-header-in" xmlns="http://ws.apache.org/ns/synapse">
    <property name="tenantId" expression="$trp:X-Tenant-Id" scope="default"/>
    <filter source="boolean(get-property('tenantId'))" regex="false">
        <then>
            <payloadFactory media-type="json">
                <format>{"code":400,"message":"X-Tenant-Id header is required"}</format>
            </payloadFactory>
            <property name="HTTP_SC" value="400" scope="axis2"/>
            <respond/>
        </then>
        <else>
            <header name="X-Routed-Tenant" expression="get-property('tenantId')" scope="transport"/>
            <header name="X-Gateway-Version" value="v2" scope="transport"/>
            <header name="X-Internal-Debug" action="remove" scope="transport"/>
        </else>
    </filter>
</sequence>
```

**Behavior spec:** request phase, headers only. Requires `X-Tenant-Id`; 400 with a JSON
body if absent. Otherwise copies it to `X-Routed-Tenant`, adds a static
`X-Gateway-Version`, strips `X-Internal-Debug`. Config: the source and target header names,
and the version value.

**Note first:** the `<header>` parts alone are `set-headers` + `remove-headers`. What makes
this tier 3 is the *required-header check with a specific error body*. If the user does not
need that 400, stop and hand them two built-ins.

**`tenantheader.go`**

```go
package tenantheader

import (
	"context"
	"fmt"
	"strings"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

type TenantHeaderPolicy struct {
	sourceHeader   string
	targetHeader   string
	gatewayVersion string
}

func GetPolicy(
	metadata policy.PolicyMetadata,
	params map[string]interface{},
) (policy.Policy, error) {
	if err := Validate(params); err != nil {
		return nil, err
	}
	source, _ := params["sourceHeader"].(string)
	target, _ := params["targetHeader"].(string)
	version, _ := params["gatewayVersion"].(string)

	// Lowercase once here rather than on every request.
	return &TenantHeaderPolicy{
		sourceHeader:   strings.ToLower(strings.TrimSpace(source)),
		targetHeader:   strings.ToLower(strings.TrimSpace(target)),
		gatewayVersion: version,
	}, nil
}

func Validate(params map[string]interface{}) error {
	for _, key := range []string{"sourceHeader", "targetHeader"} {
		v, ok := params[key].(string)
		if !ok || strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s is required and must be a non-empty string", key)
		}
	}
	return nil
}

// Headers only, request phase only. The Synapse sequence never touched the body,
// so everything else is Skip — declaring a body mode here would force the whole
// chain to buffer for no reason.
func (p *TenantHeaderPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *TenantHeaderPolicy) OnRequestHeaders(
	ctx context.Context,
	reqCtx *policy.RequestHeaderContext,
	params map[string]interface{},
) policy.RequestHeaderAction {
	tenantID := firstHeader(reqCtx.Headers, p.sourceHeader)

	// <filter> + <respond/> becomes ImmediateResponse, which stops the chain.
	// The body here deliberately reproduces the old <payloadFactory> output —
	// clients parsing `code` would otherwise break silently.
	if strings.TrimSpace(tenantID) == "" {
		return policy.ImmediateResponse{
			StatusCode: 400,
			Headers:    map[string]string{"content-type": "application/json"},
			Body: []byte(fmt.Sprintf(
				`{"code":400,"message":"%s header is required"}`, p.sourceHeader)),
		}
	}

	// The Synapse <property scope="default"> existed only to carry the value to
	// the next mediator. If nothing downstream needs it, drop it; kept here to
	// show the equivalent.
	reqCtx.Metadata["tenantId"] = tenantID

	return policy.UpstreamRequestHeaderModifications{
		HeadersToSet: map[string]string{
			p.targetHeader:       tenantID,
			"x-gateway-version":  p.gatewayVersion,
		},
		HeadersToRemove: []string{"x-internal-debug"},
	}
}
```

**`policy-definition.yaml`**

```yaml
name: tenant-header
version: v1.0.0
description: |
  Requires a tenant header on the request, copies it to an internal header, and
  strips debug headers before the request reaches the upstream.

parameters:
  type: object
  additionalProperties: false
  properties:
    sourceHeader:
      type: string
      x-wso2-policy-advanced-param: false
      description: Header carrying the tenant id on the incoming request.
      minLength: 1
      maxLength: 256
      pattern: "^[a-zA-Z0-9-_]+$"
      default: X-Tenant-Id
    targetHeader:
      type: string
      x-wso2-policy-advanced-param: false
      description: Header to copy the tenant id into for the upstream.
      minLength: 1
      maxLength: 256
      pattern: "^[a-zA-Z0-9-_]+$"
      default: X-Routed-Tenant
    gatewayVersion:
      type: string
      x-wso2-policy-advanced-param: true
      description: Value for the X-Gateway-Version header.
      maxLength: 64
      default: v2
  required:
    - sourceHeader
    - targetHeader

systemParameters:
  type: object
  properties: {}
```

## 2. Synapse payloadFactory/enrich → body-phase policy

**Source** — `Sequences/in-sequence/wrap-order.xml`

```xml
<sequence name="wrap-order-in" xmlns="http://ws.apache.org/ns/synapse">
    <property name="orderId" expression="json-eval($.order.id)" scope="default"/>
    <payloadFactory media-type="json">
        <format>{"meta":{"source":"gateway","orderId":"$1"},"payload":$2}</format>
        <args>
            <arg evaluator="xml" expression="get-property('orderId')"/>
            <arg evaluator="json" expression="$."/>
        </args>
    </payloadFactory>
    <header name="X-Order-Id" expression="get-property('orderId')" scope="transport"/>
</sequence>
```

**Behavior spec:** request phase, body required. Extracts `$.order.id`, wraps the original
body in an envelope with metadata, and echoes the id as a header. Errors if the body is not
valid JSON.

**The cost to state up front:** this needs `BodyModeBuffer`, which makes every policy on
this API buffer. Mention it — it is the difference the user will otherwise discover as a
p99 regression.

**`wraporder.go`** (factory and `Validate` follow example 1; the phase methods are the point)

```go
package wraporder

import (
	"context"
	"encoding/json"
	"fmt"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	"github.com/wso2/api-platform/sdk/core/utils"
)

type WrapOrderPolicy struct {
	idPath string // e.g. "$.order.id"
	source string // value for meta.source
}

// The body is needed on the request only. Headers are also processed because we
// set X-Order-Id — but note the id is extracted in the body phase, so the header
// is returned from OnRequestBody, and RequestHeaderMode stays Skip.
func (p *WrapOrderPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeSkip,
		RequestBodyMode:    policy.BodyModeBuffer,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *WrapOrderPolicy) OnRequestBody(
	ctx context.Context,
	reqCtx *policy.RequestContext,
	params map[string]interface{},
) policy.RequestAction {
	// Synapse would quietly no-op on an absent body. Be explicit about it.
	if reqCtx.Body == nil || !reqCtx.Body.Present || len(reqCtx.Body.Content) == 0 {
		return policy.UpstreamRequestModifications{}
	}

	// json-eval($.order.id) → ExtractStringValueFromJsonpath
	orderID, err := utils.ExtractStringValueFromJsonpath(reqCtx.Body.Content, p.idPath)
	if err != nil {
		return policy.ImmediateResponse{
			StatusCode: 400,
			Headers:    map[string]string{"content-type": "application/json"},
			Body: []byte(fmt.Sprintf(
				`{"code":400,"message":"could not read %s from request body"}`, p.idPath)),
		}
	}

	var original interface{}
	if err := json.Unmarshal(reqCtx.Body.Content, &original); err != nil {
		return policy.ImmediateResponse{
			StatusCode: 400,
			Headers:    map[string]string{"content-type": "application/json"},
			Body:       []byte(`{"code":400,"message":"request body is not valid JSON"}`),
		}
	}

	// The <payloadFactory> format string becomes an ordinary Go struct. Building
	// the envelope with encoding/json instead of string concatenation is what
	// makes this safe against injection through the extracted value — a real
	// weakness of format-string payload factories.
	wrapped, err := json.Marshal(struct {
		Meta struct {
			Source  string `json:"source"`
			OrderID string `json:"orderId"`
		} `json:"meta"`
		Payload interface{} `json:"payload"`
	}{
		Meta: struct {
			Source  string `json:"source"`
			OrderID string `json:"orderId"`
		}{Source: p.source, OrderID: orderID},
		Payload: original,
	})
	if err != nil {
		return policy.ImmediateResponse{
			StatusCode: 500,
			Headers:    map[string]string{"content-type": "application/json"},
			Body:       []byte(`{"code":500,"message":"failed to build request envelope"}`),
		}
	}

	// Body and headers can both be returned from the body phase.
	return policy.UpstreamRequestModifications{
		Body: wrapped,
		HeadersToSet: map[string]string{
			"x-order-id":   orderID,
			"content-type": "application/json",
		},
	}
}
```

To modify a field in place rather than wrap the whole body — the `<enrich>` case — unmarshal
into `map[string]interface{}`, call `utils.SetValueAtJSONPath(m, "$.order.status", "queued")`,
and marshal it back.

## 3. Java AbstractMediator → Go policy

**Source** — `AddCorrelationMediator.java`

```java
public class AddCorrelationMediator extends AbstractMediator {
    private String headerName;      // set from <property name="headerName" .../>
    private boolean overwrite;

    public boolean mediate(MessageContext mc) {
        org.apache.axis2.context.MessageContext axis2mc =
            ((Axis2MessageContext) mc).getAxis2MessageContext();
        Map headers = (Map) axis2mc.getProperty(
            org.apache.axis2.context.MessageContext.TRANSPORT_HEADERS);

        String existing = (String) headers.get(headerName);
        if (existing == null || existing.isEmpty() || overwrite) {
            String id = UUID.randomUUID().toString();
            headers.put(headerName, id);
            mc.setProperty("correlationId", id);
        } else {
            mc.setProperty("correlationId", existing);
        }
        return true;
    }

    public void setHeaderName(String headerName) { this.headerName = headerName; }
    public void setOverwrite(boolean overwrite)  { this.overwrite = overwrite; }
}
```

```xml
<class name="com.acme.gw.AddCorrelationMediator">
    <property name="headerName" value="X-Correlation-Id"/>
    <property name="overwrite" value="false"/>
</class>
```

**Behavior spec:** request phase, headers only. Ensures a correlation header exists,
generating a UUID when missing (or always, if `overwrite`), and publishes the value for
later mediators. Config: `headerName`, `overwrite`.

**Worth telling the user:** the gateway already generates an immutable correlation id,
available as `reqCtx.RequestID`. Using it instead of a fresh UUID gives correlation that
matches the gateway's own logs and analytics — a genuine improvement over the Java, and the
kind of thing that only surfaces if you read what the mediator was for rather than
transliterating it.

**`addcorrelation.go`**

```go
package addcorrelation

import (
	"context"
	"fmt"
	"strings"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// The Java mediator's instance fields become immutable struct fields. This is
// safe only because they are never written after GetPolicy: one instance serves
// all concurrent requests on the route, so a mutable field here would be a data
// race and could leak one caller's correlation id into another's request.
type AddCorrelationPolicy struct {
	headerName string
	overwrite  bool
}

// setHeaderName/setOverwrite become params; <property> children of <class>
// become policy-definition.yaml parameters.
func GetPolicy(
	metadata policy.PolicyMetadata,
	params map[string]interface{},
) (policy.Policy, error) {
	if err := Validate(params); err != nil {
		return nil, err
	}
	name, _ := params["headerName"].(string)
	overwrite, _ := params["overwrite"].(bool)

	return &AddCorrelationPolicy{
		headerName: strings.ToLower(strings.TrimSpace(name)),
		overwrite:  overwrite,
	}, nil
}

func Validate(params map[string]interface{}) error {
	name, ok := params["headerName"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return fmt.Errorf("headerName is required and must be a non-empty string")
	}
	if v, present := params["overwrite"]; present {
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("overwrite must be a boolean")
		}
	}
	return nil
}

func (p *AddCorrelationPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

// mediate() returning true becomes a modifications struct. Returning false
// would have become ImmediateResponse — this mediator never did.
func (p *AddCorrelationPolicy) OnRequestHeaders(
	ctx context.Context,
	reqCtx *policy.RequestHeaderContext,
	params map[string]interface{},
) policy.RequestHeaderAction {
	existing := firstHeader(reqCtx.Headers, p.headerName)

	correlationID := existing
	if strings.TrimSpace(existing) == "" || p.overwrite {
		// UUID.randomUUID() → the gateway's own request id, so logs, analytics,
		// and the upstream all agree on one value.
		correlationID = reqCtx.RequestID
	}

	// mc.setProperty(...) → Metadata, readable by later policies and in the
	// response phase.
	reqCtx.Metadata["correlationId"] = correlationID

	return policy.UpstreamRequestHeaderModifications{
		HeadersToSet: map[string]string{p.headerName: correlationID},
	}
}
```

## 4. Java AbstractHandler → both phases with shared state

**Source** — `LatencyStampHandler.java`

```java
public class LatencyStampHandler extends AbstractHandler {
    public boolean handleRequest(MessageContext mc) {
        mc.setProperty("reqStart", System.currentTimeMillis());
        String key = (String) mc.getProperty("api.ut.consumerKey");
        if (key == null) {
            mc.setProperty("ERROR_CODE", 401);
            return false;   // aborts, fault sequence renders the error
        }
        return true;
    }

    public boolean handleResponse(MessageContext mc) {
        Long start = (Long) mc.getProperty("reqStart");
        if (start != null) {
            long elapsed = System.currentTimeMillis() - start;
            Map headers = getTransportHeaders(mc);
            headers.put("X-Gateway-Latency", String.valueOf(elapsed));
        }
        return true;
    }
}
```

**Behavior spec:** both phases. Request: requires an authenticated consumer, 401 otherwise;
records a start timestamp. Response: stamps elapsed time as a header. State crosses phases.

This is the shape that maps most cleanly — `handleRequest`/`handleResponse` are already the
two phases. Two things change:

- `mc.getProperty("api.ut.consumerKey")` → `reqCtx.AuthContext`, which is populated by
  whichever auth policy ran earlier and is `nil` until one does. **Attach this policy after
  an auth policy in the chain**, or the check always fails.
- `return false` relied on the fault sequence to render the error. There is no fault
  sequence, so this policy now owns the 401 body.

**`latencystamp.go`**

```go
package latencystamp

import (
	"context"
	"strconv"
	"time"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

const metadataKeyStart = "latencystamp.start"

type LatencyStampPolicy struct {
	headerName string
}

func (p *LatencyStampPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeProcess, // handleResponse
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *LatencyStampPolicy) OnRequestHeaders(
	ctx context.Context,
	reqCtx *policy.RequestHeaderContext,
	params map[string]interface{},
) policy.RequestHeaderAction {
	// AuthContext is nil until an auth policy runs — so this policy must be
	// attached after one. A nil check here reads as "unauthenticated", which is
	// the same conclusion the Java drew from a null consumerKey.
	if reqCtx.AuthContext == nil {
		return policy.ImmediateResponse{
			StatusCode: 401,
			Headers:    map[string]string{"content-type": "application/json"},
			Body:       []byte(`{"code":900901,"message":"Unauthenticated request"}`),
		}
	}

	// mc.setProperty("reqStart", ...) → Metadata, which persists into the
	// response phase. Storing the time.Time directly avoids the millisecond
	// rounding the Java did.
	reqCtx.Metadata[metadataKeyStart] = time.Now()

	return policy.UpstreamRequestHeaderModifications{}
}

func (p *LatencyStampPolicy) OnResponseHeaders(
	ctx context.Context,
	respCtx *policy.ResponseHeaderContext,
	params map[string]interface{},
) policy.ResponseHeaderAction {
	start, ok := respCtx.Metadata[metadataKeyStart].(time.Time)
	if !ok {
		// The request phase short-circuited, or the key is absent. Same
		// defensive posture as the Java's null check.
		return policy.DownstreamResponseHeaderModifications{}
	}

	elapsed := time.Since(start).Milliseconds()

	return policy.DownstreamResponseHeaderModifications{
		HeadersToSet: map[string]string{
			p.headerName: strconv.FormatInt(elapsed, 10),
		},
		// Prefer this over a bespoke publisher: every action struct can carry
		// analytics metadata, and the gateway ships it with its own telemetry.
		AnalyticsMetadata: map[string]any{
			"gatewayLatencyMs": elapsed,
		},
	}
}
```

Note the header ends up on the *response to the client*
(`DownstreamResponseHeaderModifications`). If the Java handler was instead stamping a header
for the backend to read, that belongs in the request phase — the direction is easy to
reverse by accident, and both compile.

## Conversion checklist

Before handing back a converted policy, confirm:

- [ ] Every behavior in the source landed somewhere, or was flagged as dropped
- [ ] `Mode()` declares exactly the phases whose methods you implemented
- [ ] Body modes are `Skip` unless the body is genuinely read or written
- [ ] No mutable fields on the policy struct
- [ ] Body access guarded for nil / not-present / empty
- [ ] Header lookups use lowercase names
- [ ] Every `<makefault>`, `<respond/>`, and `return false` became an `ImmediateResponse`
      with a deliberate status and a body matching the old error shape
- [ ] All `.j2` placeholders, `policyAttributes`, and Java setters became parameters in
      `policy-definition.yaml`, with constraints
- [ ] Ordering dependencies stated (e.g. "attach after an auth policy")
- [ ] Tests pin the old behavior, including error paths
- [ ] Differences from the Synapse original written down for the user

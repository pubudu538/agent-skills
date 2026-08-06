# Go policy SDK reference

The contract a custom policy must satisfy, and how Synapse idioms translate into it.

Contents:
- [Module and import](#module-and-import)
- [The contract](#the-contract)
- [Declaring phases with Mode()](#declaring-phases-with-mode)
- [Phase interfaces](#phase-interfaces)
- [Contexts: what you can read](#contexts-what-you-can-read)
- [Actions: what you can return](#actions-what-you-can-return)
- [Translating Synapse idioms](#translating-synapse-idioms)
- [policy-definition.yaml](#policy-definitionyaml)
- [Pitfalls](#pitfalls)

## Module and import

```
// go.mod
module github.com/acme/policies/my-policy

go 1.26.2

require github.com/wso2/api-platform/sdk/core v0.2.15
```

```go
import policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
```

Check the latest `sdk/core` version rather than copying `v0.2.15` blindly. Helper
utilities live in `github.com/wso2/api-platform/sdk/core/utils`.

## The contract

Two things are mandatory. Everything else is opt-in by implementing an interface.

**1. An exported `GetPolicy` factory.** The gateway calls this once per route at
configuration time, not per request:

```go
func GetPolicy(metadata policy.PolicyMetadata, params map[string]interface{}) (policy.Policy, error)
```

`PolicyMetadata` carries `RouteName`, `APIId`, `APIName`, `APIVersion`, and `AttachedTo`
(`policy.LevelAPI` or `policy.LevelRoute`). Use it to precompute anything expensive —
compiled regexes, parsed templates, HTTP clients. Per-request work belongs in the phase
methods, and doing it in the factory instead is the single biggest performance win
available.

**2. `Mode()`**, the only method on the base `policy.Policy` interface:

```go
type Policy interface {
	Mode() ProcessingMode
}
```

Hub policies also define `Validate(params map[string]interface{}) error`. That is a
repository convention for early config rejection, not an SDK interface — useful, but not
required, and the SDK will not call it for you.

## Declaring phases with Mode()

`Mode()` is authoritative: the gateway reads it at chain-build time to decide whether to
buffer bodies and which Envoy `ext_proc` modes to request. A phase you do not declare is
never invoked, even if you implemented its method.

```go
func (p *MyPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess, // or HeaderModeSkip
		RequestBodyMode:    policy.BodyModeBuffer,    // or BodyModeSkip / BodyModeStream
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}
```

- `HeaderModeSkip` / `HeaderModeProcess`
- `BodyModeSkip` — never see the body
- `BodyModeBuffer` — the complete body, assembled before your method runs
- `BodyModeStream` — chunk by chunk

**Declare the narrowest mode that works.** If any policy in a chain asks to buffer a body,
the whole chain buffers — so one careless `BodyModeBuffer` slows down every other policy on
that API. This is the cost Synapse hid from you by buffering unconditionally, and it is
worth stating in a migration plan whenever a body-touching policy is introduced.

## Phase interfaces

Implement only what you need:

```go
OnRequestHeaders(ctx, reqCtx *RequestHeaderContext, params) RequestHeaderAction
OnResponseHeaders(ctx, respCtx *ResponseHeaderContext, params) ResponseHeaderAction
OnRequestBody(ctx, reqCtx *RequestContext, params) RequestAction
OnResponseBody(ctx, respCtx *ResponseContext, params) ResponseAction
```

Corresponding interfaces: `RequestHeaderPolicy`, `ResponseHeaderPolicy`, `RequestPolicy`,
`ResponsePolicy`.

Streaming variants embed the buffered one as a fallback, because the gateway drops to
buffered mode if any policy in the chain cannot stream:

```go
type StreamingResponsePolicy interface {
	ResponsePolicy
	OnResponseBodyChunk(ctx, respCtx *ResponseStreamContext, chunk *StreamBody, params) StreamingResponseAction
	NeedsMoreResponseData(accumulated []byte) bool
}
```

Streaming has a hard limitation worth knowing before you choose it: once a chunk has been
flushed downstream, status and headers are committed, so a mid-stream error cannot become
a clean HTTP error — `ImmediateResponse` is ignored and the stream is aborted. Only
stream when the payload is large enough that buffering is the bigger problem.

## Contexts: what you can read

`RequestContext` (body phase) exposes `Headers`, `Body`, `Path`, `Method`, `Authority`,
`Scheme`, `Vhost`, `Downstream`, `Upstream`, and embeds `*SharedContext`.

`ResponseContext` exposes the request side read-only (`RequestHeaders`, `RequestBody`,
`RequestPath`, `RequestMethod`) plus `ResponseHeaders`, `ResponseBody`, `ResponseStatus`.

`SharedContext` is where the cross-cutting data lives:

| Field | Use |
|---|---|
| `Metadata map[string]interface{}` | Inter-policy state, persists request → response. The Synapse property equivalent. |
| `RequestID` | Correlation id, gateway-generated and immutable. |
| `APIId`, `APIName`, `APIVersion`, `APIContext`, `APIKind` | API identity. |
| `OperationPath` | The *pattern*, e.g. `/pets/{id}` — as opposed to `Path`, the resolved request path. |
| `AuthContext` | Populated by auth policies; nil until one runs. Read claims/scopes here. |
| `ProjectID` | |

`Headers` is read-only through methods — `Get(name) []string`, `Has(name) bool`,
`GetAll() map[string][]string`, `Iterate(fn)`. Mutate by returning an action, not by
writing to the map. (Convenience writers like `SetDownstreamHeader` exist on the contexts
for the downstream/upstream snapshots; returning modifications is the clearer path.)

`Body` has `Content []byte`, `Present bool`, `EndOfStream bool`. Always check `Present`
before reading `Content` — a body may be absent or unbuffered, and `Present` true still
allows nil `Content` for an empty body.

`Downstream.Request` is a snapshot of the client request *before* any policy mutated it.
Use it when you need the original; use the live `Headers` when your decision must reflect
what earlier policies in the chain already changed.

## Actions: what you can return

Each phase returns a sealed interface with two shapes: modify and continue, or
short-circuit.

**Header phases**

`UpstreamRequestHeaderModifications`:
`HeadersToSet map[string]string`, `HeadersToAppend map[string][]string`,
`HeadersToRemove []string`, `UpstreamName *string`, `UpstreamSlot *UpstreamSlot`,
`Path *string`, `Host *string`, `Method *string`,
`QueryParametersToAdd map[string][]string`, `QueryParametersToRemove []string`,
`AnalyticsMetadata map[string]any`, `DynamicMetadata`, `AnalyticsHeaderFilter`.

Routing fields are valid here precisely because routing does not need the body.

`DownstreamResponseHeaderModifications`: the header/analytics fields, no routing.

**Body phases**

`UpstreamRequestModifications` — everything above plus `Body []byte`.
`DownstreamResponseModifications` — `Body []byte`, `StatusCode *int`, header/analytics fields.

Body semantics: `nil` means passthrough, `[]byte{}` means clear the body. Returning a
zero-value struct (`policy.UpstreamRequestModifications{}`) is the idiomatic "do nothing".

**Short-circuit, valid from any phase**

```go
return policy.ImmediateResponse{
	StatusCode: 403,
	Headers:    map[string]string{"content-type": "application/json"},
	Body:       []byte(`{"code":900908,"message":"Forbidden"}`),
}
```

`ImmediateResponse` stops chain execution. It is the replacement for `<makefault>`,
`<drop/>`, and static `<respond/>`.

**Streaming** — `ForwardRequestChunk`, `ForwardResponseChunk`, `TerminateResponseChunk`.

## Translating Synapse idioms

| Synapse | Go |
|---|---|
| `<property name="x" scope="default"/>` | `reqCtx.Metadata["x"] = v` |
| `get-property('x')` | `reqCtx.Metadata["x"]` |
| `get-property('api.ut.userName')` | `reqCtx.AuthContext` |
| `$ctx:apiName`, `get-property('API_NAME')` | `reqCtx.APIName` |
| `$ctx:REST_FULL_REQUEST_PATH` | `reqCtx.Path` |
| `json-eval($.order.id)` | `utils.ExtractStringValueFromJsonpath(reqCtx.Body.Content, "$.order.id")` |
| writing a JSON field | `utils.SetValueAtJSONPath(m, "$.order.id", v)` |
| `$trp:Content-Type` | `reqCtx.Headers.Get("content-type")` (lowercase) |
| XPath over XML | `encoding/xml`, or reconsider — see the XSLT row in the mediator map |
| `<log>` | `slog.Info(...)` from `log/slog` |
| fault sequence | `return policy.ImmediateResponse{...}` in each policy |
| `mc.getPayloadJSON()` | `json.Unmarshal(reqCtx.Body.Content, &v)` |

Header names are lowercase in the gateway (HTTP/2 normalization). Synapse code that
compared `Content-Type` case-sensitively will silently stop matching — a quiet failure
worth grepping for during migration.

## policy-definition.yaml

The parameter contract, expressed as JSON Schema. The control plane renders the UI from
it and validates config against it before your Go ever runs, so putting real constraints
here saves you writing them twice.

```yaml
name: my-policy
version: v1.0.0
description: |
  What this policy does, in one or two sentences.

parameters:
  type: object
  additionalProperties: false
  properties:
    headerName:
      type: string
      x-wso2-policy-advanced-param: false
      description: Name of the header to inspect.
      minLength: 1
      maxLength: 256
      pattern: "^[a-zA-Z0-9-_]+$"
    mode:
      type: string
      enum: [strict, lenient]
      default: strict
  required:
    - headerName

systemParameters:
  type: object
  properties: {}
```

- `x-wso2-policy-advanced-param: true` tucks a parameter behind "advanced" in the UI.
- `anyOf: [{required: [request]}, {required: [response]}]` is the house pattern for
  "configure at least one phase".
- `systemParameters` are operator-set (deployment-wide), not API-author-set.
- Nesting config under `request:` / `response:` objects is the convention when a policy
  acts in both phases — follow it so your policy reads like the built-ins.

## Pitfalls

**Compiled in, not hot-deployed.** Policies are compiled into the gateway image by the
Gateway Builder. Adding or changing one means `ap gateway image build` and a redeploy.
Teams used to dropping a JAR into `repository/components/lib` need to know their release
process changes.

**One instance, many requests.** `GetPolicy` returns one instance per route, shared across
concurrent requests. Never store per-request state on the struct — that is a data race and
a cross-request data leak. Per-request state goes in `SharedContext.Metadata`. Note that
hub policies commonly return a package-level singleton (`var ins = &Policy{}`), which only
works because they keep no mutable state.

**`params` is passed per call.** Read config from the `params` argument in phase methods
rather than assuming what the factory captured, so behavior tracks the attachment site.

**Body may not be there.** Guard `reqCtx.Body == nil || !reqCtx.Body.Present ||
len(reqCtx.Body.Content) == 0` before touching content. GET requests are the obvious case;
unbuffered streaming is the one that bites later.

**No fault flow.** Nothing catches a panic into a tidy 500 for you. Handle errors where
they happen and return a deliberate `ImmediateResponse`.

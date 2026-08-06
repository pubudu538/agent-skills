---
name: synapse-to-go-policy-migration
description: >-
  Convert existing WSO2 Synapse mediation code and custom Java mediator/handler code into
  a working Go policy for the WSO2 API Platform Gateway (the Go/Envoy gateway in API
  Manager 4.7+, as opposed to the Synapse-based Classic/Universal Gateway). Given a
  Synapse sequence XML, an operation-policy `.j2` template, a custom policy spec, or a
  Java class extending AbstractMediator or AbstractHandler, this produces a complete,
  buildable policy directory — Go source, go.mod, policy-definition.yaml, tests — plus the
  build.yaml entry and the API attachment snippet needed to deploy it. Use this skill
  whenever the user points at Synapse XML, a `.j2` policy, or Java mediator/handler source
  and wants it turned into a Go policy or custom policy for the API Platform Gateway or
  Policy Hub; when they ask what a Synapse mediator "maps to" or "becomes" on the new
  gateway; when they want to scaffold or write a custom Go gateway policy at all; or when
  they are assessing whether existing mediation can run on the Go gateway. Trigger it even
  without the word "migrate" — "convert this sequence", "port this mediator to Go", "here's
  my class mediator, make it a policy", "what replaces our PayloadFactory", and "can this
  run on the new gateway?" are all in scope.
---

# Synapse / Java → Go policy conversion

Convert mediation code the user already has into a policy that compiles into an API
Platform Gateway image. The deliverable is working code, not advice about code.

## Read the source first

Never convert from the artifact's name or the user's summary of it. Read the actual file.
Synapse sequences routinely do more than their name suggests — a sequence called
`addHeader.xml` often also sets properties, branches on a payload field, and has an error
path — and every one of those behaviors has to land somewhere in the Go policy or be
explicitly dropped with the user's agreement.

If the user names a file, read it. If they name a directory or an API project, find the
mediation artifacts first — [references/inventory-and-verify.md](references/inventory-and-verify.md)
has the layouts and search commands.

## Why this is a rewrite, not a transliteration

Synapse gives every message a `MessageContext` flowing through an ordered mediator tree,
with XPath/JSONPath, properties, and callouts available anywhere. The API Platform Gateway
runs a **Go policy chain** over fixed phases: a policy declares which phases it
participates in, receives a typed context, and returns a typed *action*.

Three consequences shape every conversion:

- **Phases are declared, not implicit.** You choose up front whether you see headers,
  the body, or both, on request, response, or both.
- **Body access is expensive and opt-in.** Synapse buffered unconditionally. Here,
  declaring `BodyModeBuffer` forces buffering for the *entire* policy chain on that API.
  Read a body only if the logic genuinely needs it, and say so when it does.
- **There is no fault sequence.** Synapse had one global error path. Each Go policy
  handles its own failures by returning `ImmediateResponse`. Error-response shape drifts
  from the old gateway unless you deliberately reproduce it — the single most common silent
  regression in these migrations.

So work from *behavior*, not syntax: what does this mediation observably do to a request
or response, and how do I express that in the phase model?

## Workflow

### 1. Extract a behavior spec

From the source, write down — briefly, for yourself and to show the user:

- **Flow and phase**: request, response, or both? Headers only, or is the body touched?
- **Inputs read**: which headers, body fields, properties, auth claims, API metadata
- **Effects**: headers set/removed, body rewritten, path/host/method changed, upstream
  switched, request short-circuited
- **Conditions**: every `<filter>`, `<switch>`, or Java `if` that changes the outcome
- **Error paths**: what `<makefault>`, a fault sequence, or `return false` produced — status
  code *and* body shape
- **Configuration**: `.j2` `{{placeholders}}`, `policyAttributes`, `<class>` `<property>`
  children, or fields read from config. These become the policy's parameters.

This spec is what you convert. It also makes the gaps visible before you write Go.

### 2. Check whether a built-in already does it

Before writing any Go, check [references/mediator-map.md](references/mediator-map.md).
Roughly half of real-world Synapse mediation is already a Policy Hub policy —
`set-headers`, `remove-headers`, `request-rewrite`, `host-rewrite`, `json-xml-mediator`,
`log-message`, `respond`, `cors`, `advanced-ratelimit`, the auth policies.

This is worth the two minutes every time. A built-in is versioned, tested, and upgraded by
WSO2; a custom policy is the user's to maintain forever. If a built-in covers the behavior,
say so and give the config instead of code — that is a better outcome than a working
conversion, even though it looks like less work.

If a built-in covers most of it, name the specific gap and convert only the gap.

### 3. Confirm it belongs at the gateway at all

A few Synapse constructs have no Go gateway equivalent, and no amount of Go fixes that:
`<iterate>`/`<aggregate>`, `<clone>`, `<foreach>`, multi-backend orchestration,
XSLT/XQuery, `<cache>` (there is no general HTTP response cache policy), XSD validation,
message stores and processors, scheduled tasks, transactions, non-HTTP transports, and
SOAP envelope mediation. The full list is in
[references/mediator-map.md](references/mediator-map.md).

If the source contains one of these, stop and say so plainly before writing code. Options
are keeping that API on the Classic Gateway, or moving the logic to WSO2 Micro Integrator,
Ballerina, or a service. Producing a Go policy that silently omits an `<iterate>` is worse
than producing nothing, because it looks finished.

For Java specifically, some code is better kept than rewritten — proprietary libraries,
HSM bindings, JDBC-heavy logic. That path (wrap it as an HTTP service, attach
`interceptor-service`) is in [references/java-migration.md](references/java-migration.md),
along with a tiebreaker for choosing. Default to converting; reach for the interceptor when
the code's value is in dependencies you cannot reimplement.

### 4. Write the policy

Read [references/worked-examples.md](references/worked-examples.md) — four complete
conversions with the source artifact and the resulting Go side by side:

1. Synapse sequence: conditional header injection with an error path
2. Synapse `<payloadFactory>`/`<enrich>`: body transformation
3. Java `AbstractMediator`: a class mediator with configuration properties
4. Java `AbstractHandler`: request *and* response phases sharing state

Match the closest example rather than starting from scratch — they establish the idioms
(parameter handling, the first-header helper, error responses, `Metadata` for cross-phase
state) that the SDK reference only describes abstractly.

Then scaffold the four files. [assets/policy-template/](assets/policy-template/) is a
compiling starting point:

```
<policy-name>/
├── go.mod                    # module path + require github.com/wso2/api-platform/sdk/core
├── <policyname>.go           # package, GetPolicy factory, Mode(), phase methods
├── policy-definition.yaml    # parameters as JSON Schema — the config contract
└── <policyname>_test.go      # table tests pinning the old behavior
```

Use [references/go-policy-sdk.md](references/go-policy-sdk.md) for the exact contract:
factory signature, phase interfaces, every action struct and its fields, what each context
exposes, and a Synapse-idiom translation table.

Four things to get right, because they are where conversions actually break:

- **`Mode()` must match the phases you implemented.** A phase you do not declare is never
  invoked, even though the method exists and compiles. Silent no-op.
- **Declare the narrowest body mode that works** — `BodyModeSkip` unless the logic reads
  or rewrites the body.
- **No mutable state on the policy struct.** One instance is shared across all concurrent
  requests on a route. A Synapse mediator instance tolerated cached fields; here the same
  pattern is a data race and can leak one caller's data into another's response. Immutable
  values precomputed in `GetPolicy` are correct and encouraged. Per-request state goes in
  `SharedContext.Metadata` — the direct analogue of a Synapse `<property>`.
- **Guard the body**: `reqCtx.Body == nil || !reqCtx.Body.Present || len(...) == 0`.

Put real constraints in `policy-definition.yaml` — the control plane validates against it
before your Go runs, so anything expressed there does not need re-checking in code.

### 5. Build and attach

Custom policies compile into the gateway image. There is no hot-deploy equivalent to
dropping a JAR in `repository/components/lib`, so the team's release process changes —
worth stating explicitly.

```yaml
# build.yaml
version: v1
gateway:
  version: 1.0.4
policies:
  - name: my-policy
    filePath: policies/my-policy                 # local policy
  - name: set-headers
    gomodule: github.com/wso2/gateway-controllers/policies/set-headers@v1.1.0
```

```bash
ap gateway image build
```

Attach per API in `gateway.yaml`, at API level or per operation:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
spec:
  policies:
    - name: my-policy
      version: v1
      params:
        headerName: X-Tenant
```

When API Manager is the control plane, policies are attached from the Publisher against
the API Platform Gateway environment instead of hand-edited YAML — but the policy must
already be in the gateway image, so the build still comes first.

### 6. Verify parity

Conversion is done when the same request produces the same observable response on both
gateways. Diff status, headers, and body; test the error paths, not just the happy path.
[references/inventory-and-verify.md](references/inventory-and-verify.md) has the checklist
and the quiet failure modes — error-body shape drift, header case sensitivity (the gateway
lowercases header names, so Java code comparing `Content-Type` stops matching), empty
bodies, and p99 latency on APIs that gained a buffering policy.

## What to hand back

Lead with the code, since that is the deliverable. Structure it as:

1. **The behavior spec** — two or three lines confirming what you read the source to do.
   This is the user's chance to catch a misreading before reviewing generated code.
2. **The policy files**, complete and buildable, with file paths.
3. **The build.yaml entry and attachment snippet.**
4. **Behavior differences from the Synapse original** — call these out even when small.
   Error body shape, header casing, buffering cost, anything intentionally dropped. A
   conversion presented as exact when it is not is the failure mode that reaches production.
5. **What to test**, tied to the error paths and conditions in the spec.

When the answer is "you don't need a custom policy for this," say that first and give the
built-in's configuration instead.

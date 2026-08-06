# Migrating custom Java mediators and handlers

Synapse let you drop a JAR into `repository/components/lib` and reference a class from a
sequence. Nothing equivalent exists on the API Platform Gateway: it runs Go compiled into
the gateway image, and there is no JVM in the data path. So every Java extension takes one
of two routes.

Contents:
- [Recognizing what you have](#recognizing-what-you-have)
- [Choosing a route](#choosing-a-route)
- [Route A — rewrite in Go](#route-a--rewrite-in-go)
- [Route B — keep the Java behind interceptor-service](#route-b--keep-the-java-behind-interceptor-service)
- [The interceptor contract](#the-interceptor-contract)
- [What does not survive either route](#what-does-not-survive-either-route)

## Recognizing what you have

**Class mediators** extend `AbstractMediator` and are invoked from a sequence:

```xml
<class name="com.acme.gw.SignPayloadMediator">
  <property name="keyAlias" value="prod-signing"/>
</class>
```

```java
public class SignPayloadMediator extends AbstractMediator {
    public boolean mediate(MessageContext mc) { ... return true; }
}
```

`return false` aborts the flow — that becomes an `ImmediateResponse` in Go.

**Handlers** extend `AbstractHandler` (or the APIM extension handler) and are wired into
the API's `<handlers>` block, running for every request to that API:

```java
public class TenantResolverHandler extends AbstractHandler {
    public boolean handleRequest(MessageContext mc) { ... }
    public boolean handleResponse(MessageContext mc) { ... }
}
```

The `handleRequest`/`handleResponse` split maps cleanly onto the request and response
phases, so handlers are usually easier to port than they look. A handler applied to every
API is also a hint that the behavior belongs at API or gateway level, not per operation.

Read the class before classifying it. The name rarely tells you whether it does string
manipulation or opens a JDBC connection, and that difference decides the route.

## Choosing a route

Read the Java and ask what it actually touches.

**Rewrite in Go (tier 3)** when the logic is self-contained: reading and setting headers,
inspecting or rewriting a JSON/XML body, computing a value from the request, validating
something, calling one HTTP service. Most custom mediators in the wild are this. Go gives
you in-process execution with no extra network hop, no second deployable, and no new
failure mode.

**Keep the Java (tier 4)** when the code's value is in what it depends on:

- proprietary or licensed Java libraries you cannot reimplement
- HSM, smartcard, or vendor crypto SDKs with Java-only bindings
- JDBC access to schemas with real logic behind them
- an in-house Java library that is itself maintained and evolving
- large, well-tested, business-critical code where a rewrite is the bigger risk

The honest tiebreaker: **would you rewrite this code from scratch today?** If yes, port it
to Go. If it exists because someone spent months getting it right against a dependency you
do not control, keep it and pay the network hop.

Do not let "we can keep the Java" become the default. Every interceptor is another service
to deploy, monitor, secure, and scale, sitting synchronously in the request path. A
20-line header mediator does not deserve that.

## Route A — rewrite in Go

Map the pieces mechanically, then simplify:

| Java / Synapse | Go |
|---|---|
| `mediate(MessageContext)` | `OnRequestHeaders` or `OnRequestBody` |
| `handleRequest` / `handleResponse` | request phase / response phase methods |
| `return false` | `return policy.ImmediateResponse{...}` |
| `return true` | return a modifications struct (zero value = no change) |
| `<property>` on the `<class>` element | `params` + `policy-definition.yaml` |
| `mc.getProperty(...)` / `setProperty(...)` | `reqCtx.Metadata[...]` |
| `((Axis2MessageContext) mc).getAxis2MessageContext()` transport headers | `reqCtx.Headers` and header modifications |
| `mc.getEnvelope()` / payload access | `reqCtx.Body.Content` |
| `log.info(...)` (Commons Logging) | `slog.Info(...)` |
| instance fields set from properties | precompute in `GetPolicy` |
| `init()` / `destroy()` | factory-time setup; no destroy hook |

Two things to get right, because they are the common Java-to-Go mistakes here:

- **Instance fields.** A Synapse mediator instance was effectively per-configuration and
  Java devs often cached mutable state on it. A Go policy instance is shared across
  concurrent requests. Mutable struct fields are a data race and can leak one caller's
  data into another's request. Immutable precomputed values are fine and encouraged.
- **Body access is opt-in.** `mc.getEnvelope()` always worked because Synapse buffered
  everything. In Go you must declare `BodyModeBuffer` in `Mode()`, and that decision costs
  the whole chain. If the mediator only read a header, do not declare body mode.

Start from [../assets/policy-template/](../assets/policy-template/) rather than an empty
directory — it already has the factory, `Mode()`, the phase methods, the schema, and a test.

## Route B — keep the Java behind interceptor-service

Wrap the existing logic in a small HTTP service and attach the `interceptor-service`
policy. The mediator body usually moves over close to unchanged; what changes is how it
gets its input — a JSON request instead of a `MessageContext`.

```yaml
policies:
  - name: interceptor-service
    version: v1
    params:
      endpoint: https://payload-signer.internal:8443/api/v1
      request:
        includeRequestHeaders: true
        includeRequestBody: true
        passthroughOnError: false
      timeoutMillis: 5000
```

Parameters worth deciding deliberately rather than defaulting:

- `endpoint` — the gateway POSTs to `{endpoint}/handle-request` and
  `{endpoint}/handle-response`.
- `includeRequestBody` / `includeResponseBody` — sending the body forces buffering. Leave
  them off when the interceptor only needs headers.
- `passthroughOnError` — **the availability decision.** `false` fails the request when the
  interceptor is unreachable; `true` lets traffic through unmediated. For a signing or
  authorization interceptor, `true` is a security hole. For enrichment, it may be exactly
  right. Make the user choose consciously.
- `timeoutMillis` — default 5000, max 60000. This is added to every request's latency
  budget. Set it to something you would actually accept.
- `tlsSkipVerify` — development only.
- `maxResponseSize` (system parameter) — responses over the limit count as a failure.

Operational consequences to state in the plan: the interceptor is now a synchronous
dependency of the API, so it needs its own deployment, health checks, autoscaling, TLS,
and network policy. Co-locate it with the gateway to keep the hop cheap.

## The interceptor contract

The gateway POSTs JSON describing the request and expects JSON describing what to change.
The interceptor can mutate headers and body, rewrite the path, route to a dynamic
endpoint, or short-circuit with a direct response — the same capability surface a Go
policy has.

Confirm the exact request/response field names against the `interceptor-service` policy
documentation for the version you are pinning before writing the service, since the shape
is versioned with the policy:

```
github.com/wso2/gateway-controllers → docs/interceptor-service/<version>/docs/interceptor-service.md
```

If the team previously used APIM's Synapse-based interceptor or Choreo Connect
interceptors, the concept carries over but the payload shape does not — check, do not
assume.

## What does not survive either route

Some Java extensions depend on Synapse itself, not just on Java. Neither route saves them,
and a migration plan should name them as redesign rather than porting work:

- code calling `mc.getEnvironment().send(...)` to inject new messages into the flow
- clone/iterate/aggregate orchestration built in Java
- anything using Synapse message stores, processors, or the task scheduler
- transaction management across backends
- custom Axis2 transport listeners or senders (JMS, VFS, mail)
- WS-Security / WS-* header processing via Rampart
- code manipulating SOAP envelopes as SOAP rather than as bytes

These correspond to tier 5 in [mediator-map.md](mediator-map.md): keep on the Classic
Gateway, or move to WSO2 Micro Integrator, Ballerina, or a dedicated service.

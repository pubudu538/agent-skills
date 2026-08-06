# Synapse construct → API Platform Gateway mapping

Contents:
- [How to use this file](#how-to-use-this-file)
- [Header and property mediators](#header-and-property-mediators)
- [Payload and transformation mediators](#payload-and-transformation-mediators)
- [Flow control mediators](#flow-control-mediators)
- [Routing and endpoint mediators](#routing-and-endpoint-mediators)
- [Security, throttling, and caching](#security-throttling-and-caching)
- [Observability mediators](#observability-mediators)
- [Extension mediators](#extension-mediators)
- [No gateway equivalent (tier 5)](#no-gateway-equivalent-tier-5)
- [APIM Carbon handlers](#apim-carbon-handlers)
- [Policy Hub catalog](#policy-hub-catalog)

## How to use this file

Find the Synapse construct, read the target and the tier, then check the note — the notes
carry the semantic differences that cause production surprises, which matters more than
the mapping itself.

Tiers: **1** built-in policy, **2** compose built-ins, **3** custom Go policy,
**4** keep Java behind `interceptor-service`, **5** no gateway equivalent.

## Header and property mediators

| Synapse | Target | Tier | Notes |
|---|---|---|---|
| `<header name="X" value="Y"/>` | `set-headers` | 1 | `mode: set` overwrites, `mode: append` preserves existing values. |
| `<header name="X" action="remove"/>` | `remove-headers` | 1 | Name matching is case-insensitive. |
| `<property scope="transport"/>` | `set-headers` | 1 | Transport-scope properties *are* HTTP headers. |
| `<property scope="default"/>` (or `synapse`) | `SharedContext.Metadata` in a Go policy | 3 | This is the real analogue of a Synapse property: a `map[string]interface{}` that persists from the request phase into the response phase, so policies can pass state to each other. Not settable from config — needs a policy to write it. |
| `<property scope="axis2"/>` | usually nothing | 1 | Most axis2 properties tune the Synapse transport (`FORCE_HTTP_1.0`, `NO_ENTITY_BODY`, `messageType`). Envoy handles these concerns itself. `messageType`/`ContentType` switching → `json-xml-mediator`. |
| `<property name="REST_URL_POSTFIX"/>` | `request-rewrite` | 1 | Path/query rewriting is first-class. |

## Payload and transformation mediators

| Synapse | Target | Tier | Notes |
|---|---|---|---|
| `<payloadFactory>` | custom Go policy, body phase | 3 | Build the new body in Go and return it as `UpstreamRequestModifications.Body`. Declare `RequestBodyMode: BodyModeBuffer`. |
| `<enrich>` | custom Go policy, body phase | 3 | For JSON, `utils.SetValueAtJSONPath` and `utils.ExtractStringValueFromJsonpath` cover most enrich source/target pairs. |
| `<jsontransform>` | custom Go policy | 3 | Plain Go `encoding/json`. |
| JSON ⇄ XML via `messageType` property | `json-xml-mediator` | 1 | Set `downstreamPayloadFormat` / `upstreamPayloadFormat`. Validates `Content-Type` and fails the request if it disagrees — stricter than Synapse, which coerced silently. |
| `<xslt>`, `<xquery>`, `<fastXSLT>` | custom Go policy, or tier 5 | 3 / 5 | No XSLT engine in the gateway and no Go equivalent worth trusting for non-trivial stylesheets. Simple structural transforms: rewrite in Go. Substantial stylesheets: keep them in an integration runtime or behind `interceptor-service`. Do not promise a faithful XSLT port. |
| `<validate>` (JSON schema) | `json-schema-guardrail` | 1 | |
| `<validate>` (XSD) | tier 5 | 5 | No XSD validation. Validate at the backend or in an integration layer. |
| `<datamapper>` | tier 5 | 5 | Tooling-bound to Integration Studio. Redesign. |
| `<smooks>` | tier 5 | 5 | |

## Flow control mediators

| Synapse | Target | Tier | Notes |
|---|---|---|---|
| `<filter>`, `<switch>` | Go `if`/`switch` inside one policy | 3 | The policy chain has no branching construct — conditionals live inside a policy. When the condition is just "which operation is this?", attach different policies per operation in `gateway.yaml` instead and skip the code entirely. |
| `<sequence key="..."/>` | a Go function, or another policy in the chain | 3 | Reusable sequences become either a function call or a separately attached policy. |
| `<call-template>` / `<template>` | a Go function with parameters | 3 | |
| `<respond/>` | `respond` policy, or `ImmediateResponse` | 1 / 3 | Static response → `respond`. Computed → return `policy.ImmediateResponse` from any phase. |
| `<drop/>` | `ImmediateResponse` | 3 | There is no "silently discard" — the client always gets a response. Pick a status code deliberately. |
| `<makefault>` + fault sequence | `ImmediateResponse` per policy | 3 | **The biggest structural change.** Synapse's single fault sequence caught errors from anywhere in the flow. Here every policy handles its own failures and returns its own error response. To keep error bodies consistent across policies, define the shape once in a shared helper — otherwise each policy invents its own and clients see drift. |
| `<log>` in a fault sequence | `log-message` + policy-level `slog` | 1 | |
| `<throttle>` | `basic-ratelimit` / `advanced-ratelimit` | 1 | |
| `<loopback/>` | no equivalent | — | An artifact of Synapse's in/out flow split. The Go gateway's request → upstream → response pipeline makes it meaningless. |

## Routing and endpoint mediators

| Synapse | Target | Tier | Notes |
|---|---|---|---|
| `<send>` to a named endpoint | `dynamic-endpoint` | 1 | Routes to a named upstream defined on the API. |
| Endpoint selection by header/content | `dynamic-endpoint`, or custom Go | 1 / 3 | Config-driven selection → the policy. Logic-driven → set `UpstreamName` on the returned modifications. |
| `<address>` / `<http>` endpoint URI templates | `request-rewrite` + `host-rewrite` | 2 | Path/query via `request-rewrite`, `:authority` via `host-rewrite`. |
| Load-balance endpoint | Envoy upstream config | 1 | Gateway-level concern, not a policy. For LLM backends, `model-round-robin` / `model-weighted-round-robin`. |
| Failover endpoint | Envoy retry/outlier detection | 1 | Configure on the gateway, not in a policy. |
| `<callout>` / blocking `<call>` (single, enrichment) | custom Go policy with an HTTP client | 3 | Doable: call out from a phase method and merge the result. Budget for the added latency — you are inside the request path, so set an explicit timeout. |
| `<call>` fanning out to several backends | tier 5 | 5 | Orchestration. Not gateway work. |
| URL rewriting / `<rewrite>` | `request-rewrite` | 1 | |
| HTTP redirect responses | `redirect` | 1 | |

## Security, throttling, and caching

| Synapse / APIM feature | Target | Tier | Notes |
|---|---|---|---|
| OAuth2/JWT validation handler | `jwt-auth` | 1 | Populates `AuthContext`, which later policies read. |
| API key auth | `api-key-auth` | 1 | |
| Basic auth | `basic-auth` | 1 | |
| Opaque token introspection | `opaque-token-auth` | 1 | RFC 7662. |
| Backend JWT generation (JWT to backend) | `backend-jwt` | 1 | |
| Subscription validation | `subscription-validation` | 1 | |
| Scope / role checks | `jwt-auth` claims config, or custom Go reading `AuthContext` | 1 / 3 | |
| CORS handler | `cors` | 1 | |
| `<cache>` mediator | tier 5 (or `semantic-cache` for LLM) | 5 | There is **no general-purpose HTTP response cache policy**. `semantic-cache` is vector-similarity caching for LLM responses — not a substitute. Put an HTTP cache in front of the gateway or at the backend. Flag this explicitly; it surprises people. |
| Advanced throttling policies (tiers) | `advanced-ratelimit` | 1 | Supports GCRA and fixed-window, multi-dimensional quotas, Redis backends. Tier definitions do not port automatically — re-express the limits. |
| `<entitlementService>`, XACML | tier 5 | 5 | Call the PDP from a custom Go policy if you must, but treat it as a redesign. |
| AWS SigV4 signing of backend calls | `aws-authentication` | 1 | |
| Payload signing / HSM / in-house crypto | tier 4 | 4 | Keep the Java. |
| HMAC validation of inbound webhooks | `websub-hmac-auth` | 1 | |
| PII redaction | `pii-masking-regex` | 1 | |

## Observability mediators

| Synapse | Target | Tier | Notes |
|---|---|---|---|
| `<log level="full"/>` | `log-message` | 1 | `request.payload`, `request.headers`, `response.*`, plus `excludeHeaders`. Logging the payload forces body buffering. |
| `<log>` with custom properties | `log-message`, or `slog` in a custom policy | 1 / 3 | Policies log with `log/slog`; structured JSON is the house style. |
| Custom analytics publishing | `AnalyticsMetadata` on any returned action | 3 | Every action struct carries `AnalyticsMetadata map[string]any`. Use it instead of writing your own publisher. |
| Restricting headers in analytics | `analytics-header-filter` | 1 | |
| `<class>` mediator used only for logging | `log-message` | 1 | Common in the wild — check before assuming tier 3/4. |

## Extension mediators

| Synapse | Target | Tier | Notes |
|---|---|---|---|
| `<script language="js">` | custom Go policy | 3 | Usually small and mechanical to port. |
| `<script>` with `mc.getPayloadJSON()` | custom Go policy | 3 | `reqCtx.Body.Content` + `encoding/json`. |
| `<class name="com.acme.MyMediator"/>` | custom Go policy, or `interceptor-service` | 3 / 4 | Decide with [java-migration.md](java-migration.md). |
| `<bean>`, `<ejb>`, `<spring>` | tier 4 | 4 | These exist to reach into a Java object graph. Keep it as a service. |
| `<dblookup>`, `<dbreport>` | custom Go policy with a DB driver, or tier 4 | 3 / 4 | Possible in Go, but a synchronous DB call in the request path is a latency and connection-pool risk. Prefer caching the lookup or moving it off the hot path. |
| `<event>`, `<publishEvent>` | custom Go policy | 3 | |
| Custom Synapse mediator extension JARs | tier 3 or 4 | 3 / 4 | |

## No gateway equivalent (tier 5)

These have no counterpart and no reasonable workaround inside a Go policy. Recommend
keeping the API on the Classic Gateway, or moving the logic to WSO2 Micro Integrator,
Ballerina, or a purpose-built service.

- `<iterate>` / `<aggregate>` — split a message, mediate parts, recombine
- `<clone>` — parallel branches over one message
- `<foreach>`
- `<transaction>` — distributed/JTA transactions
- Message stores, message processors, store-and-forward, guaranteed delivery
- `<task>` — scheduled tasks
- Proxy services, inbound endpoints
- Non-HTTP transports: JMS, VFS/FTP, mail, TCP/UDP, FIX, MQTT, RabbitMQ
- WS-Security, WS-ReliableMessaging, WS-Addressing processing
- SOAP-specific mediation: `<enrich>` on SOAP envelopes, header blocks, MTOM/SwA
  handling. The Go gateway proxies SOAP as opaque HTTP but does not mediate the envelope.
- `<cache>` — general HTTP response caching

## APIM Carbon handlers

Handlers in an API's `<handlers>` block (`org.wso2.carbon.apimgt.gateway.handlers.*`)
are Synapse-gateway-specific and mostly become built-in gateway behavior rather than
policies you attach:

| Handler | Target |
|---|---|
| `security.APIAuthenticationHandler` | `jwt-auth` / `api-key-auth` / `basic-auth` / `opaque-token-auth` |
| `throttling.ThrottleHandler` | `advanced-ratelimit` |
| `common.APIMgtLatencyStatsHandler`, analytics handlers | native gateway analytics |
| `security.CORSRequestHandler` | `cors` |
| `security.thrift.ThriftAuthenticationHandler` | tier 5 |
| Custom `AbstractHandler` subclasses | tier 3 or 4 — see [java-migration.md](java-migration.md) |

A custom handler that ran for *every* API is a signal: what it did is probably a
gateway-level or API-level policy applied broadly, not a per-operation policy. Say so, as
it changes how the migration is scoped.

## Policy Hub catalog

Built-in policies available from the Policy Hub
(`github.com/wso2/gateway-controllers/policies/<name>`). Verify the current version before
pinning — each is versioned independently and older versions stay available.

**Security** — `jwt-auth`, `api-key-auth`, `basic-auth`, `opaque-token-auth`,
`backend-jwt`, `subscription-validation`, `cors`, `aws-authentication`,
`websub-hmac-auth`, `mcp-auth`, `mcp-authz`

**Traffic control** — `basic-ratelimit`, `advanced-ratelimit`, `token-based-ratelimit`,
`llm-cost-based-ratelimit`, `mcp-ratelimit`

**Transformation** — `set-headers`, `remove-headers`, `request-rewrite`, `host-rewrite`,
`dynamic-endpoint`, `json-xml-mediator`, `redirect`, `respond`, `interceptor-service`

**Observability** — `log-message`, `analytics-header-filter`

**Guardrails / content** — `json-schema-guardrail`, `regex-guardrail`, `url-guardrail`,
`content-length-guardrail`, `word-count-guardrail`, `sentence-count-guardrail`,
`pii-masking-regex`, `semantic-prompt-guard`, `aws-bedrock-guardrail`,
`azure-content-safety-content-moderation`, `granite-guardian-prompt-injection`,
`nvidia-nemoguard-content-safety`

**AI / LLM** — `prompt-decorator`, `prompt-template`, `prompt-compressor`,
`semantic-cache`, `semantic-tool-filtering`, `llm-cost`, `llm-header-router`,
`model-round-robin`, `model-weighted-round-robin`, and the `openai-to-*` transformers
(anthropic, azure-openai, bedrock, gemini, mistral)

**MCP** — `mcp-acl-list`, `mcp-rewrite`, `mcp-auth`, `mcp-authz`, `mcp-ratelimit`

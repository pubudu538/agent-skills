# Inventory and verification

Contents:
- [Where Synapse artifacts live](#where-synapse-artifacts-live)
- [Search commands](#search-commands)
- [Reading an APIM custom policy](#reading-an-apim-custom-policy)
- [What to record per artifact](#what-to-record-per-artifact)
- [Verifying parity](#verifying-parity)

## Where Synapse artifacts live

**Exported API project** (`apictl export api`, or an unzipped API archive) — usually the
best source, because it is self-contained:

```
<api-project>/
├── api.yaml                  # API metadata; check `apiPolicies`, `operationPolicies`,
│                             # `mediationPolicies`, `corsConfiguration`, tier names
├── Definitions/swagger.yaml
├── Policies/                 # custom operation policies: <name>.j2 + <name>.yaml
├── Sequences/                # in/out/fault sequence XML
│   ├── in-sequence/
│   ├── out-sequence/
│   └── fault-sequence/
└── Client-certificates/
```

**A running APIM (Classic/Universal Gateway) installation:**

```
<APIM_HOME>/repository/deployment/server/synapse-configs/default/
├── api/                      # deployed API Synapse configs — check <handlers>
├── sequences/                # global and shared sequences
├── endpoints/
├── local-entries/
└── proxy-services/

<APIM_HOME>/repository/deployment/server/
├── webapps/ , axis2/
└── ...
<APIM_HOME>/repository/components/lib/      # custom mediator / handler JARs  ← tier 3/4
<APIM_HOME>/repository/components/dropins/  # custom OSGi bundles
```

**Tenant-scoped and global policies in the registry:**

```
/_system/governance/apimgt/applicationdata/provider/<tenant>/...
/_system/governance/apimgt/customsequences/{in,out,fault}/
```

Also worth checking, because they hide mediation that the API project does not show:
`deployment.toml` (custom handler declarations, global sequence config), and
`velocity_template.xml` — a customized velocity template means mediation was injected into
*every* API on the gateway, which is easy to miss and expensive to discover late.

## Search commands

Run these from the APIM home or the project root and adapt paths as needed.

Find every custom Java extension in play:

```bash
grep -rl "org.apache.synapse.mediators.AbstractMediator\|org.apache.synapse.rest.AbstractHandler" --include=*.java .
```

Find class mediators and handlers referenced from configuration:

```bash
grep -rhoE '<class name="[^"]+"' --include=*.xml . | sort -u
```

```bash
grep -rhoE 'class="org\.wso2\.carbon\.apimgt[^"]*"|class="com\.[^"]*"' --include=*.xml . | sort -u
```

Inventory which mediators are actually used, ranked by frequency — this tells you where the
migration effort concentrates:

```bash
grep -rhoE '<(payloadFactory|enrich|xslt|xquery|script|class|iterate|aggregate|clone|foreach|cache|dblookup|dbreport|callout|call|send|filter|switch|throttle|validate|property|header|log|respond|drop|makefault|sequence|datamapper|smooks)\b' --include=*.xml . | tr -d '<' | sort | uniq -c | sort -rn
```

Flag the tier-5 constructs directly, since these drive the redesign conversation:

```bash
grep -rlE '<(iterate|aggregate|clone|foreach|cache|transaction|xslt|xquery|datamapper|smooks)\b' --include=*.xml .
```

Find custom operation policies:

```bash
find . -name "*.j2" -o -path "*/Policies/*" -name "*.yaml" | sort
```

Check for a customized global template:

```bash
find . -name velocity_template.xml
```

## Reading an APIM custom policy

A custom operation policy is a pair of files. The specification YAML:

```yaml
category: Mediation
name: addTenantHeader
version: v1
displayName: Add Tenant Header
description: Adds the resolved tenant as a request header
applicableFlows:
  - request
  - response
  - fault
supportedGateways:
  - Synapse
supportedApiTypes:
  - HTTP
policyAttributes:
  - name: headerName
    displayName: Header Name
    description: Name of the header to add
    validationRegex: "^([a-zA-Z_][a-zA-Z0-9_-]*)$"
    type: String
    required: true
```

And the Synapse template (`.j2`), where `{{attributeName}}` interpolates the attributes:

```xml
<property action="set" name="{{headerName}}" value="{{headerValue}}" scope="transport"/>
```

These translate to the Go gateway well, because the shape already matches:

- `policyAttributes` → the `parameters` JSON Schema in `policy-definition.yaml`
  (`validationRegex` → `pattern`, `required` → the `required` list, `type` → schema type)
- `applicableFlows` → which phases you declare in `Mode()`
- `supportedGateways: [Synapse]` → confirms this policy is Classic-Gateway-only today and
  needs migrating at all
- the `.j2` body → the mediation to classify

A `.j2` containing only `<property scope="transport">` or `<header>` is tier 1 —
`set-headers` covers it with no code. Read the template before assuming a custom policy
needs a custom policy.

## What to record per artifact

For each item, capture enough that the classification is checkable by someone else:

- **Path and line** of the mediation (`Sequences/in-sequence/enrich.xml:14`)
- **Flow**: request, response, or fault
- **Scope**: one operation, one API, all APIs on the gateway (a global sequence or
  customized velocity template)
- **Observable behavior**: what a client would notice if it were removed
- **Touches the body?** This drives the buffering cost on the new gateway
- **External dependencies**: databases, HSMs, HTTP callouts, JARs
- **Tier** and **target**

Scope matters more than it first appears. A mediation applied to all APIs via a global
sequence becomes an API-level or gateway-level policy attachment, and if you classify it
per operation the estimate will be wrong by the number of APIs you have.

## Verifying parity

Migration is done when the same request produces the same observable response. Run both
gateways side by side and compare.

Cover, for each migrated artifact:

- **Status code**, on the happy path and on every error path the mediation could produce
- **Response headers** — presence, value, and count for appended headers
- **Body** — byte-exact where the mediation is deterministic; structurally where it is not
- **Error body shape** — this is the most likely regression. Synapse fault sequences
  produced a house error format; per-policy `ImmediateResponse` will not match it unless
  you deliberately reproduce it. Clients parsing error codes will break silently.
- **Auth failures** — 401 vs 403, and the error payload
- **Rate limit behavior** — the response at the limit, and `Retry-After` if clients use it
- **Latency**, specifically p99 on APIs that gained a body-buffering policy. This is where
  a migration that passes functional tests still fails in production.

Worth testing explicitly, because they are quiet failures rather than loud ones:

- **Header case sensitivity** — the gateway normalizes header names to lowercase; Java code
  that compared `Content-Type` case-sensitively stops matching
- **Empty and absent bodies** — GET with no body, `Content-Length: 0`, chunked encoding
- **Large bodies** — where buffering limits bite
- **Content-Type disagreement** — `json-xml-mediator` rejects a mismatch that Synapse
  coerced silently, so requests that previously "worked" may now fail correctly and
  loudly. This is an improvement, but it is a behavior change to communicate.

A short script that replays a request set against both base URLs and diffs status,
selected headers, and normalized body is worth more than a long manual checklist, and it
can be rerun after every iteration of the gateway image.

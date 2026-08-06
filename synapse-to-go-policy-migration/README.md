# Synapse → Go Policy Migration (Claude Code skill)

Convert existing WSO2 **Synapse mediation** and **custom Java mediator/handler** code into a
**Go policy** for the WSO2 **API Platform Gateway** (the Go/Envoy gateway in API Manager
4.7+, as distinct from the Synapse-based Classic/Universal Gateway).

You point Claude at a file you already have — a sequence XML, an operation-policy `.j2`, a
class extending `AbstractMediator` or `AbstractHandler` — and get back a complete,
buildable policy directory plus the commands to compile it into a gateway image and attach
it to an API.

---

## What you get out

For each converted artifact:

```
my-policy/
├── go.mod                    # module path + require github.com/wso2/api-platform/sdk/core
├── mypolicy.go               # GetPolicy factory, Mode(), phase methods
├── policy-definition.yaml    # parameters as JSON Schema (the config contract + UI)
└── mypolicy_test.go          # table tests pinning the original behavior
```

Plus, in the reply:

- a **behavior spec** — what Claude read your source to do, so you can catch a misreading
  before reviewing code
- the **`build.yaml` entry** and the **`gateway.yaml` attachment snippet**
- **behavior differences** from the Synapse original (error-body shape, header casing,
  buffering cost, anything intentionally dropped)
- **what to test**

---

## Prerequisites

**To generate the policy** — just [Claude Code](https://claude.com/claude-code). Nothing else.

**To build and deploy it:**

| Requirement | Why |
|---|---|
| `ap` CLI | WSO2 API Platform CLI — builds the gateway image and applies APIs |
| Docker | `ap gateway image build` requires it and fails fast without it |
| Go 1.26.2+ | Optional locally, for `go mod tidy` and running the generated tests |
| API Platform Gateway | APIM 4.7+ with the gateway as a deployment target, or a standalone gateway |

Custom policies are **compiled into the gateway image**. There is no hot-deploy equivalent
to dropping a JAR into `repository/components/lib` — if your release process assumes that,
it changes.

---

## Install

The skill is a folder. Copy it to either location:

```bash
# Available in every project (personal)
cp -r synapse-to-go-policy-migration ~/.claude/skills/
```

```bash
# Shared with a team via the repo
mkdir -p .claude/skills && cp -r synapse-to-go-policy-migration .claude/skills/
```

Start (or restart) Claude Code in that directory. Verify it loaded:

```bash
ls ~/.claude/skills/synapse-to-go-policy-migration/SKILL.md
```

---

## How to run it

Just describe what you want in plain language and include the **path to your file**. The
skill triggers on its own — you do not need to name it.

```
Convert Sequences/in-sequence/tenant-header.xml into a Go policy
for the API Platform Gateway.
```

```
I have a custom Java mediator at src/main/java/com/acme/gw/SignPayloadMediator.java.
Turn it into a Go policy I can add to the platform gateway.
```

```
Here's our operation policy: Policies/addTenantHeader.j2 and
Policies/addTenantHeader.yaml. What does this become on the new gateway?
```

You can also point it at a whole directory or exported API project and it will find the
mediation artifacts first:

```
Look at this exported API project in ./petstore-api and convert the
mediation to Go policies.
```

Or invoke it explicitly by name:

```
/synapse-to-go-policy-migration convert Sequences/in-sequence/wrap-order.xml
```

**Give it real file paths, not descriptions.** The skill is built to read your actual source
rather than work from a summary, because Synapse sequences routinely do more than their name
suggests — a sequence called `addHeader.xml` often also sets properties, branches on a
payload field, and has an error path. Each of those has to land in the Go policy or be
explicitly flagged as dropped.

---

## End-to-end walkthrough

### 1. Convert

```
Convert Sequences/in-sequence/tenant-header.xml to a Go policy.
```

Claude reads the file, summarizes the behavior, and writes the four files. Review the
behavior spec first — if it misread the source, that is the cheapest possible moment to fix
it.

### 2. Place the policy in your gateway project

```bash
mkdir -p policies
cp -r /path/to/generated/tenant-header policies/
```

### 3. Declare it in `build.yaml`

```yaml
version: v1
gateway:
  version: 1.0.4
policies:
  - name: tenant-header
    filePath: policies/tenant-header                 # your local policy
  - name: jwt-auth
    gomodule: github.com/wso2/gateway-controllers/policies/jwt-auth@v1.3.0
```

`filePath` policies are local and not resolved through Go modules. Everything else is
pulled from the Policy Hub.

### 4. Run the tests (optional but worth it)

```bash
cd policies/tenant-header && go mod tidy && go test ./...
```

The generated tests pin the *original* Synapse behavior, so they are the fastest check that
the conversion matches what you had.

### 5. Build the gateway image

```bash
ap gateway image build
```

Docker must be running. The build compiles your policy into the Policy Engine binary and
produces a gateway image containing every policy declared in `build.yaml`.

### 6. Attach the policy to an API

In the API's `gateway.yaml`, at API level or per operation:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: petstore-v1
spec:
  displayName: PetStore
  version: v1
  context: /petstore
  upstream:
    main:
      url: https://petstore.example.com
  policies:
    - name: tenant-header
      version: v1
      params:
        sourceHeader: X-Tenant-Id
        targetHeader: X-Routed-Tenant
  operations:
    - method: GET
      path: /pet/{petId}
```

```bash
ap gateway apply -f gateway.yaml
```

When **API Manager is your control plane**, attach the policy from the Publisher against the
API Platform Gateway environment instead of editing YAML — but the policy must already be in
the gateway image, so steps 3–5 still come first.

### 7. Verify parity

Send the same requests to the old and new gateways and diff status, headers, and body. Test
the **error paths**, not just the happy path — see below.

---

## What converts, and what doesn't

The skill sorts every artifact into one of five outcomes and tells you which:

| Outcome | Meaning |
|---|---|
| **Built-in policy** | A Policy Hub policy already does this — you get config, not code |
| **Compose built-ins** | Two or more hub policies chained give the same behavior |
| **Custom Go policy** | Real logic that fits the phase model — this is the conversion path |
| **Keep the Java** | Worth preserving (licensed libs, HSM, JDBC) — runs as a service behind the `interceptor-service` policy |
| **Not gateway work** | No Go gateway equivalent — keep on Classic Gateway, or move to Micro Integrator / Ballerina / a service |

Expect the first outcome often. Roughly half of real-world Synapse mediation is already a
built-in (`set-headers`, `remove-headers`, `request-rewrite`, `host-rewrite`,
`json-xml-mediator`, `log-message`, `respond`, `cors`, `advanced-ratelimit`, the auth
policies). The skill checks before writing code, because a hub policy is versioned and
maintained by WSO2 while a custom policy is yours forever.

**Has no equivalent on the Go gateway** — the skill stops and says so rather than emitting a
policy that looks finished:

`<iterate>` / `<aggregate>` · `<clone>` · `<foreach>` · multi-backend orchestration ·
XSLT / XQuery · `<cache>` (there is **no** general HTTP response cache policy —
`semantic-cache` is LLM vector-similarity caching, not a substitute) · XSD validation ·
`<datamapper>` · message stores and processors · scheduled tasks · transactions · non-HTTP
transports (JMS, VFS, mail) · WS-Security / WS-\* · SOAP envelope mediation

---

## Differences from Synapse worth knowing before you start

These are the migration's real content, and the skill flags them per conversion:

**There is no fault sequence.** Synapse had one global error path. Each Go policy now owns
its own failures via `ImmediateResponse`. Error-body shape drifts from the old gateway unless
deliberately reproduced — **the most common silent regression.** Clients parsing an error
`code` field break without anything looking broken.

**Body access is opt-in and costs the whole chain.** Synapse buffered unconditionally. Here,
a policy that reads the body declares `BodyModeBuffer`, and that forces buffering for *every*
policy on that API. Watch p99 on APIs that gain one.

**Header names are lowercase.** The gateway normalizes them (HTTP/2). Java code comparing
`"Content-Type"` case-sensitively silently stops matching.

**Policy instances are shared across concurrent requests.** A Synapse mediator instance
tolerated cached mutable fields; the same pattern in Go is a data race and can leak one
caller's data into another's response. Per-request state belongs in `SharedContext.Metadata`
— the direct analogue of a Synapse `<property>`.

**Attachment order matters.** A policy reading `AuthContext` must be attached *after* an auth
policy, or it always sees `nil`.

---

## Troubleshooting

**The skill didn't trigger.** Include a file path and say "convert" or "Go policy". Or invoke
it by name: `/synapse-to-go-policy-migration`. Confirm the folder is at
`~/.claude/skills/synapse-to-go-policy-migration/` with `SKILL.md` inside, and restart Claude
Code.

**`go mod tidy` fails on the SDK version.** The generated `go.mod` pins an `sdk/core` version
that was current when the skill was written. Check
[wso2/api-platform](https://github.com/wso2/api-platform) for the latest `sdk/core` release
and update the `require` line.

**`ap gateway image build` fails immediately.** Docker isn't running. The CLI validates this
up front. Also confirm `build.yaml` is in the working directory or passed via `--path`.

**The policy builds but does nothing at runtime.** Almost always `Mode()`: a phase you did
not declare is never invoked, even though the method exists and compiles. Check that
`RequestHeaderMode` / `RequestBodyMode` / `ResponseHeaderMode` / `ResponseBodyMode` match
the methods you implemented.

**The policy can't see the request body.** `Mode()` needs `BodyModeBuffer` for that phase,
and the code must guard `Body == nil || !Body.Present || len(Body.Content) == 0`.

**A header lookup never matches.** Use lowercase (`"content-type"`, not `"Content-Type"`).

**`AuthContext` is nil.** No auth policy ran before this one. Reorder the attachment.

---

## What's in the skill

| File | Contents |
|---|---|
| `SKILL.md` | The conversion workflow Claude follows |
| `references/worked-examples.md` | Four complete conversions, source → Go, side by side |
| `references/go-policy-sdk.md` | SDK contract: factory, `Mode()`, phases, action structs, contexts |
| `references/mediator-map.md` | Every Synapse mediator and Carbon handler → its target |
| `references/java-migration.md` | Reading `AbstractMediator`/`AbstractHandler`; rewrite vs. keep-as-service |
| `references/inventory-and-verify.md` | Where artifacts live, search commands, parity checklist |
| `assets/policy-template/` | Compiling scaffold to start from |

The reference material is grounded in the actual
[wso2/api-platform](https://github.com/wso2/api-platform) SDK source
(`sdk/core/policy/v1alpha2`) and the
[wso2/gateway-controllers](https://github.com/wso2/gateway-controllers) Policy Hub
implementations, not from documentation prose.

---

## A note on reviewing the output

Treat generated policies as a **first draft to review**, not finished code — especially the
error-response bodies (do they match what your clients parse today?) and the `Mode()`
declaration (does it match the phases actually implemented?). The generated tests pin the
original behavior and are the fastest way to find a gap.

Verify against your own APIs before production. The conversion is only done when the same
request produces the same observable response on both gateways.

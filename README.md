
<p align="center"><img src="docs/public/logo.svg" width="64" height="64" alt="logo" /></p>

<h1 align="center">Courier — Universal Game SDK</h1>

<p align="center">[English](README.md) | [中文](README.zh.md)</p>

> **A universal SDK for integrating common game services across engines and platforms.**
>
> Courier is a universal SDK for games. It exposes one set of interfaces for account, authentication, player, messaging, announcements, customer support, payments, mail, redeem codes, real-name verification, remote configuration, branding, and diagnostics across game engines and platforms such as Unity, Unreal, Cocos, Godot, WeChat Mini Program, and LayaBox.

Courier means messenger: it is not any single business feature. It delivers service capabilities to the game client on the game's behalf.

<p align="center">
<a href="https://cuihairu.github.io/courier/"><img src="https://img.shields.io/badge/docs-blue" alt="docs"></a> <a href="https://github.com/cuihairu/courier/releases"><img alt="Status" src="https://img.shields.io/badge/status-in%20development-orange"></a> <img src="https://img.shields.io/badge/TypeScript-3178C6?logo=typescript&logoColor=white" alt="TypeScript" /> <img src="https://img.shields.io/badge/Go-00ADD8?logo=go&logoColor=white" alt="Go" /> <img src="https://img.shields.io/badge/Node.js-339933?logo=nodedotjs&logoColor=white" alt="Node.js" /> <img src="https://img.shields.io/badge/license-Apache%202.0-blue.svg" alt="License: Apache-2.0" />
</p>

```text
 Service capabilities (Providers): account · announcements · support · messaging ·
 payments · real-name · config · branding · diagnostics · mail · redeem
                             │
                             ▼ pickup
                       Courier (the messenger)
                             │
                             ▼ delivery
                       Game Client
        Unity / Unreal / Cocos / Godot / Mini Program / Layabox
```

## Scenario

A game company runs multiple games (MMO, card, tower defense, ...). Each game used to build its own account, announcement, support, and payment systems. Players had to register again in every game, and the operations team switched between separate back offices.

Courier addresses this:

```text
Player's view:
  register one account → sign in to any game → payments per game → unified support

Operations' view:
  one contract covers the common capabilities of all games → each game opts in as
  needed → data flows across games
```

## Design Principle: SDK Contract > Everything

The contract is the constitution. The gateway, providers, and backend services are all its implementers. Adding an engine means adding an adapter, not redesigning the SDK.

**Provider principle: provided by default, replaceable, and disableable.** The backend of every capability is a pluggable provider. Courier ships a set of implementations that work out of the box, but whether to connect one, which vendor to use, and whether to swap it are decided by the integrator's configuration. No hard binding, no forced dependency: a capability that is not connected degrades gracefully instead of raising errors.

## Architecture: Five Layers

```text
SDK Contract      The common contract for every SDK (types, error codes, protocol);
                  consistent across clients; ratified at M0
Core             Engine-independent core logic (lifecycle state machine, session,
                  cache, retry, serialization)
Platform Adapter Platform adaptation (Unity/Unreal/Cocos/Godot/Mini Program:
                  lifecycle, storage, networking; no business logic allowed)
Service Provider Provider interfaces + default implementations (pluggable:
                  self-hosted / third-party / disabled)
Gateway          Player-facing API gateway (Go: auth, session, scope, routing,
                  aggregation, middleware, providers)
```

Layer-by-layer design: [docs/layers.md](docs/layers.md). Overall architecture, capability tree, SDK lifecycle, and provider governance: [docs/architecture.md](docs/architecture.md). **The contract constitution: [docs/contract/](docs/contract/index.md).** Batch-by-batch progress: [todo.md](todo.md).

## Positioning

Courier is not another standalone backend. It is a **player-side SDK plus a lightweight API gateway**; backend capabilities all connect through provider interfaces:

```text
Game Client (Unity / UE / Cocos / Mini Program / Layabox / Godot)
  -> Courier SDK (C# / C++ / GDScript / TypeScript / JavaScript)
  -> Courier Gateway (player API gateway: auth, session, scope, routing, aggregation)
  -> Backend Providers (provided by default, replaceable, disableable):
     - AccountProvider       default: courier-account (built-in accounts/sessions;
                             second impl courier-account-alt, same contract)
     - OAuthProvider         third-party login (optional; provider registry, no built-in vendor)
     - AnnouncementProvider  default: herald (event-driven notification delivery);
                             second impl herald-alt (write-time index, same contract)
     - SupportProvider       default: croupier support / ticket / faq;
                             second impl croupier-alt (write-time owner index + keyset cursor, same contract)
     - MessageProvider       default: chirp (gateway + session);
                             second impl chirp-alt (ring log + cursor, same contract)
     - RealNameProvider      default: warden (built-in verification; Alibaba Cloud /
                             Tencent Cloud Huiyan / Yidun / Webhook adapters share one shape);
                             second impl warden-alt (managed verification, same contract)
     - ConfigProvider        default: scribe (remote config, built-in pipeline);
                             second impl scribe-alt (write-time dimension index, same contract)
     - BrandingProvider      default: scribe (same pipeline as Config)
     - PlayerProvider        default: archivist (profile + account-player mapping);
                             second impl archivist-alt (event log, same contract)
     - AssistantProvider     default: sage (FAQ search Q&A);
                             second impl sage-alt (write-time normalization, same contract)
     - PaymentsProvider      default: teller (order-callback-delivery);
                             second impl teller-alt (event-ledger projection, same contract)
     - DiagnosticsProvider   direct-to-endpoint, not via gateway (contract red line;
                             Sentry/GlitchTip/OTLP can be connected)
```

The default providers are an out-of-the-box convenience, not a lock-in. Any of them can be configured as a self-hosted HTTP endpoint, a third-party service, or switched off entirely (the client then safely hides the corresponding capability).

### Account Model

```text
One company-wide account
  ├── Game A: character 1 (player_id_A)
  ├── Game B: character 2 (player_id_B)
  └── Game C: character 3 (player_id_C)
```

- **One account signs in to every game**: a player registers once and enters any game under the company with the same credentials.
- **Characters stay per-game**: the same account has independent character data, inventory, and level in each game.
- **Payment shapes stay open**: the contract only defines Order/Purchase/Receipt. Account wallet, per-game wallet, direct purchase, or external payment is each game's choice; no unified-wallet assumption.
- **Unified support**: tickets and FAQ are account-scoped (the provider has no game dimension; per-game isolation is a deployment concern), and the same account's ticket history is visible across games.

Scope model: `game_id + env` isolates globally. It is specified once at initialization and must not appear in URLs or payloads (see [contract scope.md](docs/contract/scope.md)).

## Capability Tree

```text
Courier
├── Core          Lifecycle / Network / Error / Retry / Cache / Telemetry hooks
├── Identity      Login / Logout / Bind / Device / OAuth (optional, third-party) / RealName (optional, compliance)
├── Session       AccessToken / RefreshToken / Session
├── Player        Profile / Game Player
├── App           Version / Maintenance / Remote Config / Branding
├── Communication Announcement / Message / Push
├── Support       FAQ / Ticket (core) + Panel (optional UI package)
├── Payment       Order / Purchase / Receipt (contract only; four shapes optional)
├── Mail          Mailbox / Claim gift-pack mail (F62, default carrier)
├── Redeem        Redeem code (F62, default voucher)
├── Diagnostics   Crash / OTel Trace / Perf / Analytics (optional package)
└── Platform      Unity / Unreal / Cocos / Godot / Layabox / MiniProgram
```

SDK packages: **Core (required) / Service (as needed) / UI (optional)**. `CreateTicket()` lives in the core; `CustomerServicePanel` lives in the optional UI package. Diagnostics is likewise an optional package, disabled by default and a zero-cost no-op when unconfigured.

| Capability | Description | Default Provider (replaceable/disableable) | Milestone |
| --- | --- | --- | --- |
| Identity / Session | Register/sign in (email+password, guest device), token rotation, device binding; one account for all games | Built-in accounts/sessions | M1 |
| Announcements | Fetch/subscribe to announcements, events, maintenance notices (per-game scope; no game dimension inside the provider) | herald + croupier message | M2 |
| Support | Ticket submission/query, FAQ search (account-scoped, visible across games) | croupier support/ticket/faq | M2 |
| Messages (push channel) | SSE event stream, one connection for all domain events; capability off → pull-only fallback (announcement polling, manual support refresh) — features never break | chirp; off = pull-only fallback | M2 |
| Real-name (optional) | Real-name verification + anti-addiction hook interface; hot-swappable provider (degradation chain + circuit breaker); disabled by default, explicit data-scope notice when enabled | Self-hosted / Alibaba Cloud / Tencent Cloud Huiyan / Yidun / Webhook | late M2 |
| Remote Config | Condition matching on platform/version/region (game_id/env are admin-audience dimensions), hot effect | Built-in (publishable via croupier) | M3 |
| Player Profile | Account↔character mapping and profile interfaces; character data belongs to each game | Built-in (lightweight) + each game server | M3 |
| App | CheckUpdate / CheckMaintenance / GetEnvironment | Built-in | M3 |
| Branding | Company name/logo/theme color/about page/support entry, delivered per game_id+env; consumed by the UI package, Core has no branding logic, Courier-branded fallback by default | Built-in (same pipeline as Config) | M3 |
| Diagnostics (optional) | Crash/error tracking, OTel Trace, performance metrics, analytics events; all off by default | Sentry/GlitchTip/self-hosted OTLP | M3+ |
| Assistant | FAQ bot, in-game guide | Can connect to croupier faq | M4 |
| Payment | Contract + built-in sandbox channel (teller); the four shapes are each game's choice | Channel abstraction; optional risk pre-check (off by default) | M5 |
| Mail | Mailbox fetch and claim, per-account+mail idempotent; personal + server-wide, newest first | carrier (+ carrier-alt) | F62 |
| Redeem Code (CDK) | Gift-pack / redeem code redemption, per-account+code idempotent | voucher (+ voucher-alt) | F62 |

## Repository Layout

```text
gateway/    Courier API gateway (Go): auth, session, scope, routing, aggregation,
            middleware, providers
sdks/
  unity/    Unity SDK (C#, UPM packages)
  ue/       Unreal Engine SDK (engine-agnostic C++, header-only + standalone tests;
            engine plugin surface not landed)
  cocos/    Cocos Creator SDK (TypeScript)
  miniprogram/  WeChat Mini Program SDK (TypeScript/JavaScript)
  laybox/   Layabox SDK (TypeScript/JavaScript)
  godot/    Godot SDK (GDScript)
docs/       Contracts (contract/), architecture, five-layer design, competitive
            research (research/), roadmap, TODO
examples/   Six-end runnable examples (unity / ue / cocos / miniprogram / laybox / godot)
tools/      Repo gates: contractgen (contract test skeleton), packcheck (UPM structure),
            tsync (TS three-end parity)
```

## Design Boundaries

1. **The SDK serves players only**: no operations/admin capabilities; those are out of scope for this SDK (default provider Croupier, or self-hosted).
2. **The gateway is the single entry point**: clients never talk to backend providers directly; the gateway handles authentication, rate limiting, and aggregation.
3. **Providers live only in providers/**: the gateway contains no business directories; business logic always connects through provider interfaces. A capability that is not connected degrades (`COMMON_CAPABILITY_DISABLED`) instead of erroring.
4. **One account, many games**: the account is the top-level entity across games; characters (players) are per-game and created independently by each game.
5. **Payments define contract only**: the four shapes stay open, and the unified-wallet assumption stays out of the contract; the built-in teller channel runs the full chain (order-callback-delivery), and callbacks trust channel signatures only.
6. **Collection/compliance off by default**: the red lines of Diagnostics and Real-name are built into the contract — disabled by default, enabled explicitly, with the data scope stated when enabled.
7. **UI is always optional**: Core/Service/UI packages are separate; Core has no UI and no branding logic.
8. **No any/unknown hand-waving**: public types in every SDK align with the contract; inventing fields per client is forbidden.
9. **No real-time multiplayer, no channel aggregation**: real-time matchmaking (Nakama/Agones territory) and channel-package publishing (MSDK/QuickSDK territory) are out of scope; see the [competitive research](docs/research/competitive.md).

## Documentation Index

- Contract constitution (M0): [docs/contract/](docs/contract/index.md) — primitives/errors/scope/versioning/events base contracts + all domain contracts frozen: auth (M1), oauth (third-party login, optional), announcement/support/messages (M2), realname (M2), config/app/branding/player/diagnostics (M3), assistant (M4), payment (M5); diagnostics is a client-only optional package, direct-to-endpoint, not via gateway
- Architecture: [docs/architecture.md](docs/architecture.md) · Five layers: [docs/layers.md](docs/layers.md)
- Competitive research: [docs/research/competitive.md](docs/research/competitive.md)
- Roadmap: [docs/roadmap.md](docs/roadmap.md) · Batch TODO: [todo.md](todo.md)

## Development

Local gates (run all green before commit):

```text
go test -race ./...                # root module: contractgen + packcheck + tsync
go run ./tools/contractgen         # generated contract sources must match the fixtures (check mode)
(cd gateway && go test -race ./...)  # gateway module: all providers + e2e
(cd gateway && go vet ./...)       # copylocks etc. beyond go test's default vet
gofmt -l . ; (cd gateway && gofmt -l .)  # both modules must print nothing
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...   # root module reachable-stdlib scan
(cd gateway && go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...)  # gateway module
node --test tests/*.test.ts        # in each of: sdks/cocos, sdks/miniprogram, sdks/laybox
sh sdks/ue/run_tests.sh            # UE headless (ISO C++17, no engine needed)
```

Unity pure-logic tests run as 4 dotnet test projects (`dotnet test`, engine-free); in-engine Test Runner runs are a deployment concern. Docs site: `npm install && npm run docs:build` (vitepress). CI runs the same gates on push (main) / PR (docs-only changes skipped, see below), plus the unity-dotnet and examples e2e gates: [.github/workflows/tests.yml](.github/workflows/tests.yml).


## Local test scoping

CI and local development split into three lanes by change surface — a one-line docs edit should not trigger a full build.

1. **Docs changes** (`*.md` + image extensions): no compile. The main CI workflow's
   `paths-ignore` already skips them by extension (`**/*.md`, `**/*.{svg,png,jpg,jpeg,gif,webp}`).
   **Not excluded as a whole `docs/**` tree** — `docs/contract/fixtures/*.json` is a contractgen
   test input (contract drift guard), so changing it must run tests; docs site build and deploy are
   covered separately by deploy-docs.yml's `paths: docs/**`.
2. **Code changes**: run only the affected subset, not the full suite.
   - `go test ./<changed packages>/...`
   - `dotnet test <changed csproj>`
3. **Full suite** (`go test ./... + dotnet test`): triggered only by — go.mod / go.sum / *.csproj,
   `.github/**`, Docker/Compose config, or pre-release.

## Nightly builds

A rolling nightly build runs daily around 04:41 Asia/Shanghai and on manual dispatch — but skips entirely when `main` has no commit in the last 48 hours ([.github/workflows/nightly.yml](.github/workflows/nightly.yml)). Assets publish to the single rolling [`nightly` prerelease](../../releases/tag/nightly) — plus a dated immutable `nightly-YYYY-MM-DD` copy on the first build of each UTC day — **only after the full CI test surface passes**:

- Unity: 4 UPM package tarballs via `npm pack` — `courier-nightly-com.courier.core-<ver>.tgz` (and service / ui / diagnostics); Unity → *Add package from tarball*
- Cocos / Mini Program / Layabox: source tarballs `courier-nightly-<sdk>-src.tar.gz` — the three TS ends are zero-dependency source distributions (no npm package metadata, integration copies `src/`), so there is no npm tgz to produce
- Unreal: `courier-nightly-ue-src.tar.gz` — the header-only ISO C++17 face (engine plugin surface not landed)
- Godot: `courier-nightly-godot-src.tar.gz` — the GDScript addon
- `SHA256SUMS` covers every asset; each tarball embeds `BUILD_INFO` with the source commit

The Go gateway is **not** distributed through nightly: this channel is the SDK package face, not a daemon binary channel — build it from the source tree (`cd gateway && go build ./cmd/gateway`).

**Nightly ≠ a formal release**: no version tag is created; versioned releases are issued manually by the maintainer only. Pin an exact build via the dated release or the commit recorded in `BUILD_INFO`.

Download and verify:

```bash
gh release download nightly --repo cuihairu/courier \
  --pattern 'courier-nightly-*' --pattern 'SHA256SUMS'
sha256sum -c SHA256SUMS
```

## License

Apache-2.0

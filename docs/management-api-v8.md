# v8 Management API

The base path is `/v8/management`. Configuration endpoints follow the structure in
[config.example.yaml](../config.example.yaml); operational endpoints are grouped
by function. The existing `/v0/management` API remains supported. Its reference is
available in the [management API guide](https://help.router-for.me/management/api).

## Access

The v8 endpoints use the same management key and remote-access policy as v0.
Send `Authorization: Bearer <management-key>` or `X-Management-Key: <management-key>`.
OAuth callbacks validate a pending login state and do not require a management-key
header. Home mode disables local management endpoints for both versions.

## Configuration endpoints

All paths below are relative to `/v8/management`.

| Path | Methods | Description |
| --- | --- | --- |
| `/config` | GET, PUT, PATCH | Read, replace, or merge the complete configuration as JSON. |
| `/config.yaml` | GET, PUT | Read or replace the complete configuration as YAML. |
| `/config/<section>/<field>` | GET, PUT, PATCH, DELETE | Read or modify a section or field using its path in the v8 tree. |

GET renders the persisted configuration in the v8 layout without migrating the
file or adding omitted runtime defaults. Successful v8 configuration writes save
the latest layout; reads and rejected writes leave the file unchanged.
Historical v8 paths and request bodies remain accepted as aliases.

JSON writes accept the value directly, without a `{ "value": ... }` envelope.
PUT replaces its target. PATCH merges objects and replaces lists and scalars.
Scalar field updates retain existing comments; complete replacements use the submitted document.
DELETE removes a field. Paths identify mapping keys, not array indexes; replace
an entire list to change its entries. Optional per-key `null` overrides inherit
the corresponding group value. Legacy field names are rejected by v8 writes.

| Example path | Value or purpose |
| --- | --- |
| `/config/access/api-keys` | Client authentication keys, for example `["client-key"]`. |
| `/config/api-keys` | All upstream provider groups. |
| `/config/api-keys/codex` | Codex upstream groups. |
| `/config/client/codex/optimize-multi-agent-v2` | Boolean, default `false`; applies to Codex clients across OAuth and API-key routes. |
| `/config/observability/logs/debug` | A boolean, for example `true`. |
| `/config/routing/retry/request-retry` | A number, for example `0`. |
| `/config/plugins/configs/<id>` | A plugin configuration object. |

For example, `PATCH /v8/management/config` with this body disables additional
request retries while preserving other settings:

```json
{
  "routing": {
    "retry": {
      "request-retry": 0
    }
  }
}
```

JSON reads omit TURN usernames and credentials under
`oauth.providers.codex.live-media-relay.ice-servers`; YAML reads include them.
The Home-owned revision fields
`credentials.concurrency.lifecycle-config-revision`,
`credentials.concurrency.observation-barrier-revision`, and `plugins.auth-revision`
cannot be changed through these endpoints.

### Codex multi-agent configuration migration

`client.codex.optimize-multi-agent-v2` is the sole runtime setting. Loading older
YAML accepts `providers.codex.optimize-multi-agent-v2`,
`oauth.providers.codex.optimize-multi-agent-v2`, and the flat
`codex.optimize-multi-agent-v2` path. The client path always wins conflicts,
including explicit `false` or `null`. If it is absent, the historical OAuth path
wins over `providers`, which wins over the flat path.

These aliases now have client-wide semantics, not OAuth-only scope. Loading does
not rewrite legacy-only settings; normalization removes aliases conflicting with
the client path. A successful v8 write migrates the aliases while preserving their
comments. Historical API paths remain usable. Home configuration publishers
need matching client schema support before emitting the new path; older YAML
payloads remain readable.

## Operational endpoints

All paths below are relative to `/v8/management`. Request and response bodies
retain the corresponding business operation's fields.

| Path | Methods | Description |
| --- | --- | --- |
| `/config/upstream/<provider>` | GET, PUT, PATCH, DELETE | Manage shared provider settings. |
| `/server/latest-version` | GET | Get latest release information. |
| `/requests/api-call` | POST | Make an authenticated upstream call. |
| `/routing/cooldown/reset` | POST | Clear credential cooldown. |
| `/routing/model-definitions/<channel>` | GET | Get model definitions. |
| `/observability/logs` | GET, DELETE | Read or clear application logs. |
| `/observability/logs/errors` | GET | List error-log files. |
| `/observability/logs/errors/<name>` | GET | Download an error-log file. |
| `/observability/logs/requests/<id>` | GET | Get a request log. |
| `/observability/usage/api-keys` | GET | Get API-key usage. |
| `/observability/usage/queue` | GET | Get queued usage events. |
| `/observability/usage/analytics` | GET | Aggregate persisted per-request usage (`usage_events`, 30-day retention). Query: `from`, `to` (RFC3339, default last 30 days), `api_key_ids` (comma list), `tz_offset` (minutes east of UTC). Returns `summary`, `daily`, `by_model`, `by_provider`, `by_account`, `by_api_key`, `by_service_tier`, `daily_by_model`, `daily_by_provider`, `hourly_by_api_key` (`api_key_id` + viewer-local `date` + `hour` 0-23). |
| `/observability/headroom/stats` | GET | Aggregate the Headroom request log named by `claude-code-router.headroom-log`. Query: `from`, `to`, `tz_offset` as for analytics. Returns `enabled` (false when the setting is empty), `summary`, `daily`, `by_model` (`requests`, `compressed_requests`, `tokens_before`, `tokens_after`, `tokens_saved`, `cache_read_tokens`, `cache_write_tokens`, `savings_pct`, `avg_optimize_ms`), `passthrough_requests` and `transforms` (count per Headroom transform). Rows with an `error` are skipped. The log has no API key, so there is no per-key filter. |
| `/observability/usage/events` | GET, DELETE | Page persisted request events newest first, or clear them. GET takes the analytics filters plus `model`, `provider`, `auth_id`, `trace_id`, `status` (`ok`/`error`), `before_id`, `limit` (max 500); `facets=1` adds distinct `models`, `providers`, `accounts`. |
| `/observability/quota/history` | GET, POST | Quota remaining-percent history (`quota_snapshots`, 30-day retention). POST `{snapshots:[{auth_name, provider, label, remaining}]}` (max 1000) stores readings that changed by 0.5 points or more, plus one heartbeat per hour. GET takes `from` (RFC3339, default 7 days) and `auth_names` (comma list). The server also writes here itself: a background poller (every 5 min, first run 30 s after start) fetches Codex, Claude, Kimi, xAI and Antigravity quota, and the UI posts only for other providers. |
| `/observability/quota/latest` | GET, POST | Poller cache: per credential `windows` (`label`, `remaining`, `reset_at_ms`), `fetched_at_ms`, `error`; plus `providers` and `interval_seconds`. POST runs a poll round first (409 while one is running). Polled providers: codex, claude, kimi, xai, antigravity, cursor, chatgpt-web and gemini-web. Gemini Web has no plan or usage endpoint, so each poll only revalidates the session cookie: a signed-out cookie reports an error and a live one reports no windows. Cursor reads `DashboardService/GetCurrentPeriodUsage` (`Total usage`, `Auto usage`, `API usage` remaining percent, reset at `billingCycleEnd`). xAI accepts the period type as `weekly` or `USAGE_PERIOD_TYPE_WEEKLY`. ChatGPT Web reads `limits_progress` from `POST /backend-api/conversation/init` (`Image generation`, `Deep research`, `File uploads`); these windows carry `remaining_count` (uses left, no total is reported) and `remaining` is 100 while any are left, else 0. When a chat model hits its cap, `model_limits` adds an exhausted `Chat limit: <model>` window until it resets. Each credential also carries `plan` when the provider reports one: Codex and ChatGPT Web from the `chatgpt_plan_type` token claim, Claude from `/api/oauth/profile` (`Max 20x`, `Max 5x`, `Pro`), Cursor from `GetPlanInfo`. Plans are looked up at most every 6 hours. Kimi, xAI and Antigravity report none. The WebUI shows server-only quota for providers without a browser adapter, such as cursor. |
| `/credentials` | GET, POST, DELETE | List, upload, or delete credential files. |
| `/credentials/models` | GET | Get credential models. |
| `/credentials/download` | GET | Download a credential file. |
| `/credentials/status` | PATCH | Change credential status. |
| `/credentials/fields` | PATCH | Change credential fields. |
| `/credentials/refresh` | POST | Refresh credentials. |
| `/credentials/verify` | POST | Run an operator-triggered, account-pinned inference verification using an isolated session and minimal 1-token prompt. |
| `/oauth/import?provider=vertex` | POST | Import a Vertex service account using a multipart `file` upload. |
| `/oauth/import?provider=cursor` | POST | Import a Cursor access token (JSON body, see [Cursor](#cursor)). |
| `/oauth/import?provider=gemini-web` | POST | Import gemini.google.com cookies (JSON body, see [Gemini Web](#gemini-web)). |
| `/oauth/auth-url?provider=<provider>` | GET, POST | Start built-in or plugin OAuth (supports `name`/`auth_index` for targeted credential recovery and optional `verify` opt-in). |
| `/oauth/siwc/bind` | POST | Start SIWC binding to an existing file-backed Codex OAuth credential. |
| `/oauth/siwc/status` | GET | Read local SIWC credential status (`off`, `valid`, or `invalid`). |
| `/oauth/status?state=<state>` | GET | Get login status. |
| `/oauth/session?state=<state>` | DELETE | Cancel a login session. |
| `/oauth/callback` | GET, POST | Submit an OAuth callback. |
| `/plugins` | GET | List installed plugins. |
| `/plugins/<id>` | DELETE | Delete a plugin. |
| `/plugins/store` | GET | List the plugin store (supports optional `?refresh=true` to bypass cached release checks). |
| `/plugins/store/<id>/install` | POST | Install or update a plugin. |
| `/plugins/<id>/quota` | GET, POST, DELETE | Read, fetch, or reset plugin quota. |
| `/api-manager/keys/<id>/secret` | GET | Full key for copying it again (`{"secret": "..."}`, `Cache-Control: no-store`); `404 secret_unavailable` when the key was stored without its secret. List items carry `masked` = first 8 characters of the stored `key_prefix` plus `••••••••`, so imported `sk-` keys show their real start. |
| `/api-manager/combos` | GET, POST | List or create combos. Each list item includes cumulative `usage` when traffic exists: `requests_ok`, `requests_err`, `tokens_in`, `tokens_out`, `cost_usd`, and up to twenty 10-minute `recent_requests` buckets (`time`, `success`, `failed`). |
| `/api-manager/combos/<id>` | GET, PUT, DELETE | Read, update, or delete a combo. |
| `/api-manager/combos/<id>/dry-run` | POST | Resolve a combo without advancing its rotation state. |

Combo usage starts accumulating when this feature is deployed; historical traffic is not backfilled. The stable combo ID preserves usage across combo renames. Create accepts an optional `id` slug (`^[a-z0-9][a-z0-9._-]*$`, default derived from `name`); `PUT` with a new `id` renames the combo and rewrites usage rows and API key `allowed_combos` in one transaction; `claude-code-router.model-aliases` and clients that use the old id must be changed by hand. Inference clients address a combo as `<id>`, `phoenix/<id>`, or legacy `combo/<id>`, and the display name still resolves as a fallback; API keys list allowed combos by id; the upstream request is rewritten to the selected member model.

## OAuth

The login URL is shared by all providers. Set the required `provider` query
parameter to `claude`, `codex`, `antigravity`, `kimi`, `kimi-ai`, `xai`, `devin`,
`cursor`, `chatgpt-web`, `gemini-web`, `meta`, or a registered plugin provider ID. For example:

```http
GET /v8/management/oauth/auth-url?provider=codex
Authorization: Bearer <management-key>
```

Keep any provider-specific login parameters in the query string. To target recovery
at a specific existing credential, pass `name` (or `auth_index`) via query parameter
or POST JSON body; authenticating a different account will be rejected rather than
overwriting or clearing the target credential's recovery state. By default, post-login
inference verification is not executed automatically to avoid unexpected token
consumption; operators may explicitly opt in by passing `verify: true` (and optional
`verify_model`) when starting the targeted login, or trigger verification explicitly
after adoption via `POST /v8/management/credentials/verify` (`{"name":"<file>","model":"<optional-model>"}`).
The login response includes the authorization URL and a session `state` (plus `target_auth_id`
when targeted). Use that state for status queries and cancellation.

Callbacks accept `provider`, `state`, `code`, and `error` as GET query parameters
or POST JSON fields. POST also accepts `redirect_url` containing the complete
callback URL. If `provider` is omitted, it is inferred from the pending state;
an explicit provider must match that state. Poll until the status is `ok` or
`error`; `wait` means the login is still pending. Callback acceptance alone does
not mean credential exchange and persistence have completed.

Import uses `POST /v8/management/oauth/import?provider=<vertex|cursor|gemini-web>`. The
`provider` query parameter is required.

### Cursor

Cursor login uses Cursor's deep-control PKCE flow (no IDE needed) and runs as a
device-style poll flow on the shared OAuth routes. There is no callback.

1. `GET` or `POST /v8/management/oauth/auth-url?provider=cursor` returns
   `{"status":"ok","url":"https://cursor.com/loginDeepControl?...","state":"cursor-<uuid>","flow":"device","expires_in":900}`.
   Open `url` in a browser. The PKCE verifier stays on the server.
2. The server polls `https://api2.cursor.sh/auth/poll` every 2 s for up to 15 minutes.
3. Poll `GET /v8/management/oauth/status?state=<state>`: `{"status":"wait"}` while
   pending, `{"status":"error","error":"..."}` on failure or expiry, and on success
   `{"status":"ok","auth_id":"cursor-<email-or-sub>.json","saved":true,"adopted":true,...}`.
   The credential is saved and registered with the auth manager before `ok`.
4. Cancel with `DELETE /v8/management/oauth/session?state=<state>` →
   `{"status":"ok","cancelled":true}`.

Token import (`POST /v8/management/oauth/import?provider=cursor`):

```json
{"access_token":"<cursorAuth/accessToken>","refresh_token":"<optional cursorAuth/refreshToken>","machine_id":"<optional storage.serviceMachineId>","email":"<optional>"}
```

`access_token` must be at least 50 characters; a `userId::` prefix is stripped.
`machine_id` must be hex/UUID when present. Response:
`{"status":"ok","auth_id":"cursor-<id>.json","auth-file":"<path>","email":"...","expired":"<RFC3339>","refresh":true}`;
`400 {"error":"..."}` on validation failure. Without a refresh token the credential
cannot refresh and expires after the JWT `exp` (or 24 h).

### ChatGPT Web

`GET` or `POST /v8/management/oauth/auth-url?provider=chatgpt-web` opens a visible
Brave/Chrome/Chromium window on the server host with a fresh private profile and returns
`{"status":"ok","url":"https://chatgpt.com/","state":"chatgpt-web-<uuid>","flow":"device","expires_in":900}`.
The user signs in inside that window; the browser helper then returns the session tokens and
every `chatgpt.com` cookie (including `cf_clearance`). The server saves the credential, moves the
profile to `<auth-dir>/chatgpt-web/browser-profiles/<auth-id>/` and loads the cookies into the
auth's runtime jar. Poll `/oauth/status?state=` and cancel with `DELETE /oauth/session?state=` as
for Cursor. The browser runs as a plain process with the real keychain (no Puppeteer or automation flags),
so sites do not detect automation and the saved login stays readable for later offscreen
refreshes. Requires Node.js (with global `WebSocket`, Node 22+) and a desktop session on the server host.
Re-login of an existing credential passes `name=<auth file>` and reuses that credential's profile.
The helper deletes the profile's saved tab sessions before launch and closes every tab before
closing the browser, so no tabs pile up. Credentials carry `refresh_interval_seconds: 86400`: the
auth scheduler renews daily through `/api/auth/session` with the stored session token (keeping the
ChatGPT session alive), and the access token is renewed 7 days before it expires; the browser is
used only when both grants fail or a 403 needs fresh Cloudflare cookies.
A profile inherited from a Puppeteer tool (for example gpt2api's `bot_profile`, linked or copied
into `browser-profiles/`) must contain an empty `.phoenix-mock-keychain` file: the helper then adds
`--use-mock-keychain`, because Puppeteer encrypted that profile's cookies with its mock keychain
and a real-keychain launch would drop the login. Seed such a profile with
`phoenix-proxy --chatgpt-web-login` after placing it at `browser-profiles/chatgpt-web-login`.

The saved file holds `type: cursor`, `access_token`, `refresh_token`, `machine_id`,
`email`, `account_id` (JWT `sub`), `expired`, `auth_method` (`deep_control` or
`imported`), and `last_refresh`. Refresh uses
`POST https://api2.cursor.sh/auth/exchange_user_api_key` 10 minutes before `expired`.
Cursor models are listed as `cursor/<id>` (for example `cursor/auto`,
`cursor/claude-opus-4-8-high`). Each credential fetches Cursor's live catalog
(`aiserver.v1.AiService/AvailableModels`) on registration and after each token
refresh; live models are added to the static list, which stays the fallback.

### Gemini Web

`GET` or `POST /v8/management/oauth/auth-url?provider=gemini-web` runs the ChatGPT Web browser
helper against gemini.google.com and returns
`{"status":"ok","url":"https://gemini.google.com/app","state":"gemini-web-<uuid>","flow":"device","expires_in":900}`.
Sign-in completes once `__Secure-1PSID` exists and a gemini.google.com tab has settled; the
`.google.com` and `gemini.google.com` cookies are saved. Profiles live under
`<auth-dir>/gemini-web/browser-profiles/<auth-id>/`; `name=<auth file>` re-logs in on that
credential's profile (any Google account is accepted, since the credential carries no identity).
Status and cancel use the shared session routes. Requirements match ChatGPT Web (Node.js 22+,
Brave/Chrome/Chromium, a desktop session on the server host).

Cookie import (`POST /v8/management/oauth/import?provider=gemini-web`):

```json
{"cookie":"<Cookie header | bare __Secure-1PSID value | JSON export>"}
```

JSON exports may be `{"name":"value"}`, `{"cookies":{...}}` or `[{"name":..,"value":..}]`.
Cookie attributes and empty values are dropped. Response:
`{"status":"ok","auth_id":"gemini-web-<hash>.json","auth-file":"<path>"}`; `400 {"error":"..."}`
when `__Secure-1PSID` is missing. No network call is made; the first request validates the
cookies (a signed-out session returns 401). The file holds `type: gemini-web`, `cookie`, `auth_method` (`import` or `browser`),
optional `user_agent`, and `last_refresh`. The executor drops the fast-rotating cookies
(`__Secure-1PSIDTS` and the like) before each request, so no cookie rotation runs; the stored
cookie is replaced only by a re-import or browser re-login. The request reads the xsrf token from
the `/app` page (`thykhd`, legacy `SNlM0e`) and posts `StreamGenerate`.

### Sign in with ChatGPT (SIWC) binding

SIWC is a second credential partition of an existing Codex credential, not a new
provider. This flow is available only in standalone CPA with local file-backed
Codex OAuth credentials. Home mode and non-file storage backends are not supported.

Start a binding with management authentication:

```http
POST /v8/management/oauth/siwc/bind
Authorization: Bearer <management-key>
Content-Type: application/json

{"name":"codex-example.json"}
```

`name` identifies an existing managed credential by its ID or file name; it is not
an arbitrary filesystem path. The credential must contain nonempty outer Codex
access and refresh tokens. A successful start returns:

```json
{
  "status": "ok",
  "url": "https://auth.openai.com/api/accounts/authorize?...",
  "state": "<random-state>",
  "flow": "siwc_bind",
  "expires_in": 300
}
```

Opening the returned URL starts authorization. Its redirect URI is fixed to
`http://127.0.0.1:1455/auth/callback`. This endpoint does not start a listener on
port 1455: for remote deployments, paste the complete URL from the browser address
bar, even if the loopback page cannot be reached, and submit it to the server:

```http
POST /v8/management/oauth/callback
Content-Type: application/json

{"provider":"codex","redirect_url":"http://127.0.0.1:1455/auth/callback?state=<state>&code=<code>&client_id=<issued-client-id>"}
```

The v8 callback also accepts `state`, `code`, and `client_id` directly as POST JSON
fields or GET query parameters. SIWC requires the **issued** `client_id` from the
callback; the authorization URL's `dynamic_agent_client` is not a substitute.
Error callbacks can supply `error` instead of `code` and `client_id`. Conflicting
parameters are rejected. The target, PKCE verifier, device ID, and redirect URI
are retained on the server and cannot be changed by a callback. Callback values
are handed directly to the SIWC session rather than written to legacy callback
files. Neither callbacks nor status responses return tokens.

Poll `GET /oauth/status?state=<state>` until `ok` or `error`. `wait` means binding
has not completed, including while tokens are being exchanged. Success means the
new `siwc` partition and `use_siwc=true` have been saved and published to the auth
manager. Other credential fields are retained. Rebinding explicitly replaces the
SIWC partition and reuses a valid existing device ID.

`DELETE /oauth/session?state=<state>` cancels a pending binding. Cancellation that
wins the commit gate prevents saving a late token response; cancellation after
commit returns `cancelled:false`. Duplicate callbacks and a second pending binding
for the same credential return `409`. Missing targets return `404`; ineligible
targets and incomplete callbacks return `400`. Deleting or replacing the target
through the v8 credential API invalidates its pending binding. An old server
returns `404` for the start endpoint; clients must not fall back to ordinary Codex
login. Sessions are process-local, expire after five minutes, and do not survive
restart; deployments with multiple independent instances require session affinity.

Query local SIWC status for a Codex credential with `GET /v8/management/oauth/siwc/status?name=<name>` (or `?auth_index=<auth_index>`). The endpoint reads local credentials and runtime rejection state without triggering refresh or upstream verification requests, and returns `{"status": "off" | "valid" | "invalid"}`.

For Codex entries, `GET /credentials` includes these non-secret summary fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `siwc_bind_supported` | boolean | This credential is eligible for the binding flow. Missing means unsupported. |
| `use_siwc` | boolean | Requests are configured to use the nested SIWC credential. |
| `siwc_status` | string | Local SIWC status: `off`, `valid`, or `invalid`. |
| `siwc_bound` | boolean | SIWC access token, refresh token, and issued client ID are present; not a live validity check. |
| `siwc_expires_at` | optional RFC3339 string | Stored SIWC expiration, when available. |
| `access_token_expires_at` | optional RFC3339 string | Active access token expiration deadline, when available. |
| `next_refresh_after` | optional RFC3339 string | Next scheduled automatic refresh check, when in the future. |
| `requires_sign_in` | boolean | Automatic renewal failed with a terminal grant rejection and independent sign-in is required. |
| `renewal_state` | string | Renewal lifecycle state: `sign_in_required`, `expired_sign_in_required`, `retry_scheduled`, `awaiting_first_renewal`, or `renewal_verified`. |
| `recovery_stage` | string | Post-login runtime adoption and verification stage: `sign_in_required`, `quota_blocked`, `loaded`, `inference_verified`, or `renewal_verified`. |
| `adopted` | boolean | Whether the current credential version is loaded in the running auth manager. |
| `inference_verified` | boolean | Whether the current credential version has completed an inference response. |
| `renewal_verified` | boolean | Whether the current credential version has completed an automatic refresh cycle. |
| `refresh_error` | optional object | Sanitized last refresh failure (`code`, `message`, `http_status`) with no tokens, codes, or URLs. |
| `next_action` | optional string | Required operator recovery action (`sign_in` when `requires_sign_in` is true). |
| `recovery_hint` | optional string | Operator guidance explaining instance-scoped OAuth recovery when `requires_sign_in` is true. |
| `renewal_event` | optional object | Deduplicated structured event (`renewal_sign_in_required`) for terminal renewal failures. |

The v0 callback and credential-list contracts are unchanged. SIWC activation,
unbinding, and standalone SIWC credential creation are not separate management
operations in this release.

## v0 compatibility

The `/v0/management` endpoints keep their original paths and payloads, including
provider-specific OAuth login URLs, callbacks, status queries, and cancellation.
For example, `GET /v0/management/codex-auth-url` and
`GET /v8/management/oauth/auth-url?provider=codex` start the same login flow.

Legacy flat configuration endpoints such as `/debug`, `/request-retry`, and
`/codex-api-key` exist under `/v0/management` only.
`/v0/management/api-keys` continues to manage client authentication keys; the v8
equivalent is `/v8/management/config/access/api-keys`.

Legacy-only configuration files keep their layout until a successful v8
configuration write. When both layouts specify a field, the new field takes
precedence and its legacy equivalent is removed. V0 setters keep legacy-only
files in their original layout; existing v8 files are saved in the latest v8
layout. `PUT /v0/management/config.yaml` still replaces the complete file and
accepts legacy, new, or mixed layouts, normalizing v8 documents on save.

Plugin OAuth uses the shared v8 login endpoint. Other plugin-defined HTTP
extensions retain their declared `/v0/management` routes.

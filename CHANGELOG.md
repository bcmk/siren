# Changelog

All notable changes to this project are documented here.
The format is loosely based on [Keep a Changelog](https://keepachangelog.com/).

## v8.0.2 — 2026-12-20

### Fixed

- `adapter-mfc` sends a Chrome user agent, which MyFreeCams does not throttle

## v8.0.1 — 2026-12-13

### Fixed

- A bot's startup waits `telegram_timeout_seconds` for `getMe`, not the library's 5 s

## v8.0.0 — 2026-12-13

### Upgrading

- The module path is `github.com/bcmk/siren/v8`
- `migrator` reads `admin.json` in place of `migrator.json`: rename the file

### Added

- `siren-set` polls a streamer or turns off their images

### Changed

- A Stripchat poll asks about all polled models in one request and caches their IDs
- Migration 0110 adds `streamers.hide_images`

### Removed

- `/poll`, which `siren-set` replaces

## v7.2.0 — 2026-11-17

### Upgrading

- Migration 0109 drops the `fuzzystrmatch` extension,
  which the role running migrations must be allowed to drop: see `docs/postgres-extensions.md`

### Changed

- A streamer search takes one database round trip and creates no temp table
- Equally close search results come in alphabetical order

### Fixed

- The search's prefix and nonalnum-runs legs are no longer JIT-compiled

## v7.1.0 — 2026-11-15

### Changed

- `/more_subs` replaces `/buy_subs`, `/referral` and `/want_more`, which still answer
- In a group or channel only an admin can start a purchase
- The successful payment log names the receipt's chat and the payer
- Migration 0108 drops the unread `streamers.referred_users`

### Fixed

- A channel's members can buy subscriptions for it

## v7.0.0 — 2026-11-14

### Upgrading

- Rename `follower_bonus` to `referee_bonus` in bot configs with the image bump:
  a config that sets `follower_bonus` refuses the start
- The module path is `github.com/bcmk/siren/v7`
- Prebuild migrations 0100–0104 copy both message logs, keyed by chat id,
  and 0105–0106 swap them in;
  the copy needs free disk for a second copy of both logs and their indexes until the cutover

### Changed

- Settings, limits, counters and referral ids are kept per chat, a user on one bot
- A greeted chat gets no start message from a subscribe link,
  or from a referral link in a private chat
- `referral_events.follower_user_id` is now `referee_user_id`

### Fixed

- A group's subscriptions move to its supergroup, even one the bot already knew
- An imageless alert for an endpoint gone from the config no longer panics
- `schema-dump` keeps the schema snapshot's migration rows in apply order

## v6.10.0 — 2026-11-11

### Added

- A migration logs its duration
- A database with no tables starts from a schema snapshot instead of every migration

### Changed

- A checker cycle with new streamers runs one query fewer

### Fixed

- Query stats are reset before migrations, not after
- Confirming status changes no longer adds a `pg_stat_statements` entry every cycle
- A known streamer's status change no longer wastes a streamer id
- Streamer search no longer JIT-compiles its rank statement

## v6.9.0 — 2026-11-10

### Changed

- `sent_message_log.image_mode` replaces `file_upload`: 0 for a message without an image,
  1 for a photo send by file id, 2 for a photo upload

## v6.8.1 — 2026-11-05

### Fixed

- A polled model shows their image
  on CAM4, Flirt4Free, Streamate, BongaCams, LiveJasmin and Stripchat
- A polled LiveJasmin model shows their topic
- A model `adapter-mfc` looks up shows their images
- A large image is scaled down to 2560 px a side before its upload
- An image Telegram refuses falls back to the profile image
- Cached images hold no spare memory

## v6.8.0 — 2026-11-01

### Added

- `siren-check` prints the profile image

### Fixed

- A polled CAM4 model shows their avatar

## v6.7.1 — 2026-10-31

### Fixed

- A polled Chaturbate room shows its image

## v6.7.0 — 2026-10-29

### Added

- The bot serves `/readyz`: 503 until startup finishes and during shutdown, 200 otherwise

## v6.6.0 — 2026-10-29

### Added

- An alert or `/pics` answer shows the streamer's profile image
  where the image fails to download or is not reported,
  on CAM4, Stripchat, BongaCams, Flirt4Free, CamSoda, Kick and MyFreeCams
- `user_cooldown_ms`, `group_cooldown_ms` and `timed_out_upload_postpone_ms` set the send pacing

### Changed

- `siren-online-list`, `twitch-specific-streams` and `adapter-mfc` without `--daemon`
  print a streamer as `<nickname>, pic: <url>, prof: <url>`

## v6.5.0 — 2026-10-25

### Added

- A Chaturbate room polled on its own gets its show kind
- `siren-check` prints when a streamer went online or offline, and when the current show kind began

### Fixed

- A message Telegram answers with a 5xx is sent again
- Chaturbate streamers in group shows get their show kind
- A password-protected Chaturbate room counts as existing
- The subject commands are answered as unknown on sites without subjects
- The offline notification commands are answered as unknown where offline notifications are off
- The help lists /week and /month only where the bot offers them
- The buy_subs ad shows only where the bot offers /buy_subs
- `siren-check` and `siren-online-list` exit nonzero on bad arguments
- `siren-online-list` and `twitch-specific-streams` exit nonzero on a failed query

## v6.4.2 — 2026-10-22

### Fixed

- A quiet bot keeps its connection to Telegram open with a `getMe` every 30 s,
  set by `telegram_keep_alive_period_seconds`
- A bot drops a Telegram connection that stops answering HTTP/2 pings

## v6.4.0 — 2026-10-22

### Added

- A Stripchat or xHamster Live link works in place of a nickname

### Fixed

- Stripchat streamers in private and group shows get their image and show kind again
- Stripchat streamers geobanned where the bot runs get their image, viewer count and show kind

## v6.3.1 — 2026-10-20

### Fixed

- The image-unavailable placeholder is centered vertically

### Changed

- `go.opentelemetry.io/otel/sdk` is 1.45.0

## v6.3.0 — 2026-10-20

### Upgrading

- Prebuild migration 0097 adds `notification_queue.missing_image`

### Changed

- An online alert or a `/pics` answer whose site reported no image
  shows the image-unavailable placeholder

## v6.2.0 — 2026-10-20

### Changed

- A photo that cannot send its own image goes with the image-unavailable placeholder,
  by id or upload, and as text only when it cannot send that either
- While an image's uploads are paused after a timeout, the placeholder goes by id alone
- A photo whose upload timed out is retried that way, rather than as its bare caption

## v6.1.0 — 2026-10-20

### Upgrading

- Prebuild migration 0096 adds `sent_message_log.file_upload`

### Added

- A photo whose image fails to download shows an image-unavailable placeholder
- `sent_message_log.file_upload` marks the sends that carried an image's bytes
- `sent_message_log.result` is -11 for a refused file id and -12 for a dropped ad

### Changed

- A bot sends an image by the file id its first upload got, rather than uploading it to every chat
- Images download in parallel, and a slow one holds back only the messages waiting on it
- A timed-out upload is not repeated: the bot pauses that image's uploads for a minute
- An ad goes with its image or not at all

### Fixed

- Migrations 0069–0080 run on PostgreSQL 17

## v6.0.0 — 2026-10-10

### Upgrading

- Remove `maintain_db_period_seconds` from bot configs with the image bump:
  a config that sets it refuses the start
- The module path is `github.com/bcmk/siren/v6`
- Prebuild migrations 0089–0094 copy both message logs, and 0095 swaps them in;
  the copy needs free disk for a second copy of both logs and their indexes until the cutover

### Added

- `migrator --set name=value` and a `settings` list in `migrator.json`
  set a prebuild's session settings

### Changed

- `sent_message_log` and `received_message_log` are TimescaleDB hypertables, a chunk a week

### Removed

- The BRIN maintenance and its `maintain_db_period_seconds` config key

## v5.12.9 — 2026-10-10

### Added

- A compactor that deletes short offline periods from old status history
  and gives the oldest chunks' space back

### Fixed

- A killed client's statements no longer linger on the server
- A config integer is read in base 10 only:
  a leading zero, hex, a fraction, an empty string or a bool is refused
- The performance log is migrated to TimescaleDB

## v5.11.0 — 2026-09-30

### Changed

- A streamer's status change timestamps are strictly increasing;
  the covering index enforces their uniqueness.
  `status_changes` is rebuilt as a copy by prebuild migrations 0081–0084 and swapped in by 0085;
  the copy needs free disk for a second table and its indexes until the cutover.

## v5.10.0 — 2026-09-30

### Added

- The bot image ships the migrator,
  and `migrator --prebuild --bot-config <path>` prebuilds with a bot's own config

### Changed

- `migrator --prebuild` refuses two unapplied prebuild groups, before doing any work
- A prebuild lifts any statement timeout
- Startup with no migrations to apply no longer waits for a running prebuild's lock

### Removed

- The unused `sql_prelude` bot config key

## v5.9.3 — 2026-09-27

### Fixed

- Stripchat status queries no longer fail with 403 in some countries

## v5.9.2 — 2026-09-25

### Fixed

- Stripchat status queries log the response code when it is neither 200 nor 404

## v5.9.1 — 2026-09-16

### Added

- `checker_only` runs the checker and its writes alone: no endpoints, no bots, no deliveries

## v5.8.0 — 2026-09-08

### Added

- The find and add app rides on every failed `/add` reply, opened on the nickname the reply names
- The choose and remove app rides on every `/remove` reply that leaves something to remove

### Changed

- A line before each web app button reads into its label, left out where no button rides along
- The failed-add reply drops the syntax line, which repeated a command the user typed correctly

## v5.7.1 — 2026-09-07

### Changed

- The streamers join in the status change query stays a per-id primary key lookup

### Fixed

- The streamer upsert casts its timestamp, so it keeps one `queryid`

## v5.7.0 — 2026-09-05

### Changed

- The customization tip rides the last `/pics` message
  with `fields_hint_chance_percent` probability (default 10), rather than every time

## v5.6.0 — 2026-09-05

### Added

- Every SQL statement ends with a `/*name='…'*/` tag for `pg_stat_statements`

### Changed

- `status_changes` is a TimescaleDB hypertable, converted by prebuild migrations;
  the conversion needs free disk for a second copy of the table
- `pg_class.reltuples` of `status_changes` no longer counts its rows; `approximate_row_count` does

## v5.5.4 — 2026-09-03

### Removed

- The "retrieving data" notice before the week and month grids

## v5.5.3 — 2026-09-03

### Fixed

- Convert status_changes by streamer over the existing index, so a fragmented heap converts correctly

## v5.5.2 — 2026-09-03

### Changed

- Week and month grids skip the status lookup for streamers unchanged since the window

## v5.5.1 — 2026-09-02

### Added

- `migrator --prebuild <bot>` applies prebuild migrations while the bot still serves
- `status_changes` carries `prev_status`, converted by the prebuild migrations

### Changed

- `migrator` takes a bot name and reads `migrator.json`, replacing the DSN argument

## v5.4.1 — 2026-08-28

### Changed

- `blocked_send_threshold` defaults to 100

## v5.4.0 — 2026-08-28

### Added

- Notifications and broadcasts to a blocking chat roll the dice,
  tunable with `blocked_send_threshold` (default 15)

## v5.3.0 — 2026-08-27

### Added

- The month command is listed in help

### Fixed

- The Russian last-seen lines and the denied message no longer gender the streamer
- The English network setting tip and the added message use singular they

## v5.2.1 — 2026-08-27

### Added

- `/month` command: a five-week calendar of streaming half-days, behind `enable_month`

## v5.1.2 — 2026-08-25

### Fixed

- The Stripchat instructions put the streamer command on its own line, so it cannot wrap mid-token

## v5.1.1 — 2026-08-25

### Fixed

- Affiliate instructions flow as paragraphs instead of hard-broken lines
- The Chaturbate affiliate payout headers lost their numbers

## v5.1.0 — 2026-08-25

### Added

- `/affiliate` on BongaCams: paste a BongaModels member referral link or a BongaCash direct link

## v5.0.1 — 2026-08-25

### Fixed

- Stripchat per-model status checks moved to the broadcasts API

## v5.0.0 — 2026-08-24

### Added

- A `/healthz` liveness endpoint
- Webhook requests are authenticated by a per-startup random secret token

### Changed

- **Breaking**: the `listen_path` endpoint config field is removed;
  webhooks listen on `/telegram-webhook/<endpoint>`
- The module path moved to `github.com/bcmk/siren/v5`

## v4.7.0 — 2026-08-20

### Added

- A removal mini app: the bare `/remove` offers the chat's subscriptions, a tap removes one

### Changed

- The bare `/remove` syntax message matches the `/add` one, with a per-site example

### Fixed

- The bare `/add` on BongaCams, CamSoda, Flirt4Free, and Streamate regained the address line hint
- The Twitch `/add` syntax message says channel, not model

## v4.6.0 — 2026-08-18

### Added

- Streamer ads say we don't post ads in channels and groups

## v4.5.0 — 2026-08-18

### Added

- Each bot sets its profile photo on start,
  from a bundled per-site icon or a configured `profile_photo` file,
  uploading only when the photo changed

## v4.4.0 — 2026-08-16

### Added

- `/affiliate` on Stripchat: send `streamer` to credit the model an alert names,
  or paste a StripCash links-builder url.
  Reset with `/reset_affiliate`.
- Stripchat in-bot ad promoting both

## v4.3.1 — 2026-08-11

### Fixed

- The `/pics` subscription cap message says group or channel, not group chat

## v4.3.0 — 2026-08-11

### Added

- A channel's online and offline alerts carry a link to the bot every `bot_link_period`-th time,
  twelve by default, zero to disable

## v4.2.0 — 2026-08-05

### Changed

- Sending limits pace each endpoint separately: its own send slot, 429 backoff,
  and per-chat cooldowns, so one bot's traffic no longer throttles another's

## v4.1.0 — 2026-08-04

### Changed

- The customization tip rides the last `/pics` message instead of trailing it,
  and a group or channel gets none
- A room subject over 600 characters is cut, so a long topic cannot cost the picture carrying it

### Fixed

- The affiliate command stays clickable in the affiliate status message

## v4.0.0 — 2026-08-04

### Upgrading

- `webhook_domain` is now required on every endpoint,
  and must be a bare host such as `cb.xiren.space`: a missing one, or a scheme, refuses the start.

### Added

- `/timezone` sets the chat's IANA zone, `/reset_timezone` clears it.
- A picker mini app offers the zones the bot accepts, the device's own first.
- `/week` reads the grid in the chat's zone rather than UTC, and names it in the header.

### Changed

- The Go module path is `github.com/bcmk/siren/v4`.
- The web app add and timezone saves are POSTs, so no shared cache can answer one for another chat.

### Fixed

- A query whose read fails mid-stream fails instead of returning a short result.

## v3.14.0 — 2026-08-03

### Added

- `/enable_member_subscriptions`: let any group member add and remove streamers, off by default.

### Changed

- The admins-only refusal names the setting that would allow the command.

## v3.13.2 — 2026-07-29

### Added

- `/affiliate`: let a group or channel admin set its own affiliate link by pasting a promo link,
  Chaturbate only. Reset with `/reset_affiliate`.
- `affiliate_base` config: build the affiliate link in the bot;
  supersedes `affiliate_link` and `website_link`.
- Chaturbate in-bot ad promoting the custom affiliate link.

### Changed

- In a group or channel, only admins may use `/settings`, `/add`, `/remove`, `/remove_all`,
  `/stop` and the `/enable_*` and `/disable_*` toggles.

### Fixed

- Commands print with the bot name in groups and channels,
  and a command addressed to another bot is ignored rather than answered.
- Keep a translation's preview setting when a photo falls back to text
  in a chat that forbids photos.
- Carry a chat's affiliate link over a group-to-supergroup upgrade that merges into a known chat.
- With `whitelist_chats` set, stop logging a not-in-whitelist line
  for every update without a command.

## v3.12.1 — 2026-07-22

### Fixed

- Rank a chat whose sends keep failing behind healthy ones,
  so a repeatedly timing-out message no longer starves the outgoing queue.

## v3.12.0 — 2026-07-20

### Added

- Record a reply's place in its answer in `sent_message_log.reply_seq`,
  carried through `notification_queue` and `pending_subscriptions`
  so a deferred reply keeps its position.

### Changed

- Send the field customization hint after the pictures it explains,
  rather than ahead of them.

## v3.11.0 — 2026-07-20

### Added

- Record the command a reply answers in `sent_message_log.command`,
  carried through `notification_queue` and `pending_subscriptions`
  so a deferred reply keeps it.
- Record a buy menu tap as `buy_callback`
  and a search web app add as `web_app_add` in `received_message_log`.

### Changed

- Refuse a search or an add from a chat outside the whitelist,
  rather than serving it and skipping the log.
- Require a positive `max_subscriptions_for_pics`.

### Fixed

- Track a capitalized command instead of counting it unnamed.

## v3.10.0 — 2026-07-18

### Changed

- Postpone a send that hits a 429, timeout, or network error,
  re-queuing it per user instead of retrying in place.
- Honor Telegram's retry_after on a 429, capped at 20 minutes.
- Pause all sends for 1 second after any 429 to back off a bot-wide limit.

## v3.9.1 — 2026-07-08

### Fixed

- Scope the startup pg_stat_statements reset to the current database
  instead of the whole cluster.

## v3.9.0 — 2026-07-08

### Added

- Reset pg_stat_statements counters on startup, with a migration creating
  the extension if absent.
- Configurable image download timeout (image_download_timeout_seconds),
  default 5s.

## v3.8.0 — 2026-07-08

### Changed

- Give each user a stable surrogate id and key sends and the child tables
  on it, so a group-to-supergroup upgrade keeps history intact.
- Schedule outgoing sends on the main loop, single-flight, with per-user
  and per-group pacing (groups at Telegram's 20 messages/minute cap).
- Bump golang.org/x/crypto to 0.52.0 and golang.org/x/image to 0.41.0.

### Fixed

- Resurrect subscription and message-log history stranded at the old chat id
  by the v3.7.0 group-to-supergroup migration.

## v3.7.0 — 2026-06-23

### Added

- Migrate a chat's subscriptions and settings to its new ID
  on a group-to-supergroup upgrade.

## v3.6.0 — 2026-06-23

### Changed

- Bump the Go module path to `/v3` to match the v3 release tags.

## v3.5.0 — 2026-06-15

### Changed

- Treat "not enough rights to send text messages" bad requests as a
  non-error: log at debug and track a distinct `no text rights` send
  result instead of an error.

## v3.4.0 — 2026-06-14

### Added

- adapter-mfc: log bulk-applied state in the snapshot-counts heartbeat.

### Fixed

- adapter-mfc: reconnect if the initial bulk dump never arrives,
  instead of serving a failed online list forever
  (new `bulk_arrival_timeout`, default 60s).

## v3.3.0 — 2026-06-03

### Added

- In-bot ad promoting `/buy_subs`.

### Fixed

- Drain pending webhook updates on shutdown.

## v3.2.1 — 2026-06-03

### Added

- Log the Stars buy funnel (invoice, pre-checkout, payment)
  and the silent-message toggle commands.

## v3.2.0 — 2026-06-03

### Added

- `/buy_subs`: buy extra subscription slots with Telegram Stars,
  configured via `subs_tiers`.

## v3.1.5 — 2026-05-19

### Fixed

- `vacuum analyze` on `sent_message_log` and `received_message_log`
  after the v3.1.4 cluster — CLUSTER resets the visibility map,
  degrading Index-Only Scans until VACUUM runs.

## v3.1.4 — 2026-05-18

### Changed

- Clustered `sent_message_log` and `received_message_log` by timestamp
  and tuned BRIN to `pages_per_range = 8`.

## v3.1.3 — 2026-05-18

### Changed

- `vacuum analyze` for `sent_message_log` and `received_message_log`.

## v3.1.1 — 2026-05-18

### Changed

- Reworked `chat_id` indexes on `sent_message_log` /
  `received_message_log` to compound `(chat_id, timestamp)`.

## v3.1.0 — 2026-05-14

### Added

- chaturbate: `QueryStatus` (single-streamer check) routed through a
  round-robin list of proxies. Required `proxies` field added to
  `chaturbate-checker.json`; pods without it will fail to start.

## v3.0.2 — 2026-05-12

### Removed

- `headers` key from the MyFreeCams checker config — never used.
- `block_threshold` key from the bot config — never consulted; the
  per-chat block counter is still tracked.

## v3.0.1 — 2026-05-12

### Changed

- adapter-mfc: the periodic snapshot-counts heartbeat line now reports
  `connection uptime` (time since the live websocket handshake completed,
  or `disconnected` between reconnects) in place of the lifetime
  `incomplete frames` tally, which had served its purpose confirming that
  MFC's mid-frame message flushing is handled correctly.

### Fixed

- Bot shutdown no longer panics when Telegram answers the `deleteWebhook`
  call with HTTP 400; the library expected a `nil` argument there.

## v3.0.0 — 2026-05-11

### Changed

- **Breaking — config layout.** Per-site checker settings (HTTP timeout,
  request interval, API secrets, online query endpoints) moved out of the
  bot's `config.json` into a separate `<site>-checker.json` file
  (searched in the CWD and `~/.config/siren/` unless `--checker-config`
  is given). The bot now requires two flags: `--bot-config <path>` and
  `--checker-config <path>`.
- **Breaking — secret env vars renamed.** Secrets that used to be injected
  via `XRN_SPECIFIC_CONFIG_*` (into the bot config's `specific_config`
  map) are now plain fields on the per-site checker config, with shorter
  `XRN_`-prefixed names:
  - `XRN_SPECIFIC_CONFIG_CLIENT_ID` → `XRN_CLIENT_ID` (Twitch, Kick)
  - `XRN_SPECIFIC_CONFIG_CLIENT_SECRET` → `XRN_CLIENT_SECRET` (Twitch, Kick)
  - `XRN_SPECIFIC_CONFIG_USER_ID` → `XRN_USER_ID` (Stripchat)
  - `XRN_SPECIFIC_CONFIG_PS_ID` → `XRN_PS_ID` (LiveJasmin)
  - `XRN_SPECIFIC_CONFIG_ACCESS_KEY` → `XRN_ACCESS_KEY` (LiveJasmin)

  A deployment still setting the old names gets no secret, silently.

- Checker daemon: when a bulk online/status query fails, the daemon now
  waits `min_request_interval_ms` before serving the next queued request
  instead of serving it immediately.

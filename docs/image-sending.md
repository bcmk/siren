# Sending images

Each bot caches its images' Telegram file ids, since uploads cause most timeouts.
A notification or an ad passes two steps, joined in `cmd/bot/sending_pipeline.go`:
the download step, `cmd/bot/image_downloader.go` (`imageDownloader`),
then the send step, `cmd/bot/sender.go` (`imageCache`, `trySend`).
Any other message goes to the send step alone.
A photo is `photoParams` in `cmd/bot/base_chattable.go`.
`docs/image-sending.feature` specifies the behaviour as Gherkin scenarios.

## Telegram's side

- Photo uploads time out more often than text.
  Over the 30 days to 2026-10-18, on all eleven bots, when every photo was uploaded:

  | Sends                                 | Timeout rate |
  | ------------------------------------- | ------------ |
  | `/pics` replies, all photos           | 0.30%        |
  | Alerts to chats with images on, mixed | 0.25%        |
  | Alerts to chats with images off, text | 0.14%        |
  | Other replies, text                   | 0.10%        |
  | Ads, mostly text                      | 0.01%        |

  The photo rows carry 80% of the sends and 96% of the timeouts.
  Uploads time out most often in the nightly window described in `docs/telegram-send-stalls.md`.

- A request to the Telegram Bot API times out after `telegram_timeout_seconds`, set to 5 s.
  Over the week to 2026-10-20, with the limit at 10 s,
  the first photo of a `/pics` answer timed out in 1% of uploads, against 0.5% over 30 days,
  and took 2.3 s at p99 and 5.5 s at p99.7 when it succeeded.
  Its latency also counts the send in flight on its bot,
  so those figures bound the upload from above; retries are left out.
  A bot sends one message at a time, so a timeout stalls all its sends;
  5 s halves that stall; at most 0.33% of uploads succeeded after 5 s.
- `sendPhoto` uploads and delivers in one request.
  The Bot API has no way to upload a photo without sending it,
  so a bot learns an image's id only from a real send.
- A file id works in any chat, but only for the bot that uploaded it.
  `file_unique_id` is shared across bots, but nothing can be sent by it.
- Telegram stores a photo resized to at most 2560 px a side
- A timed-out upload may still have reached the chat: the client cannot tell
- A refused file id comes back as a 400 whose description contains "file identifier"

## How a bot sends an image

1. A photo shows an image from a site, downloaded by its URL, or one shipped with the bot.
   The streamer's profile image stands in for an image the site did not report.
   An online alert or a `/pics` answer whose site reported neither shows the placeholder.
   So does a `/pics` answer before the checker's first report after a start,
   as the bot starts with no image URLs.
   An alert or a `/pics` answer about a streamer whose images `siren-set` turned off goes as text.
2. A notification enters the send queue only once its image downloads,
   when its photo shows an image from a site that the bot has cached no file id for.
   - Until then it holds back its user's notifications behind it on that bot, in order,
     and the ads too, so an alert's ad never arrives before the alert.
     Other messages are sent meanwhile.
   - Once the download step holds `maxDownloadBacklog` messages,
     a new photo skips the download.
     It takes bytes downloaded within an `imageTTL`, or else goes with the placeholder.
   - One download serves the photos queued while it waits or runs,
     or within an `imageTTL` after it, whichever bots they are for
   - A pool runs at most `maxDownloads` downloads at once
   - Downloads wait in a queue that works like the send queue.
     Photos go in the send queue's order,
     so the downloads of a `/pics` answer start before those of waiting alerts.
     A user running `maxUserDownloads` downloads waits as a cooling user does,
     so a long `/pics` answer leaves the pool to others.
   - An image over 2560 px a side is scaled down to that as a JPEG,
     so its upload carries fewer bytes.
     Images scale one at a time, so their memory does not add up.
     One goes as it is when it would take over `maxScaleBytes` to decode,
     or it is a JPEG with an EXIF orientation that rotates or flips it, which scaling would drop.
     So does one whose scaled JPEG is no smaller, when Telegram takes it as it is.
3. When its turn comes, a photo the bot has cached a file id for goes by that id
   and uploads nothing.
4. Otherwise it uploads the image's bytes:
   a shipped image's, or those downloaded for the photo, however long ago.
5. A photo with no id, and no bytes it may upload, goes with the image-unavailable placeholder,
   `res/images/image-unavailable.<lang>.png`, built by `scripts/build-image-unavailable`.
   That happens when its download failed, or Telegram refused its image,
   and its profile image could not stand in,
   when its id was refused or expired after it was queued,
   when the download step was full as it was queued,
   or while the bot has stopped uploading the image it would send:
   its profile image once its own image failed to download or Telegram refused it, else its own.
   In that last case the placeholder goes by its id alone, as uploads are stalling.
   The profile image stands in only for a failed download or a refused image.
   In the other cases its id would rarely serve,
   as it serves only within an `imageTTL` of its download.
   A photo that cannot send the placeholder either
   goes as text opening with the image-unavailable line.
   An ad is dropped instead of either.
6. Telegram answers an upload with the photo's sizes, and the bot caches the largest one's file id.

An image from a site shows only in messages queued within `imageTTL`, a minute, of its download,
since the site may put a new image under the same URL.
A message queued in time shows it however late it is sent.
So a `/pics` answer sent minutes after its alerts uploads its images again.
A shipped image never changes, so its id serves any message.
A bot caches an id for `imageIDTTL`, an hour.

## When it fails

- **The download fails:** the photos fall back to the profile image,
  each taking it as a new photo would: by its file id, its bytes, or a download.
  An image Telegram would refuse fails its download: one downloading over 10 MB,
  one over 10000 in width plus height even after scaling,
  or one with a side over 20 times the other.
  The bot caches the profile image's file id under the profile image's URL.
  When the streamer has no profile image, it fails too, or the download step is full,
  they go with the placeholder.
  The profile image's download starts only once the image's fails,
  so two timeouts can hold back a photo and that user's later notifications and ads on that bot.
  A photo the bot gains a file id for meanwhile goes by it instead.
  The next alert of that URL tries again.
- **Telegram refuses the id:** the photo goes by an id the bot gains meanwhile,
  uploads the bytes downloaded for it, or else goes with the placeholder
- **Telegram refuses the image** from a site, for its content, such as `IMAGE_PROCESS_FAILED`:
  the photo falls back to the profile image, as after a failed download,
  so it goes with the profile image, the placeholder, or as text.
  Photos of that image queued within an `imageTTL` do the same,
  and the bot uploads the image again only after that. An ad is dropped instead.
  A photo already past the download step goes back to it for the profile image,
  and its user's later notifications and ads on that bot go back behind it.
- **The upload times out:** the bot stops uploading the image for an `imageTTL`.
  Photos that would send it meanwhile go by a file id,
  with the placeholder by its id, or else as text.
  The timed-out photo goes the same way
  after the longer of `timed_out_upload_postpone_ms` and the chat's send gap:
  `user_cooldown_ms`, or `group_cooldown_ms` in a group or channel.

## Logs

- `sent_message_log.result` is -11 for a refused id, -12 for an ad dropped without a send attempt,
  and -14 for an image Telegram refused
- `sent_message_log.image_mode` is 0 for a message without an image,
  1 for a photo send by file id and 2 for a photo upload, whatever the result.
  It is also 0 for any message the bot skipped or dropped without trying to send it.
  Rows logged before v6.9.0 have 0 for a photo send by file id too,
  and rows logged before v6.1.0, released 2026-10-20, have 0 for every photo.
- `sent_message_log.latency` counts from when a message first enters the send queue,
  so it leaves out the first wait in the download step
- `performance_log` times each download, kind 2, with `failed` in its data,
  `fallback_image` set for one first wanted in place of an image that failed or was refused,
  and `scale_ms` timing the scaling of an image over 2560 px a side, its wait for others included

# Change log

What matters to users of passerby, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the version numbers follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.0.0]

The first release. A human had the idea, directed the planning and reviewed the changes. Most of the code was written by AI
coding agents. See the [disclaimer](https://github.com/anbarsaleem/passerby/blob/main/DISCLAIMER.md).

### Added

- Temporary, view-only Jellyfin users with an end time, limited to the libraries you pick. Optional permissions for
  downloads, live TV, SyncPlay, transcoding, access from outside, and changing their own settings.
- An interactive interface in the terminal, and one with plain questions and answers for screen readers.
- Unlocking a user that Jellyfin has disabled after too many wrong passwords.
- Signing a user out on all devices, without a change to the account.
- Commands for the same, with JSON output for scripts.
- Sign-in as an administrator with Quick Connect, a password or an API key, for more than one server.
- `passerby serve`, which signs out and removes users when their time is over, with a health check and notices to Discord or
  Slack, and `passerby reap` for a scheduler.
- The guard, an optional proxy in front of Jellyfin that asks for a sign-in for media, and ends what is still playing when a
  user's time is over.
- A comparison of this computer's clock with the server's before a user is created, extended or removed at
  the end of their time.
- Programs for Linux, macOS and Windows on amd64 and arm64, and a container image.

[1.0.0]: https://github.com/anbarsaleem/passerby/releases/tag/v1.0.0

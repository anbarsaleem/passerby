# Security

## Report a problem

Please do not open a public issue for a security problem. Use GitHub's private form instead:
**[Report a vulnerability](https://github.com/anbarsaleem/passerby/security/advisories/new)**. You need a GitHub account.
Only the maintainers see your report.

Helpful to know: the versions of passerby and Jellyfin, what someone could do, and the steps to see it. Please leave out
real addresses, tokens, passwords and user names. Try things only on a server of your own.

This is a small project that people work on in their spare time, so there is no promise of an answer within a certain time.
You will be named in the advisory if you like.

## Which versions get fixes

Only the latest release.

## What counts

Especially: a guest who can do more than the review showed or who keeps access after the end, passerby changing or removing
an account that it did not make, a token or password that ends up where it does not belong, or a way through the guard.

[docs/security.md](docs/security.md) describes what passerby protects and what it cannot. A gap in Jellyfin itself belongs
to [the Jellyfin project](https://github.com/jellyfin/jellyfin/security), but tell us too if it helps a guest.

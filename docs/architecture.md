# How the code is organised

For contributors. [security.md](security.md) says why some of it is the way it is.

## Packages

```text
                         cmd/passerby
                              |
                         internal/cli          flags, prompts, printing
                         /    |     \
              internal/tui    |      \
                         \    |       \
                       internal/app    internal/service ---- internal/reaper
              create, extend, revoke,  serve: health check,  ends expired access
              sign in, connect         notices
                         |                     |
          +--------------+---------+           + - - - internal/guard
          |              |         |             started by serve, a proxy in
  internal/config  internal/policy |             front of Jellyfin
  saved servers    internal/marker |
  and tokens       internal/ttl    |
                              internal/jellyfin ---- HTTP ---> Jellyfin

  internal/core: types, interfaces and errors that all of them use
```

| Package | Task |
| --- | --- |
| `cmd/passerby` | Starts the program and handles signals. |
| `internal/cli` | The commands. They read flags, call `app`, `service` or `reaper`, and print. |
| `internal/tui` | The interactive interface, full-screen and plain. It has no rules of its own and goes through `app`. |
| `internal/app` | What the commands and the interactive interface have in common. It never prints or asks. |
| `internal/service` | What `passerby serve` does: it runs the reaper and the guard, answers health checks and sends notices. |
| `internal/reaper` | One pass over all users, and the loop around it. |
| `internal/guard` | The optional proxy, see [guard.md](guard.md). |
| `internal/policy` | Decides what a guest may do, and compares what was sent with what was stored. |
| `internal/marker` | Writes and reads the end time in an account. |
| `internal/ttl` | Turns `3d` or `2030-01-31 18:00` into a time, and back. |
| `internal/config` | The settings folder, its file permissions and its lock. |
| `internal/jellyfin` | The only package that knows Jellyfin's addresses, headers and JSON, apart from the guard. |
| `internal/core` | Shared types and interfaces. No input or output, only the standard library. |
| `internal/testutil` | A pretend Jellyfin, a clock that tests can move, and a pretend reverse proxy. |
| `test/integration` | Tests with a real, new Jellyfin. |

## Creating a guest

`app.Service.Create`, in `internal/app/create.go`:

1. Check everything that needs no server: the name, the time and the permissions.
2. Ask the server: is this an administrator, do the libraries exist, is the background service healthy, is the name free?
3. Create the account with a random password. Its ID is reported at once, in case the program is killed now.
4. Compute the policy from the one that the server returned, add the marker, and send both in one request.
5. Read the account back, and compare the marker and every field.
6. Return the password.

If step 4 or 5 fails, or the user presses Ctrl+C, `undo.go` deletes the account, or at least disables it. If the answer to
step 3 is lost, it deletes only an account that is new and accepts the random password.

## Setting up a new server

`app.Setup`, in `internal/app/setup.go`. `app.Link` calls it when it needs the server and its credential, until a key is saved:

1. Read the password, and check that a key could be saved. Nothing has been sent yet.
2. Ask for the server's ID, and whether the wizard is finished.
3. If it is not, give the first user the name and password. Jellyfin refuses that if this user has a password already.
4. Sign in with the password. If that fails, the server is someone else's: stop.
5. Finish the wizard, make an API key, try it, save it, and sign out.

`reap` uses the same code with `SavedOnly`: it takes the saved key, with the same checks, and changes nothing.

Each step can be repeated, so the next attempt goes on where the last one was interrupted. `AwaitWizard` keeps the guard closed
until the wizard is finished.

## Ending a guest's time

`reaper.Reaper.RunOnce`, in `internal/reaper/reaper.go`. `serve` calls it at least every 15 seconds, `reap` once:

1. `app.Link` checks the server's ID, the administrator rights and the clocks.
2. List all users. Keep those with a valid marker whose time is over and who are not administrators.
3. Send their devices a message and stop playback, for 3 seconds at most. Errors do not matter.
4. Disable all of them, a few at the same time.
5. Delete those whose marker says so, within 10 seconds in all. The next pass takes care of the rest.

Steps 4 and 5 read the account again right before they change it.

## Rules that must not be broken

- **Never disable or delete an account without a valid marker, or an administrator.** Read it again right before the change.
  If something cannot be read, do nothing.
- **Never show a password before the server has proven that it stored the limits.**
- **Never give a guest a permission that uses a field from `alwaysOff`** in `internal/policy`.
- **Always change the policy that the server returned**, with unknown fields kept. Writing a policy replaces all of it.
- **Never send a credential before the server's ID is checked**, or to an address that it was not saved for. The one exception is
  the setup password for a server whose ID nobody knows yet.
- **Never finish the setup wizard for someone else.** The administrator's password must have worked first.
- **Wrap credentials in `core.Secret`.** They never go into logs, errors, flags or environment variables.
- **Text from the server is not trusted.** Show it only through `core.SanitizeText`, and compare it without.
- **Each network call has a time limit, and each answer a size limit.**
- **The time comes from `core.Clock`**, so that tests can move it.
- A changed marker format gets a new version. Older versions of passerby must see it as damaged and leave the account alone.

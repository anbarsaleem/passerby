# Commands

This page is what each command prints with `--help`. It is made by `make commands-doc`, so do not edit it.
`passerby completion --help` explains how to get completion with the Tab key in your shell.

Commands end with status 0 if they worked, 1 if they failed, 2 if they were typed wrongly, and 130 after Ctrl+C.

## passerby

```text
passerby creates Jellyfin users that are for watching, not for managing the
server, and removes them when their time runs out.

Run it without arguments in a terminal for the interactive interface.

Usage:
  passerby [flags]
  passerby [command]

Available Commands:
  completion  Generate the autocompletion script for the specified shell
  create      Create a temporary user
  extend      Change when a temporary user expires
  help        Help about any command
  libraries   List the server's libraries
  list        List temporary users
  presets     List the permission presets and permissions
  reap        Remove expired users once, then exit
  revoke      End a temporary user's access now
  serve       Keep removing users as they expire
  server      Manage the servers passerby knows
  show        Show one temporary user
  sign-out    Sign a temporary user out on all devices
  tui         Open the interactive interface
  unlock      Let a temporary user in again after too many wrong passwords
  version     Print the version
  whoami      Show the server and the account in use

Flags:
  -h, --help   help for passerby

Use "passerby [command] --help" for more information about a command.
```

## passerby create

```text
Create a temporary user

Usage:
  passerby create NAME (--ttl DURATION | --until TIME) [flags]

Flags:
      --allow strings         permission to add to the preset, repeatable
      --deny strings          permission to take away, repeatable
      --dry-run               check everything but change nothing
  -h, --help                  help for create
      --json                  print JSON
      --library stringArray   library name or ID the user may see, repeatable (default all)
      --max-sessions int      devices that may be signed in at once (default from the preset)
      --max-ttl string        longest time from now to accept (default 90d)
      --on-expiry string      what happens when the time runs out: delete or disable (default "delete")
      --preset string         permission preset, see "passerby presets" (default "watch")
      --server string         saved server to use instead of the default one
      --skip-health-check     do not check that the background service is running
      --ttl string            how long the user lasts, such as 12h, 3d or 1w2d
      --until string          end time, such as "2030-01-31 18:00", or a date for the end of that day
```

## passerby extend

```text
Change when a temporary user, given by name or ID, expires.

--ttl adds to the current expiry, or to now if that has passed. --until sets the
time and may also shorten it. An expired, disabled user is enabled again.

Usage:
  passerby extend USER (--ttl DURATION | --until TIME) [flags]

Flags:
  -h, --help             help for extend
      --json             print JSON
      --max-ttl string   longest time from now to accept (default 90d)
      --server string    saved server to use instead of the default one
      --ttl string       how much time to add, such as 12h, 3d or 1w2d
      --until string     end time, such as "2030-01-31 18:00", or a date for the end of that day
```

## passerby libraries

```text
List the server's libraries

Usage:
  passerby libraries [flags]

Flags:
  -h, --help            help for libraries
      --json            print JSON
      --server string   saved server to use instead of the default one
```

## passerby list

```text
List temporary users

Usage:
  passerby list [flags]

Flags:
  -h, --help            help for list
      --json            print JSON
      --server string   saved server to use instead of the default one
```

## passerby presets

```text
List the permission presets and permissions

Usage:
  passerby presets [flags]

Flags:
  -h, --help   help for presets
      --json   print JSON
```

## passerby reap

```text
Ends the access of every user whose time has run out, then exits. If you do
not use the background service, run it every minute, for example from cron. It
fails if any user could not be dealt with, or has an expiry that cannot be read;
the next run tries again.

Instead of a saved server, the server can come from the environment. These
variables win over the default server and cannot be combined with --server:
  PASSERBY_URL           address of the server
  PASSERBY_API_KEY_FILE  file with an API key
  PASSERBY_SERVER_ID     ID the server must have (recommended)
  PASSERBY_ALLOW_HTTP    "true" permits plain HTTP on a private network

Usage:
  passerby reap [flags]

Flags:
      --dry-run         show what would happen, without changing anything
  -h, --help            help for reap
      --server string   saved server to use instead of the default one
```

## passerby revoke

```text
Sign out a temporary user, given by name or ID, and delete the account.

Usage:
  passerby revoke USER [flags]

Flags:
  -h, --help            help for revoke
      --json            print JSON
      --server string   saved server to use instead of the default one
      --yes             do not ask for confirmation
```

## passerby serve

```text
Runs until it is stopped and ends the access of each user when their time runs
out. Run it as a service or in a container.

Instead of a saved server, the server can come from the environment. These
variables win over the default server and cannot be combined with --server:
  PASSERBY_URL           address of the server
  PASSERBY_API_KEY_FILE  file with an API key
  PASSERBY_SERVER_ID     ID the server must have (recommended)
  PASSERBY_ALLOW_HTTP    "true" permits plain HTTP on a private network

A new Jellyfin server has no API key yet. To have passerby set the server up, give
it a password instead of a key. passerby then finishes the setup wizard, makes an
API key and keeps it in its settings folder as the server "jellyfin":
  PASSERBY_SETUP_PASSWORD_FILE  file with the administrator's password
  PASSERBY_SETUP_USER           the administrator's name (default "admin")

Usage:
  passerby serve [flags]

Flags:
      --guard-grants string            who may play without a token what a sign-in at the same address has started: public (default, for public addresses that
                                       a trusted proxy names), all (also private addresses and clients without a proxy) or off (or set PASSERBY_GUARD_GRANTS)
      --guard-listen string            address for the guard, a proxy in front of the server that asks for a sign-in for media, such as 127.0.0.1:8097 (or set PASSERBY_GUARD_LISTEN)
      --guard-trusted-proxies string   addresses or networks, separated by commas, of proxies that tell the guard the client's address (or set PASSERBY_GUARD_TRUSTED_PROXIES)
      --health-listen string           address for health checks, or "off" (default 127.0.0.1:8098, or PASSERBY_HEALTH_LISTEN)
  -h, --help                           help for serve
      --log-format string              text or json (default "text")
      --server string                  saved server to use instead of the default one
      --webhook-url-file string        file with a Discord or Slack webhook address that is told about trouble (or set PASSERBY_WEBHOOK_URL_FILE)
```

## passerby server

```text
Manage the servers passerby knows

Usage:
  passerby server [flags]
  passerby server [command]

Available Commands:
  add         Add a server and sign in as an administrator
  list        List the servers
  login       Sign in to a saved server again
  remove      Sign out of a server and forget it
  set-health  Change the health address of the background service
  use         Choose the default server

Flags:
  -h, --help   help for server

Use "passerby server [command] --help" for more information about a command.
```

## passerby server add

```text
Add a server and sign in as an administrator

Usage:
  passerby server add NAME --url URL [flags]

Flags:
      --allow-http          allow plain HTTP to a private address
      --api-key-file file   read an API key from this file, or from standard input if it is -
      --health-url string   the health address of passerby's background service, saved but not contacted
  -h, --help                help for add
      --password            ask for a user name and password instead of using Quick Connect
      --url string          the server's address, such as https://jellyfin.example.com
```

## passerby server list

```text
List the servers

Usage:
  passerby server list [flags]

Flags:
  -h, --help   help for list
      --json   print JSON
```

## passerby server login

```text
Sign in to a saved server again

Usage:
  passerby server login NAME [flags]

Flags:
      --api-key-file file   read an API key from this file, or from standard input if it is -
  -h, --help                help for login
      --password            ask for a user name and password instead of using Quick Connect
```

## passerby server remove

```text
Sign out of a server and forget it

Usage:
  passerby server remove NAME [flags]

Flags:
  -h, --help   help for remove
      --yes    do not ask for confirmation
```

## passerby server set-health

```text
Save where passerby can ask whether its background service is running, such as
http://127.0.0.1:8098/healthz. An empty URL removes the address, as --clear does.

Usage:
  passerby server set-health NAME (URL | --clear) [flags]

Flags:
      --clear   remove the health address
  -h, --help    help for set-health
```

## passerby server use

```text
Choose the default server

Usage:
  passerby server use NAME [flags]

Flags:
  -h, --help   help for use
```

## passerby show

```text
Show one temporary user, given by name or ID.

Usage:
  passerby show USER [flags]

Flags:
  -h, --help            help for show
      --json            print JSON
      --server string   saved server to use instead of the default one
```

## passerby sign-out

```text
End all sign-ins of a temporary user, given by name or ID. The account, its
password and its expiry stay, so the user can sign in again. This also helps when
Jellyfin refuses a sign-in because too many devices are signed in.

The user has no access for a few seconds. If this is killed just then, it stays
so: run "passerby unlock", and then this again.

Usage:
  passerby sign-out USER [flags]

Flags:
  -h, --help            help for sign-out
      --json            print JSON
      --server string   saved server to use instead of the default one
      --yes             do not ask for confirmation
```

## passerby tui

```text
Open the interactive interface, as "passerby" without arguments does.

With --accessible, or if ACCESSIBLE=1 is set, it uses plain questions and answers
that work with a screen reader. A yes or no must then be typed after its question.
All other answers are read in order, also if they were typed or sent ahead.

Usage:
  passerby tui [flags]

Flags:
      --accessible      use plain questions and answers, for screen readers
  -h, --help            help for tui
      --server string   saved server to use instead of the default one
```

## passerby unlock

```text
Unlock a temporary user, given by name or ID, that Jellyfin has disabled after too
many wrong passwords. The password and the expiry stay as they are.

passerby recognises a lockout by the number of wrong passwords that Jellyfin has
counted. In rare cases an administrator disabled such a user on purpose, so this
asks first. With --yes it does not ask, and refuses a user that was disabled for
another reason unless you add --by-hand.

Usage:
  passerby unlock USER [flags]

Flags:
      --by-hand         with --yes, also enable a user that was not locked by wrong passwords
  -h, --help            help for unlock
      --json            print JSON
      --server string   saved server to use instead of the default one
      --yes             do not ask for confirmation
```

## passerby version

```text
Print the version

Usage:
  passerby version [flags]

Flags:
  -h, --help   help for version
```

## passerby whoami

```text
Show the server and the account in use

Usage:
  passerby whoami [flags]

Flags:
  -h, --help            help for whoami
      --json            print JSON
      --server string   saved server to use instead of the default one
```

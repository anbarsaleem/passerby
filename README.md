# passerby

**A Jellyfin TTL user tool.**

passerby lets you (or your agent lol) give someone a Jellyfin account for a few hours, days or weeks (so they can watch your *Linux ISOs* iykyk). The account is for watching, not for
managing the server, and when its time is over it is signed out and removed. Jellyfin itself leaves
[a few things](#what-jellyfin-leaves-open-to-every-user) open to every account.

```text
 passerby  New user on home: step 6 of 6, review
────────────────────────────────────────────────────────────────────────────────

  Name       sam
  Until      2030-01-05 15:04 CET (UTC+01:00), in 3d, then deleted
  Can        watch and listen, have media converted for their device, connect
             from outside your home network, be signed in on 2 devices at once
  Libraries  only 2 of 4: Movies, Shows
  Cannot     manage the server, download files, change or delete media,
             control other users' devices, watch live TV, watch in sync with
             others, change their own settings, name and password
```

passerby is an unofficial tool that works with Jellyfin. It is not made, approved or supported by the
[Jellyfin project](https://jellyfin.org).

A human had the idea, directed the planning and reviewed the changes. Most of the code was written by AI coding agents. See
the [disclaimer](DISCLAIMER.md).

- [What a guest can and cannot do](#what-a-guest-can-and-cannot-do)
- [Install](#install)
- [First steps](#first-steps), or [the same with commands](#the-same-with-commands)
- [Remove users on time: the background service](#remove-users-on-time-the-background-service)
- [Close the gap for media addresses: the guard](#close-the-gap-for-media-addresses-the-guard)
- [Known limits](#known-limits)
- [Uninstall](#uninstall)

## What a guest can and cannot do

| | |
| --- | --- |
| **Can** | Browse and play films, shows and music, in all libraries or only those you pick. Keep their own favourites, played marks and playlists. Be signed in on 2 devices at once. |
| **Can, if you allow it** | Download files, watch live TV, watch in sync with others (SyncPlay), change their own name, password and settings. |
| **Cannot** | Change the server's settings, change or delete media, make accounts, give themselves more time, control other people's devices (with Jellyfin 12.4). |

You can also take away the conversion of media (transcoding) and access from outside your home network. An administrator can
be neither made nor removed with passerby, and it never touches accounts that it did not make.

### What Jellyfin leaves open to every user

These work for every Jellyfin account, so also for a guest, and passerby cannot turn them off:

- Fetch the original file of anything they may watch, even without the permission to download.
- Make public playlists, which stay after the account is gone, and start a library scan.
- See the names and permissions of the other accounts, and some of the server's settings and folder names.
- Restart Jellyfin from your own network. This does not even need an account.
- Send commands to sessions of API keys, which other programs use. **With Jellyfin 10.11 to all sessions:** a guest can stop
  other people's films and show messages on their screens.

The [guard](#close-the-gap-for-media-addresses-the-guard) closes most of these.
[docs/security.md](docs/security.md#what-jellyfin-leaves-open) has the whole list.

## Install

You need a Jellyfin server and an administrator account on it. passerby is one program without an installer. It does not
have to run on the same computer as Jellyfin.

### Download

Pick the file for your computer from the [latest release](https://github.com/anbarsaleem/passerby/releases/latest):

| System | Most computers | ARM |
| --- | --- | --- |
| Linux | `passerby_linux_amd64.tar.gz` | `passerby_linux_arm64.tar.gz`, such as a Raspberry Pi with a 64-bit system |
| macOS | `passerby_darwin_amd64.tar.gz`, Macs with an Intel processor | `passerby_darwin_arm64.tar.gz`, Macs with an M1 or newer |
| Windows | `passerby_windows_amd64.zip` | `passerby_windows_arm64.zip` |

**Linux and macOS:** download it in a terminal, with the name of your file:

```sh
curl -fLO https://github.com/anbarsaleem/passerby/releases/latest/download/passerby_linux_amd64.tar.gz
```

**On every system, before you unpack it,** you can check that GitHub built the file from this source code. This needs the
[GitHub CLI](https://cli.github.com) and a GitHub account. Go on only if it reports success:

```sh
gh attestation verify passerby_linux_amd64.tar.gz --repo anbarsaleem/passerby
```

**Linux and macOS:** unpack and install it:

```sh
tar -xzf passerby_linux_amd64.tar.gz passerby
sudo install -d /usr/local/bin
sudo install -m 0755 passerby /usr/local/bin/
passerby version
```

**Windows:** unpack the zip file, open the folder, right-click an empty spot in it, choose "Open in Terminal" and type
`.\passerby.exe`. Wherever this page says `passerby`, type `.\passerby.exe`.

The programs are not signed with an Apple or Microsoft certificate, so your system may warn you or refuse to start one that
you downloaded with a browser.

### Container

`ghcr.io/anbarsaleem/passerby` is meant for the [background service](#remove-users-on-time-the-background-service). To
create guests, install the program as well, unless passerby has [set up the server](#with-a-new-jellyfin-server) itself.

### With Go

```sh
go install github.com/anbarsaleem/passerby/cmd/passerby@latest
```

Or from the source code, which needs Go and git:

```sh
git clone https://github.com/anbarsaleem/passerby
cd passerby
make build    # writes the program ./passerby
```

## First steps

Start it in a terminal:

```sh
passerby
```

1. **Address.** Type the address that your guests will use, because passerby puts it on the card for them. With an address
   such as `http://192.168.1.10:8096`, only people in your own network can watch, and passerby asks whether plain HTTP is
   fine.
2. **Sign in** as an administrator. With Quick Connect you get a code: open Jellyfin in a browser, click your user picture,
   then Quick Connect, and type it there. If Quick Connect is off on your server, choose the user name and password instead.
3. **Create a guest.** Press `n` and answer six questions: name, time, what happens at the end, libraries, permissions, and
   a last look. The usual choices are already set. Nothing is created before you press `y` at the end.
4. **Send the card** to your guest. The password is shown only this once.

   ```text
     Done. Send this to your guest:

       Address:   https://jellyfin.example.com
       User name: sam
       Password:  abcdefghjknprstuwxyzab
       Expires:   2030-01-05 15:04 CET (UTC+01:00)
   ```

5. **Set up the [background service](#remove-users-on-time-the-background-service).** Without it, nobody is removed.

In the list, `e` gives a guest more time, `x` ends their access now, `u` lets a guest in again after too many wrong
passwords, and `?` shows help. In the details of a guest (`Enter`), `o` signs out all their devices. `passerby tui --accessible` asks
plain questions instead of drawing a screen, for screen readers.

## The same with commands

```sh
passerby server add home --url https://jellyfin.example.com   # shows a code for Quick Connect
passerby libraries                                            # the names for --library
passerby create sam --ttl 3d --library Movies --library Shows
passerby list
passerby extend sam --ttl 1d
passerby unlock sam                                           # after too many wrong passwords
passerby sign-out sam                                         # on all devices, the password still works
passerby revoke sam
```

- A server on your own network without HTTPS needs `--allow-http`. `--password` asks for a user name and password instead of
  using Quick Connect.
- `create --until "2030-01-31 18:00"` sets an end time. `--on-expiry disable` keeps the account but locks it, so that
  `extend` can bring it back. `--dry-run` only shows what would be created.
- `--allow downloads` and `--deny transcoding` change what a guest may do. `passerby presets` lists the words for this.
- Most commands print JSON with `--json`, for scripts.

[docs/commands.md](docs/commands.md) has every command with its options.

## With a new Jellyfin server

If you are about to install Jellyfin with Docker Compose, or with a tool such as Ansible, passerby can be part of it from the
first start. You choose the administrator's password, and passerby finishes Jellyfin's setup, makes an API key for itself and
starts working: see [A new server](examples/README.md#a-new-server). This needs passerby 1.1.0 or newer.

## Remove users on time: the background service

Jellyfin has no expiry date for accounts. passerby writes the end time into the account, and something must look at the
clock and act on it. That is `passerby serve`. **While it does not run, guests keep their access.** When it runs again, it
first removes everyone whose time is over.

To try it, use the server that you have just added, and leave the window open:

```sh
passerby serve
```

For lasting use, it should start by itself on a computer that is always on, such as the one with Jellyfin. The shortest way
on Linux is cron. Run `crontab -e` as the user who added the server, and add this line, which looks once a minute:

```cron
* * * * * /usr/local/bin/passerby reap >/dev/null
```

On macOS and Windows, let the scheduler of the system run `passerby reap` every minute. Nobody has written instructions for
that yet.

[examples/](examples/README.md) has step-by-step instructions for a container, a systemd service and a systemd timer. They
use an API key instead of your sign-in. With a released image there is nothing to build: leave out `docker build` and write
`image: ghcr.io/anbarsaleem/passerby:1.1.0` into `compose.yaml`.

If `passerby serve` runs on the computer where you create guests, save its health address:

```sh
passerby server set-health home http://127.0.0.1:8098/healthz
```

passerby then refuses to create a guest while the service does not answer or has not managed to look for expired guests
lately. This does not prove that the service looks after **this** server: it does not say which one it works for. If you
have several servers, each needs a service of its own, and you must give each the right address.

## Close the gap for media addresses: the guard

Jellyfin sends a film to anyone who knows its exact address, even without a sign-in, so an address that a guest has saved
goes on working after their account is gone. The guard is an optional part of `passerby serve` that stands between your
reverse proxy and Jellyfin and asks for a valid sign-in. It also closes most of what Jellyfin leaves open to every user. It
cuts what is still playing when a guest's time is over. It needs a reverse proxy, and it has not been tried with every player:
read [docs/guard.md](docs/guard.md) before you turn it on.

## Known limits

- **Nobody is removed while neither `passerby serve` nor `passerby reap` runs.**
- **Saved media addresses go on working** without the guard, as above.
- **What can be watched can be recorded.** passerby cannot prevent that.
- **Jellyfin leaves some things open to every user**, [see above](#what-jellyfin-leaves-open-to-every-user).
- **Hidden libraries are not secret.** A guest who knows the ID of an item in a library you did not pick can read its title
  and description, but not play it.
- **Other services can keep a guest.** Some programs next to Jellyfin make an account of their own for anyone who signs in
  with a Jellyfin account. Seerr (earlier Jellyseerr) does so: a guest could sign in there and request films, and passerby
  does not remove that account at the end. In Seerr, open Settings, then Users, and turn off
  ["Enable New Jellyfin Sign-In"](https://docs.seerr.dev/using-seerr/users/adding-users/). People who already have an
  account there can still sign in. Look for a similar setting in other services, or do not let guests reach them.
- **Too many wrong passwords lock a guest out.** After about 10 in a row, Jellyfin disables the account. The list shows it as
  `locked`, and `passerby unlock NAME` lets the guest in again.
- **Too many devices keep a guest out.** At the limit (2 devices, unless you choose another number), Jellyfin refuses every
  further sign-in, even on a device that is signed in already. `passerby sign-out NAME` ends all of the guest's sign-ins, and
  they can sign in again with the same password.
- **The clocks must agree.** If your computer's clock and the server's differ by 5 minutes or more, passerby creates and
  extends nobody, and does not remove expired guests, until they are right.
- **A guest lasts at most 90 days** unless you raise that with `--max-ttl`, and never more than 5 years from now.

### Supported versions

passerby is tested with Jellyfin 12.4. Jellyfin 10.11 mostly works, but there guests can control other people's sessions, as
said above, and wrong passwords never lock an account. With any version but 12.4, passerby warns when you add the server.

## Uninstall

1. Remove the guests **first**, as nobody does it for you later: `passerby list`, then `passerby revoke NAME` for each.
2. Stop the background service, or remove the line from your crontab. If you used the guard, follow
   [Going back](docs/guard.md#going-back).
3. Sign out and forget each server: `passerby server remove home`. If you made an API key, delete it in Jellyfin under
   Dashboard, API Keys.
4. Delete the program (`sudo rm /usr/local/bin/passerby`) and its settings folder: `~/.config/passerby` on Linux,
   `~/Library/Application Support/passerby` on macOS, `%AppData%\passerby` on Windows.

What can stay on the server: guests that you did not remove, public playlists that guests made, and entries in Jellyfin's
activity log. passerby installs nothing in Jellyfin.

## Similar tools

- [jfa-go](https://github.com/hrfee/jfa-go) is a web application for managing Jellyfin users: people sign up themselves
  through invite links, accounts can expire, and it has many more functions, such as password resets and messages to users.
- [Wizarr](https://github.com/wizarrrr/wizarr) is a web application for invite links to Jellyfin, Plex, Emby and other
  servers, which can limit how long access lasts and guides new users through installing the apps.

passerby has no web page and no sign-up: you create each guest yourself in a terminal.

## More

- [How it protects you, and what it does not do](docs/security.md)
- [Report a security problem](SECURITY.md)
- [Contributing](CONTRIBUTING.md) and [how the code is organised](docs/architecture.md)
- [What has changed](CHANGELOG.md)

## Licence

[MIT](LICENSE). The archives and the image contain the licences of all software that is part of the program, in
`THIRD_PARTY_LICENSES.txt`.

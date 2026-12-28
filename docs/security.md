# Security

What passerby protects, how, and where that ends. To report a problem, see [SECURITY.md](../SECURITY.md).

- [Who is protected from whom](#who-is-protected-from-whom)
- [Your sign-in](#your-sign-in)
- [Setting up a new server](#setting-up-a-new-server)
- [How a guest is limited](#how-a-guest-is-limited)
- [The expiry marker](#the-expiry-marker)
- [The end of a guest's time](#the-end-of-a-guests-time)
- [What Jellyfin leaves open](#what-jellyfin-leaves-open)

## Who is protected from whom

| | From | How |
| --- | --- | --- |
| Your server | a guest | Jellyfin itself enforces the permissions that passerby sets, and passerby checks that they were stored. |
| Your server | a guest whose time is over | The account is disabled, which ends its sign-ins, and then deleted. |
| Your other accounts | a mistake in passerby | It changes only accounts with a valid marker that are not administrators. In doubt it does nothing. |
| Your sign-in | other users of your computer | It is in a file that only you can read. |
| Your sign-in | the network, or another server at the same address | HTTPS, and a check of the server's ID before the sign-in is sent. |

Not protected:

- From an administrator of your Jellyfin server, or from someone who controls the computer that passerby runs on. Both can
  do everything.
- From guests who record what they watch or pass on their password.
- From what Jellyfin leaves open to every user, [see below](#what-jellyfin-leaves-open).

## Your sign-in

passerby needs the rights of an administrator, as only those can make and remove accounts. With Quick Connect or a password
it keeps the **token** that Jellyfin gives it, never the password. An **API key** is kept as it is, and does not expire.

| System | Folder |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/passerby`, usually `~/.config/passerby` |
| macOS | `~/Library/Application Support/passerby` |
| Windows | `%AppData%\passerby` |

`PASSERBY_CONFIG_DIR` chooses another folder. `config.json` has the servers and nothing secret. `credentials.json` has the
tokens and keys. They are not encrypted, so a backup of the folder contains them.

On Linux and macOS, the folder has mode 0700 and the files 0600. If others can read the tokens, or they belong to another
user, passerby refuses to use them and says how to repair it. The same goes for the file of an API key or a webhook address,
except that a container platform may mount it read-only and owned by root. On Windows, passerby relies on the access rules
of the `AppData` folder and does not check them, and it does not check key files either.

Tokens, keys and passwords are never taken from the command line or from an environment variable, where other programs could
see them, and never appear in logs or errors. The one password that is shown is the new guest's, once.

- **The right server.** passerby remembers the server's ID when you add it. Each time, it asks for the ID first, and does
  not send the token if it is another one. The ID is public, so this protects from a mix-up, and HTTPS protects from an
  attacker.
- **Plain HTTP** works only after you allow it, and only to private addresses. Without permission it works only to the same
  computer.
- **Redirects** to another address are not followed.

**Are you an administrator?** passerby looks at the account of the token, and also asks for something that Jellyfin gives
only to administrators (`/Auth/Providers`). Only the second works for API keys. It does so when it connects and again before
it creates or changes a guest.

`passerby server remove` signs the token out. An API key works until you delete it in Jellyfin's dashboard.

## Setting up a new server

With `PASSERBY_SETUP_PASSWORD_FILE`, `passerby serve` makes a new server ready [without a step by
hand](../examples/README.md#a-new-server). Without this variable, it never touches the setup wizard.

**The password** comes from a file with the same access rules as a key file. passerby sends it to create the administrator and to
sign in once, and does not save it. That sign-in ends as soon as there is an API key, which is saved like any other. If the key
cannot be saved, passerby deletes it on the server again.

**An open wizard belongs to whoever comes first.** Jellyfin lets everyone use it who reaches the server, until it is finished. So
passerby finishes it as soon as Jellyfin answers, and the guard stays closed until then. If passerby cannot do that, for example
because it may not read the password file, the wizard stays open: its log says why. If someone else was faster, passerby
notices that its password does not fit, changes nothing and says so. Then start over with an empty server.

**It does not take over a server.** Jellyfin does not let the wizard change a first user who has a password, and passerby does not
try anything else. On a server that is set up, it needs the name and password of an administrator, like you. A refused password is
not sent again, as many wrong ones could lock the account.

**The first server that answers is trusted**, because a new server's ID cannot be known. passerby saves the ID with the key, and from
then on sends nothing to another server. If you know the ID, set `PASSERBY_SERVER_ID`.

**A key that you delete stays deleted.** passerby makes a new one only after `passerby server remove jellyfin`, or if its settings
folder is lost.

## How a guest is limited

A new Jellyfin account can at first see everything and download. Jellyfin offers no way to create a limited one, so passerby
works in this order:

1. Create the account with a random password of 22 letters, about 95 bits, that nobody has seen yet.
2. Set the permissions and the end time together.
3. Read the account again and compare it with what was sent.
4. Only then show the password.

If a step fails or you press Ctrl+C, passerby deletes the account, or disables it if that does not work, and tells you if
neither did.

**If passerby is killed between steps 1 and 2,** for example with a second Ctrl+C, or the computer loses power, it cannot
clean up. Then an account can stay that is no administrator but may see all libraries and download, and that has no end
time. No service removes it, and `passerby list` does not show it. Its password was never shown or saved, so nobody knows
it, but do not keep the account: delete it in Jellyfin's dashboard. The command `create` prints its name and ID before
step 2. From then on, the account has its limits and its end time, and is removed like every other guest.

passerby never gives a guest the permissions for administration, for deleting media or for controlling other people's
devices. Jellyfin does not apply such limits everywhere, [see below](#what-jellyfin-leaves-open): guests can start library
scans and send commands to sessions of API keys, and with Jellyfin 10.11 to all sessions. They can also change what is their
own, such as favourites, played marks and playlists.

After about 10 wrong passwords in a row, Jellyfin disables the account and refuses all its sign-ins. Someone who knows a
guest's name could do that on purpose, so guests are hidden from the sign-in screen. `passerby unlock` enables the account again
and sets Jellyfin's count of wrong passwords back to 0, as otherwise the next wrong one would lock it at once. Devices that
were signed in before the lockout then work again without the password.

**Locked, or disabled on purpose?** Jellyfin stores only that an account is disabled, not why. passerby looks at the count:
Jellyfin does not count while an account is disabled, so it reaches the limit only by a lockout. One case looks the same: an
administrator enables a locked guest in the dashboard, which keeps the count, and disables them again before they have signed
in. So `unlock` asks first. It never enables a guest that does not look locked without a separate yes, or `--by-hand` in a
script, and never one whose time is over. Extending such a guest lets them in again, also if an administrator had disabled
them.

**Jellyfin 10.11 counts, but never locks.** Passwords can be tried there without end, so keep the long random one. A guest
who is shown as `locked` there was disabled by an administrator.

### Signing out all devices

`passerby sign-out` ends all sign-ins of a guest and keeps the account, the password, the permissions and the end time. It
disables the account, which makes Jellyfin revoke the sign-ins of exactly this account, checks the account again and enables it.
It does not remove devices in Jellyfin, because that would also sign out other people who use the same device. A film that is
already being sent as one file can go on, [as at the end of the time](#what-jellyfin-leaves-open).

**Sign-ins at the same moment.** Jellyfin revokes the sign-ins just before it stores that the account is disabled. Someone who
signs in at that moment can get a sign-in that works again once the account is enabled. So passerby waits a second and has
Jellyfin revoke once more. For that it must enable the account for an instant, and meanwhile sets its access schedule to no
time at all, so that nobody gets in. In tests with Jellyfin 12.4 and up to 12 clients that signed in without a pause, 640 of 800
sign-ins survived without this second step, and none of 800 with it. A gap remains: a sign-in that Jellyfin takes more than
about a second to finish, on a very slow server, could still survive. If in doubt, sign the guest out again.

It refuses a guest who is disabled already, so it does not enable someone whom an administrator disabled before. If an
administrator disables the guest during the few seconds that it takes, passerby cannot tell that from its own change and may
enable them again. Look at the guest afterwards if two people may be at work.

Once it has begun, the first Ctrl+C does not stop it, but a second one does. If it is stopped, killed or loses the connection
then, **the guest usually stays without access**. The list shows them as `disabled`. Run `passerby unlock`, and then
`passerby sign-out` again, because devices may still be signed in. If that happened in the instant with the closed access
schedule, `unlock` (or `extend`, once the time is over) removes that schedule. One that you had set yourself is then gone, so
set it again in the dashboard.

**After the end of the time** with the action "disable", the same can happen to a sign-in at just that moment: it has no access
while the account is disabled, and works again if you extend the guest. It belongs to someone who knew the password, which
works again then too. To be sure, run `passerby sign-out` after extending. Deleting an account ends such sign-ins for good.

## The expiry marker

The end time is not in a file of passerby but in the account itself, on the server. So every copy of passerby sees the same,
and nothing is lost with your computer. Jellyfin has no field for it, so passerby adds an entry to the account's blocked
tags, a part of Jellyfin's parental controls:

```text
passerby.v1.exp=1893855840.act=delete.by=0123456789abcdef0123456789abcdef
```

`exp` is the end in seconds since 1970, `act` is what happens then, and `by` is the ID of the administrator who made the
guest, or empty with an API key. None of your media has such a tag, so nothing is hidden because of it.

**Guests cannot change it.** Blocked tags belong to the account's policy, which only administrators can write. That is also
so for a guest who may change their own settings: Jellyfin ignores a policy that they send along. The tests try this with a
real server.

**Administrators can.** Who removes the entry in Jellyfin's dashboard makes the account permanent, and passerby then leaves
it alone. If the entry is damaged but still recognisable, or there are two of them, passerby does not guess: it never removes
that account, and shows it as `DAMAGED` so that you can look. The same goes for a guest whom someone made an administrator: it
is shown as `ADMINISTRATOR` and never removed.

## The end of a guest's time

`passerby serve` looks at least every 15 seconds. For each guest whose time is over, it

1. sends a short message to their devices and stops playback, if the devices listen to that,
2. disables the account, which makes Jellyfin reject all its sign-ins,
3. deletes the account, unless you chose to keep it disabled.

All guests that are due are disabled before the first one is deleted, so that a slow server does not give anyone extra time.
Right before each change, passerby reads the account again. It goes on only if the marker is valid, the time is over and the
account is not an administrator. If someone has extended the time in between, the guest stays.

**If the service is down, nobody is removed.** Jellyfin does not know about the end time. When the service is back, its
first look removes everyone who is due. To notice it, save its [health address](commands.md#passerby-server-set-health):
passerby then refuses to create guests while the service is not healthy, and the terminal interface shows its state. This
shows that a service runs there and that its last look went well, but not which server it looks after. The service can also
report trouble to [Discord or Slack](../examples/README.md#notices), but it cannot report that it is not running.

**The clock.** `serve`, `reap`, `create` and `extend` compare their clock with the time in the server's answers. From 1 minute of difference
they warn. From 5 minutes they change nobody until the clocks agree, as a wrong clock could remove guests too early or give them
the wrong end. If the answers have no time, because a proxy removes it, they warn and go on.

## What Jellyfin leaves open

Some things work in Jellyfin 12.4 for every user, whatever their permissions, or even without a sign-in. The
[guard](guard.md) can close most of them. It protects only connections that go through it.

| What is possible | For whom | With the guard |
| --- | --- | --- |
| Play a film, sound or subtitle whose address is known | everyone, without a sign-in | closed, but for people behind the same internet address as someone who is watching that title ([more](guard.md#players-that-send-no-token)) |
| Watch a film to its end that was already being sent as one file when the time was over | guests | closed |
| Reach the converted film of someone else with the random ID of their playback | everyone, without a sign-in | closed, but for playback that did not start through the guard ([more](guard.md#play-sessions)) |
| Restart Jellyfin | everyone on the local network, or everyone if Jellyfin takes a proxy's visitors for local ones | closed |
| Use the setup wizard, and with it become the administrator | everyone, until it is finished | closed |
| See posters and other images whose address is known | everyone, without a sign-in | open |
| Fetch the original file of what they may watch, without the permission to download | users | closed for guests without that permission |
| Read the names and permissions of all accounts | users | closed for guests |
| Read the server's settings | users | closed for guests, but for the settings of the conversion of media |
| Report changed files, which starts a library scan | users | closed for guests |
| Make a public playlist, which stays when the account is gone | users | closed for guests |
| Read folder names of the server, in the system information and in the details of a film | users | open |
| Read the title and details of an item in a hidden library, if its ID is known. It cannot be played. | users | open |
| See sessions that belong to API keys, with their network address, and send them commands | users | open |
| Store display settings | users | open |
| Control other people's sessions (Jellyfin 10.11 only) | users | open |

The tests [guest_test.go](../test/integration/guest_test.go) and
[zz_restart_test.go](../test/integration/zz_restart_test.go) keep watch over this list with a real server.
`TestGuestCanStill` fails when Jellyfin closes one of the gaps.

Programs next to Jellyfin have accounts of their own, which passerby does not know. See
[Known limits](../README.md#known-limits).

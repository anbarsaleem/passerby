# The guard

Jellyfin sends films, music and subtitles to anyone who knows the address, even without a sign-in. An address that a guest has
saved goes on working after their account is gone. The guard is an optional reverse proxy that closes this gap. It is part of
`passerby serve` and off by default:

```sh
passerby serve --guard-listen 127.0.0.1:8097 --guard-trusted-proxies 192.0.2.10
```

| Flag | Variable | Meaning |
| --- | --- | --- |
| `--guard-listen` | `PASSERBY_GUARD_LISTEN` | Address the guard listens on. Without it, the guard is off. |
| `--guard-trusted-proxies` | `PASSERBY_GUARD_TRUSTED_PROXIES` | Addresses or networks, separated by commas, of the proxies in front of it. [Needed with every proxy](#name-your-proxy). |
| `--guard-grants` | `PASSERBY_GUARD_GRANTS` | Who may play without a token what a sign-in at the same address has started: `public` (default), `all` or `off`. See [Players that send no token](#players-that-send-no-token). |

Requests go from your reverse proxy to the guard, and from there to the server that `serve` uses. The guard speaks plain HTTP/1.1:
leave TLS and HTTP/2 to the proxy in front, and do not open the guard's port to the internet.

## What it closes

For everyone:

- Video, audio, HLS, subtitles, attachments, trickplay images and live streams need a valid sign-in of a user who may see that
  item. The guard asks Jellyfin with the caller's own token, so library limits and parental controls hold here too. Other addresses
  below `/Videos`, `/Audio` and `/LiveTv` need a sign-in as well.
- Live streams and recordings in progress need the right to watch live TV.
- Films, live streams and WebSockets that are already running end when their sign-in does: within about 5 seconds after someone signs
  out or is removed or disabled, and at the exact time when a temporary user's time is up. A paused player is cut off too. Other
  sign-ins are not touched, and an extension that is made up to 2 seconds before the end keeps the film running.
  When the time is up, a WebSocket stays open for 5 more seconds, which is normally enough for the message and the stop command to
  reach the player. A player that misses them, or does not listen to them, goes on with the part of the film it has already loaded.
- `POST /System/Restart` and `/System/Shutdown` need an admin. Jellyfin restarts for anyone on the local network, and behind a
  proxy everyone can seem to be there.
- Jellyfin's setup wizard needs an admin, and so do the lists of the server's folders and libraries. Jellyfin opens them to everyone
  as long as the wizard is unfinished, for example if its settings are lost. Use the wizard without the guard then.
- Requests that two programs could read in different ways are refused with status 400: `//`, `..`, encoded slashes, two different
  tokens, and the like.

For temporary users only:

- None of the addresses above and below once their time is over, even if passerby could not remove or disable them. They get status
  401. A damaged marker has no end, but its user keeps the limits of a temporary user.
- No downloads (`/Items/{id}/File` and `/Items/{id}/Download`), unless you have given the user the permission to download. Then only
  of items that they may see. Jellyfin itself does not look at the permission for `/File`. A running download ends like a film.
- No library scans and no reports of changed files.
- No public playlists.
- No reading of other users' accounts and of the server's settings. `/System/Configuration/encoding` stays open, because the web
  client needs it to show some subtitles, and so does `/System/Info`, which the web client's settings page needs.

If the guard cannot ask Jellyfin, it refuses these requests with status 502 or 503. What is already running goes on for up to about
a minute without an answer, so that a busy server does not stop everybody's film. A restart of Jellyfin ends its own answers anyway.
The end of a temporary user's time needs no answer and counts even then.

The guard also answers 503 instead of asking when too many questions to Jellyfin are open. Sign-ins that were valid in the last 10
minutes have 64 places, 16 for each user. Everything else, such as made-up tokens, shares 32, and 8 for one client address (one /64
network with IPv6). So a flood of made-up tokens does not stop people who are watching, but it can keep new sign-ins waiting.
The questions about running answers have 16 places of their own, 4 for each user, and a free one goes to the user with the fewest.

## What it does not close

- **Images.** Players load posters and backdrops without a token, so these stay open to anyone who knows the address.
- **The way past the guard.** Whoever reaches Jellyfin's own port is not stopped. Let only the guard and your own network reach it.
- **Recording.** Whatever a guest can play, they can also record.
- **People behind the same address.** While someone's title is started, others behind the same public address can fetch it without a
  sign-in. [More below](#players-that-send-no-token).
- **The first seconds.** The guard remembers a permission for 5 seconds, so a player can go on for that long after a user is
  removed early. The end of a temporary user's time counts at once.
- **A library that is taken away during a film.** The guard ends running answers when the sign-in ends, not when the user loses a
  library. A film that is sent as one file is then sent to its end. HLS stops at the next part.
- **What a player has loaded already.** It can still play that after it is cut off, often a minute or more.
- **Plugins.** Media that a plugin serves at an address of its own is not known to the guard.
- **Playback that the guard has not seen start.** See [Play sessions](#play-sessions).

## Players that send no token

Some players sign in, but then fetch the film itself without their token. Jellyfin's web client does this for fonts inside a video,
and Jellyfin's own playlists for live TV name their parts without one. The guard therefore remembers for a while who has started what:
when a signed-in user starts a title, their address may fetch **this title** without a token. This is called a grant.

- It is no permission of its own. Each use checks the sign-in that made it, as if its token had been sent. It ends when that user signs
  out, expires, is removed or loses the library, with the same delay of a few seconds.
- It covers the film, the other versions that Jellyfin named for it, their subtitles and fonts, and for live TV only the live stream
  that was opened and its parts. It never covers downloads, other episodes, or addresses for which Jellyfin itself wants a token.
- It covers only the play sessions that Jellyfin named to that user, or that their player sent along with the token.
- It ends after 2 hours without use, which leaves time for a long pause, and 12 hours after the token was last sent.
- A request with a wrong token gets no help from a grant.
- One user can have 64 grants. More push out only the user's own oldest ones. There are at most 4096 in all.
- They are kept in memory only, so restarting passerby ends them. Players that send no token must then start the title again.

**What a stranger behind the same address can do.** A home, a dormitory or a mobile network can share one public address. Someone
there who knows the ID of a title that you are watching can fetch that title too, without an account, until the grant ends. IDs are long
and random-looking, but the same for all users of a server, so a former guest may have noted them. They reach nothing else and cannot
see what you watch. If this is too much, set `--guard-grants off`.

**The address must be certain**, or one guest's film would be open to everyone. With `public`, the default, there are grants only
if a trusted proxy names the client and it is a public address. There are none if the request hints at a further proxy that is not
in your list. When a client gets no grant, the log says why, once for each reason. Its player must then send the token each time.

With `all`, private addresses and clients that connect without a proxy get grants as well. Use it if people at home play live TV through
the guard. But first look at the devices in Jellyfin's Dashboard: if a device outside your network appears with a private address,
such as that of a container network or your router, then everyone does, and `all` would open each started title to the internet.

The guard cannot notice a proxy that leaves no trace, for example a content delivery network in front of yours that is not in
`--guard-trusted-proxies` and whose address your proxy passes on as the client's. Its visitors would share grants. List all proxies,
and check that a device outside your network appears with its own address.

With IPv6, a grant is for the exact address and not for its /64 network. A device uses the same address for signing in and for playing,
while a /64 can hold a whole household, dormitory or data center. The price: many devices change their address about once a day, and a
player that sends no token must then start the title again. The same happens when a phone moves from Wi-Fi to the mobile network.

## Play sessions

While Jellyfin converts a film, it knows the conversion by its play session ID, and sends it to every request with this ID, whatever
film the request names. So the guard remembers for 12 hours whose a play session is:

- An ID that Jellyfin made up belongs to the user who got it. Everyone else gets status 403, and 401 without a token. It does not
  matter who has used the ID before.
- Some players choose their own ID, and nobody can say whose it is. Then a user may only use it if they may see everything that
  others have started with it. Someone who guesses or knows such an ID can thereby stop its owner from using it, but not from
  playing: starting the film again with another ID helps.
- The parts of a converted live channel belong in the same way to the users to whom Jellyfin named them.

The guard does not know what was started past it, for example at home directly at Jellyfin's own port, or before passerby was
restarted. **A signed-in user who knows the ID of such a playback can reach that film**, also one that they may not see. Without a
token this does not work. IDs made by Jellyfin are random, and only admins see those of others. To close this, let all players use
the guard. The same is true for IDs beyond the limits: 128 for each user, where a new one replaces the user's own oldest one, and
16384 in all.

What else can make Jellyfin send something other than the named item is checked, too: `mediaSourceId` and `itemId` like the item
itself, `liveStreamId` with the right to watch live TV, and `params` is refused. `deviceId` and `tag` choose no other film. A
signed-in user who knows someone's device or session ID may be able to stop that conversion, but gets nothing from it.

## What stops working

- With `--guard-grants off`, and for clients without a certain address: players that send no token with media requests, live TV over
  HLS, and fonts inside a video. Styled subtitles then appear in another font or not at all. Burning them in still works.
- Players that sign in from one address and play from another without a token, such as a TV that gets only a link from a phone in the
  mobile network.
- Players that send no token and use old audio HLS addresses (`/Audio/{id}/hls/...`), which name no title.
- Links to a recording in progress (`/LiveTv/LiveRecordings/...`) without a token.
- Cinema mode intros from a library that the user may not see.
- The `params` query parameter, a very old way to describe a stream.

## Try this before you rely on it

The guard was tested with a real Jellyfin 12.4: films as a file and over HLS, fonts, a live channel from an M3U file, and cutting. It
was **not** tested with real players, a real TV tuner, or recordings. So try your own setup, from outside your network:

1. Play a film with every app that your guests use. Seek, pause for some minutes, and go on.
2. Play one that has to be converted: choose a low quality in the player.
3. Play one with styled subtitles (ASS, SSA), if you have any.
4. Watch a live channel for more than ten minutes, if you use live TV.
5. Create a temporary user for a few minutes, start a film and wait. It must stop at the end of the time, apart from what is loaded.
6. Look for "refused" and "must send their token" in passerby's log.
7. Do [the check with curl](#check-that-it-works) from a second network while the film plays at home. It must print 401.

## Tell Jellyfin about the guard

In Jellyfin, open Dashboard, then Networking, put the address **from which the guard connects** into "Known proxies", and restart
Jellyfin. It reads this list only when it starts, and with an empty list it ignores the address that the guard passes on. Then all
users seem to come from the guard: limits on remote access do not work, and Jellyfin's log and session list show the wrong address.

The guard passes on exactly one address, so Jellyfin does not need to know the proxies in front of the guard. The guard in turn
must know them, as the next section says.

If Jellyfin has a base URL such as `/jellyfin`, it must be part of the server's address in passerby, and the proxy must not remove it.

The address that passerby uses must lead to Jellyfin itself and not to your public name. Otherwise the guard would send requests
to itself. It notices this and answers with status 508.

## Name your proxy

**Always list the proxy in front of the guard in `--guard-trusted-proxies`.** The guard replaces the `X-Forwarded-*` headers of
everyone else. Without the flag, each request from the internet reaches Jellyfin with the private address of your proxy, so Jellyfin
takes everybody for a local user: users without remote access can sign in from outside, and features meant for the local network
are open to all. New sign-ins of all users then also share the 8 places of one address, and nobody gets a
[grant](#players-that-send-no-token).

Give the address **from which the proxy connects** to the guard, and use the narrowest list you can, as everyone on it can claim to
be any address. If the guard gets `X-Forwarded-For` from a private address that is not on the list, it logs a warning once, with
that address. Afterwards, check in Jellyfin's Dashboard that a device outside your network shows its public address.

## Behind nginx

With nginx on the same machine:

```sh
passerby serve --guard-listen 127.0.0.1:8097 --guard-trusted-proxies 127.0.0.1
```

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    server_name jellyfin.example.com;
    # ssl_certificate and ssl_certificate_key as before

    client_max_body_size 20M;

    location / {
        proxy_pass http://127.0.0.1:8097;   # no slash at the end, or nginx rewrites addresses
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-Host $host;
        proxy_buffering off;
    }
}
```

Do not cache media in nginx: a cached answer would not be checked.

## Behind Caddy

With Caddy on the same machine:

```sh
passerby serve --guard-listen 127.0.0.1:8097 --guard-trusted-proxies 127.0.0.1
```

```caddyfile
jellyfin.example.com {
    reverse_proxy 127.0.0.1:8097
}
```

## Behind Traefik

With Traefik in a container network, here 192.0.2.0/24:

```sh
passerby serve --guard-listen 0.0.0.0:8097 --guard-trusted-proxies 192.0.2.0/24
```

```yaml
http:
  routers:
    jellyfin:
      rule: Host(`jellyfin.example.com`)
      entryPoints: [websecure]
      tls: {}
      service: jellyfin
  services:
    jellyfin:
      loadBalancer:
        servers:
          - url: http://passerby:8097
```

## In a container

Listen on all addresses inside the container, and do not publish the port if the proxy is in the same container network:

```yaml
    environment:
      PASSERBY_GUARD_LISTEN: 0.0.0.0:8097
      PASSERBY_GUARD_TRUSTED_PROXIES: 192.0.2.0/24   # the network of the proxy's container
```

The 128 MB memory limit in `examples/compose.yaml` is enough: the guard passes films on without collecting them, and
the requests of temporary users that change a playlist, which it has to read first, are limited to 128 KB each, 4 at the same time
for one client address and 16 in all. Beyond that it answers with status 413 or 503. Answers that say what belongs to a title are
read up to 1 MB each with the same numbers. Longer ones pass through, but make no grant.

If passerby also [sets up the server](../examples/README.md#a-new-server), the guard opens its port only once Jellyfin's setup
wizard is finished. `examples/new-server/compose.guard.yaml` shows both together.

## Check that it works

Take the ID of a film from its address in the web client:

```sh
curl -s -o /dev/null -w '%{http_code}\n' 'https://jellyfin.example.com/Videos/ID_OF_THE_FILM/stream?static=true'
```

This must print 401, unless someone at your address has just played that film.

The health check says `"guard": true` when the guard is on. The log names the reason and the kind of address
of refused requests, at most once a minute each, but no tokens. Of a client that gets no grant it names only the network (a /24, or
a /48 with IPv6). Only the warning about a [proxy that is not listed](#name-your-proxy) has a full address, that of the proxy.

If the guard cannot open its port, `serve` ends with an error, so that the service manager shows it. When `serve` stops, requests in
progress have 5 seconds to finish. While `serve` is down, nothing passes through the guard: restart it automatically, as the
examples do.

## Going back

1. Point your reverse proxy at Jellyfin again and reload it.
2. Remove `--guard-listen` or `PASSERBY_GUARD_LISTEN` and restart passerby.
3. Replace the guard's address with your proxy's under "Known proxies" and restart Jellyfin.

The guard changes nothing in Jellyfin, so there is nothing else to undo.

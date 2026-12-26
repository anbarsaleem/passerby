# The guard

Jellyfin sends films, music and subtitles to anyone who knows the address, even without a sign-in. An address that a guest has
saved goes on working after their account is gone. The guard is an optional reverse proxy that closes this gap. It is part of
`jellyttl serve` and off by default:

```sh
jellyttl serve --guard-listen 127.0.0.1:8097 --guard-trusted-proxies 192.0.2.10
```

| Flag | Variable | Meaning |
| --- | --- | --- |
| `--guard-listen` | `JELLYTTL_GUARD_LISTEN` | Address the guard listens on. Without it, the guard is off. |
| `--guard-trusted-proxies` | `JELLYTTL_GUARD_TRUSTED_PROXIES` | Addresses or networks, separated by commas, of the proxies in front of it. [Needed with every proxy](#name-your-proxy). |

Requests go from your reverse proxy to the guard, and from there to the server that `serve` uses. The guard speaks plain HTTP/1.1:
leave TLS and HTTP/2 to the proxy in front, and do not open the guard's port to the internet.

## What it closes

For everyone:

- Video, audio, HLS, subtitles, attachments, trickplay images and live streams need a valid sign-in of a user who may see that
  item. The guard asks Jellyfin with the caller's own token, so library limits and parental controls hold here too. Other addresses
  below `/Videos`, `/Audio` and `/LiveTv` need a sign-in as well.
- Live streams and recordings in progress need the right to watch live TV.
- `POST /System/Restart` and `/System/Shutdown` need an admin. Jellyfin restarts for anyone on the local network, and behind a
  proxy everyone can seem to be there.
- Requests that two programs could read in different ways are refused with status 400: `//`, `..`, encoded slashes, two different
  tokens, and the like.

For temporary users only:

- None of the addresses above and below once their time is over, even if jellyttl could not remove or disable them. They get status
  401. A damaged marker has no end, but its user keeps the limits of a temporary user.
- No `/Items/{id}/File` and `/Items/{id}/Download`.
- No library scans and no reports of changed files.
- No public playlists.
- No reading of other users' accounts and of the server's settings. `/System/Configuration/encoding` stays open, because the web
  client needs it to show some subtitles, and so does `/System/Info`, which the web client's settings page needs.

If the guard cannot ask Jellyfin, it refuses these requests with status 502 or 503. It also answers 503 instead of asking when 64
questions to Jellyfin are open already, or 16 for one client address (one /64 network with IPv6).

## What it does not close

- **Images.** Players load posters and backdrops without a token, so these stay open to anyone who knows the address.
- **The way past the guard.** Whoever reaches Jellyfin's own port is not stopped. Let only the guard and your own network reach it.
- **Recording.** Whatever a guest can play, they can also record.
- **The first seconds.** The guard remembers a permission for 5 seconds, so a player can go on for that long after a user is
  removed early. The end of a temporary user's time counts at once.
- **Requests that are already running.** A film that is being sent as one file is sent to its end. HLS stops at the next part.
- **Plugins.** Media that a plugin serves at an address of its own is not known to the guard.
- **Play session IDs.** With the random ID of someone else's running playback, a signed-in user could reach that film.

## What stops working

- Players that send no token with media requests get status 401. Try the ones you use before you rely on the guard.
- **Live TV over HLS:** Jellyfin's own playlists for it (`live.m3u8`) name the parts without a token, so this does not play
  through the guard, for any user. If you need it, do not use the guard yet.
- **Fonts inside a video.** Jellyfin's web client asks for them without a token, so styled subtitles (ASS, SSA) appear in
  another font or, in the worst case, not at all. Burning subtitles in still works.
- Cinema mode intros from a library that the user may not see.
- The `params` query parameter, a very old way to describe a stream.

## Tell Jellyfin about the guard

In Jellyfin, open Dashboard, then Networking, put the address **from which the guard connects** into "Known proxies", and restart
Jellyfin. It reads this list only when it starts, and with an empty list it ignores the address that the guard passes on. Then all
users seem to come from the guard: limits on remote access do not work, and Jellyfin's log and session list show the wrong address.

The guard passes on exactly one address, so Jellyfin does not need to know the proxies in front of the guard. The guard in turn
must know them, as the next section says.

If Jellyfin has a base URL such as `/jellyfin`, it must be part of the server's address in jellyttl, and the proxy must not remove it.

The address that jellyttl uses must lead to Jellyfin itself and not to your public name. Otherwise the guard would send requests
to itself. It notices this and answers with status 508.

## Name your proxy

**Always list the proxy in front of the guard in `--guard-trusted-proxies`.** The guard replaces the `X-Forwarded-*` headers of
everyone else. Without the flag, each request from the internet reaches Jellyfin with the private address of your proxy, so Jellyfin
takes everybody for a local user: users without remote access can sign in from outside, and features meant for the local network
are open to all. The per-address limit above then also counts all users as one.

Give the address **from which the proxy connects** to the guard, and use the narrowest list you can, as everyone on it can claim to
be any address. If the guard gets `X-Forwarded-For` from a private address that is not on the list, it logs a warning once, with
that address. Afterwards, check in Jellyfin's Dashboard that a device outside your network shows its public address.

## Behind nginx

With nginx on the same machine:

```sh
jellyttl serve --guard-listen 127.0.0.1:8097 --guard-trusted-proxies 127.0.0.1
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
jellyttl serve --guard-listen 127.0.0.1:8097 --guard-trusted-proxies 127.0.0.1
```

```caddyfile
jellyfin.example.com {
    reverse_proxy 127.0.0.1:8097
}
```

## Behind Traefik

With Traefik in a container network, here 192.0.2.0/24:

```sh
jellyttl serve --guard-listen 0.0.0.0:8097 --guard-trusted-proxies 192.0.2.0/24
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
          - url: http://jellyttl:8097
```

## In a container

Listen on all addresses inside the container, and do not publish the port if the proxy is in the same container network:

```yaml
    environment:
      JELLYTTL_GUARD_LISTEN: 0.0.0.0:8097
      JELLYTTL_GUARD_TRUSTED_PROXIES: 192.0.2.0/24   # the network of the proxy's container
```

The 128 MB memory limit in `examples/compose.yaml` is enough: the guard passes films on without collecting them, and
the requests of temporary users that change a playlist, which it has to read first, are limited to 128 KB each, 4 at the same time
for one client address and 16 in all. Beyond that it answers with status 413 or 503.

## Check that it works

Take the ID of a film from its address in the web client:

```sh
curl -s -o /dev/null -w '%{http_code}\n' 'https://jellyfin.example.com/Videos/ID_OF_THE_FILM/stream?static=true'
```

This must print 401. The health check says `"guard": true` when the guard is on. The log names the reason and the kind of address
of refused requests, at most once a minute each, but no tokens and no full addresses.

If the guard cannot open its port, `serve` ends with an error, so that the service manager shows it. When `serve` stops, requests in
progress have 5 seconds to finish. While `serve` is down, nothing passes through the guard: restart it automatically, as the
examples do.

## Going back

1. Point your reverse proxy at Jellyfin again and reload it.
2. Remove `--guard-listen` or `JELLYTTL_GUARD_LISTEN` and restart jellyttl.
3. Replace the guard's address with your proxy's under "Known proxies" and restart Jellyfin.

The guard changes nothing in Jellyfin, so there is nothing else to undo.

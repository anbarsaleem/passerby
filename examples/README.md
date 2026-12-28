# Running passerby unattended

Temporary users are only removed while something looks for them. Choose one way:

| Way | Files | Removes a user |
| --- | --- | --- |
| Together with a [new server](#a-new-server) | `new-server/compose.yaml` | within seconds |
| Container | `compose.yaml` | within seconds |
| systemd service | `passerby.service` | within seconds |
| systemd timer | `passerby-reap.service`, `passerby-reap.timer` | within about a minute |
| cron | the line below | within about a minute |

All but the first need an API key: in Jellyfin, open Dashboard, then API Keys. The key has full admin rights, so keep it in a file
that only the service can read. passerby refuses a key file that other users can read.

Pin the server, so that the key is never sent to another one that answers at the same address. Look up its ID:

```sh
curl -s https://jellyfin.example.com/System/Info/Public   # the value of "Id"
```

Put the address and the ID into `PASSERBY_URL` and `PASSERBY_SERVER_ID` in the file you use, before the first start. With the
placeholder left in place, nothing is removed and the log says that the ID is wrong.

The clocks of this machine and the server must agree. From 5 minutes of difference no user is changed. If the
server's answers carry no Date header, as behind a proxy that removes it, the clocks cannot be compared: passerby warns but goes on
removing users, because otherwise guests would keep their access for good.

## A new server

[new-server/compose.yaml](new-server/compose.yaml) starts an empty Jellyfin and passerby together, and nothing has to be clicked
or copied in between. It needs passerby 1.1.0 or newer. You choose the administrator's password beforehand, and passerby does the
rest:

1. It waits until Jellyfin answers.
2. It finishes Jellyfin's setup wizard. That creates the administrator, `admin` unless you change `PASSERBY_SETUP_USER`.
3. It signs in once, makes an API key called `passerby`, saves it with the server's ID in the volume `passerby-config`, and signs
   out. From then on it uses only this key.
4. It starts looking for users whose time is over.

In the folder `new-server`, make a random password in a file that only the container's user 65532 can read, and start:

```sh
sudo install -d -m 0711 secrets
sudo install -o 65532 -g 65532 -m 0400 /dev/null secrets/jellyfin-admin-password
openssl rand -hex 24 | sudo tee secrets/jellyfin-admin-password >/dev/null
docker compose up -d
docker compose logs passerby                   # ends with "connected to the server"
```

Then sign in to Jellyfin at port 8096 with the password that `sudo cat secrets/jellyfin-admin-password` shows, and add your media
libraries. Guests can be made right away, as passerby in the container knows the server already:

```sh
docker compose exec passerby /passerby create sam --ttl 3d
docker compose exec passerby /passerby list
```

The card for the guest shows the address inside the container network, `http://jellyfin:8096`. Send your guest the address that
they can reach instead.

**Until the setup is finished, anyone who reaches the server can make themselves its administrator.** That takes a few seconds if
all goes well. If something is wrong, such as the password file's mode, it lasts until you have corrected it. So do not open the
server to the internet before the log says "connected to the server". With the guard below, nobody gets through to it in that time.

### With a tool for infrastructure as code

Ansible, Terraform and the like only have to write the password file, with the owner and mode as above, and start the two
containers. The settings do not change between the first start and later ones:

- With the saved key, passerby skips the setup. The password file must still be there, because Docker mounts it, but it is not read.
- If only the volume `passerby-config` is lost, passerby signs in with the password and makes a new key. The old key stays valid
  until you delete it in the dashboard. That does not work if you have changed the password in Jellyfin only.
- On a server that someone has already set up, passerby changes nobody's password. It only makes its key, if the name and password
  are right. If they are not, it says so and does not try them again before the file changes or passerby restarts.
- If you delete passerby's key in the dashboard, it does not make another by itself. To allow that, run
  `docker compose exec passerby /passerby server remove jellyfin`.
- If you replace Jellyfin by an empty server on purpose, do the same right away. Until then, passerby refuses the new one, as its ID
  differs, and its setup wizard is open.

Where the server's ID is known already, `PASSERBY_SERVER_ID` makes passerby check it before the password is sent.

### With the guard

[new-server/compose.guard.yaml](new-server/compose.guard.yaml) adds the [guard](../docs/guard.md) and closes Jellyfin's own port, so
that nobody gets around it. The guard opens only after the setup is finished:

```sh
docker compose -f compose.yaml -f compose.guard.yaml up -d
```

Your reverse proxy then forwards to `127.0.0.1:8096`. Two steps are left to you: name the proxy in `compose.guard.yaml`, and
[tell Jellyfin about the guard](../docs/guard.md#tell-jellyfin-about-the-guard), whose address there is `172.30.97.10`.

## Container

This is for a server that you already have. The container runs as user 65532, not as root, so that user must own the key file. In the folder with `compose.yaml`:

```sh
docker build -t passerby:local PATH_TO_THE_REPOSITORY
sudo install -d -m 0711 secrets
sudo install -o 65532 -g 65532 -m 0400 /dev/null secrets/jellyfin-api-key
sudo tee secrets/jellyfin-api-key >/dev/null   # paste the key, press Enter, then Ctrl+D
"${EDITOR:-vi}" compose.yaml                   # set PASSERBY_URL and PASSERBY_SERVER_ID
docker compose up -d
docker compose logs
```

- "permission denied" or "belongs to another user" in the log means that the owner or mode is wrong: run
  `sudo chown 65532:65532` and `sudo chmod 0400` on the file.
- With rootless Docker or user namespaces, the owner must be the host's ID for the container's user 65532. Rootless Podman can
  set it with `podman unshare chown 65532:65532 secrets/jellyfin-api-key`.
- Where the platform mounts secrets read-only and owned by root, as Docker Swarm does, nothing needs to change.

After replacing the key in the file, there is no need to restart. Write into the existing file, as above: a container does not
see a new file that was moved into its place.

## systemd

```sh
sudo install -m 0755 passerby /usr/local/bin/
sudo install -d -m 0700 /etc/passerby
sudo install -m 0600 /dev/null /etc/passerby/jellyfin-api-key
sudo tee /etc/passerby/jellyfin-api-key >/dev/null   # paste the key, press Enter, then Ctrl+D
```

Then, for the service:

```sh
sudo cp passerby.service /etc/systemd/system/
sudoedit /etc/systemd/system/passerby.service        # set PASSERBY_URL and PASSERBY_SERVER_ID
sudo systemctl daemon-reload
sudo systemctl enable --now passerby.service
journalctl -u passerby
```

Or for the timer:

```sh
sudo cp passerby-reap.service passerby-reap.timer /etc/systemd/system/
sudoedit /etc/systemd/system/passerby-reap.service   # set PASSERBY_URL and PASSERBY_SERVER_ID
sudo systemctl daemon-reload
sudo systemctl enable --now passerby-reap.timer
journalctl -u passerby-reap
```

systemd copies the key when the service starts, so restart `passerby.service` after replacing it. The timer needs nothing.

## cron

Save the server first, as the user whose crontab it is. This also pins the server's ID, which it shows: compare it with the one
you looked up.

```sh
passerby server add home --url https://jellyfin.example.com --api-key-file PATH_TO_THE_KEY
```

This line looks every minute:

```cron
* * * * * /usr/local/bin/passerby reap >/dev/null
```

Errors go to standard error, which cron can mail. If a user could not be removed, the next run tries again.

## Notices

`passerby serve` can post to a Discord or Slack webhook when users are not being removed, when the clocks disagree or cannot be
compared, or when health checks cannot be answered. Put the webhook's address in a file, with the same owner and mode as the key,
and name the file in `PASSERBY_WEBHOOK_URL_FILE` or `--webhook-url-file`.

A lasting problem is reported again after a day, and one that has been gone for 5 minutes is reported as over. A problem that
keeps coming and going causes at most three messages per hour, because it must then be gone for an hour before it counts as over.

## The guard

Jellyfin plays media for anyone who knows the address, even without a sign-in. `passerby serve` can close this gap as a proxy in
front of Jellyfin: see [docs/guard.md](../docs/guard.md).

# Running jellyttl unattended

Temporary users are only removed while something looks for them. Choose one way:

| Way | Files | Removes a user |
| --- | --- | --- |
| Container | `compose.yaml` | within seconds |
| systemd service | `jellyttl.service` | within seconds |
| systemd timer | `jellyttl-reap.service`, `jellyttl-reap.timer` | within about a minute |
| cron | the line below | at the next run |

All of them need an API key: in Jellyfin, open Dashboard, then API Keys. The key has full admin rights, so keep it in a file
that only the service can read. jellyttl refuses a key file that other users can read.

The clocks of this machine and the server must agree. From 5 minutes of difference no user is changed.

## Container

The container runs as user 65532, not as root, so that user must own the key file. In the folder with `compose.yaml`:

```sh
docker build -t jellyttl:local PATH_TO_THE_REPOSITORY
sudo install -d -m 0711 secrets
sudo install -o 65532 -g 65532 -m 0400 /dev/null secrets/jellyfin-api-key
sudo tee secrets/jellyfin-api-key >/dev/null   # paste the key, press Enter, then Ctrl+D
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
sudo install -m 0755 jellyttl /usr/local/bin/
sudo install -d -m 0700 /etc/jellyttl
sudo install -m 0600 /dev/null /etc/jellyttl/jellyfin-api-key
sudo tee /etc/jellyttl/jellyfin-api-key >/dev/null   # paste the key, press Enter, then Ctrl+D
sudo cp jellyttl.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now jellyttl
journalctl -u jellyttl
```

Set the address of your server in the unit file first. systemd copies the key when the service starts, so restart the service
after replacing it. For the timer, copy the two `jellyttl-reap` files instead and enable `jellyttl-reap.timer`.

## cron

For a user who has saved the server with `jellyttl server add`:

```cron
* * * * * /usr/local/bin/jellyttl reap >/dev/null
```

Errors go to standard error, which cron can mail. If a user could not be removed, the next run tries again.

## Notices

`jellyttl serve` can post to a Discord or Slack webhook when users are not being removed. Put the webhook's address in a file, with
the same owner and mode as the key, and name the file in `JELLYTTL_WEBHOOK_URL_FILE` or `--webhook-url-file`. There is at most one
message per problem per hour, so the news that a problem is over can take up to an hour. The log has it at once.

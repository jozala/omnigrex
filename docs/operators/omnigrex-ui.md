# The Omnigrex UI

[Operator guide](README.md) · [Installation](installation.md) · [GitHub collaboration](github-collaboration.md)

The UI is where people create Work Items, answer agents, and follow the work.
It is part of the orchestrator and needs no image of its own, but it is off until you turn it on.
Omnigrex has no accounts and no passwords: a proxy in front of it signs people in, or one person uses it without a proxy.

## Choose how people work

| How people work | The UI | `OMNIGREX_GITHUB_COLLABORATION` |
| --- | --- | --- |
| In the UI, and through GitHub Issues where they like | On | `on`, the default |
| Only in the UI; Omnigrex touches no Issue and no label | On | `off` |
| Only through GitHub Issues, labels, and comments | Off, the default | `on`, the default |
| Nobody can start or answer anything | Off | `off` |

Take the first way unless you have a reason not to: a Work Item needs no Issue in it, and people who prefer Issues lose nothing.
[GitHub collaboration](github-collaboration.md) says what happens when you change that setting later.

## Turn it on behind a proxy

The proxy asks people to sign in, and then tells Omnigrex who they are in three headers, `Remote-User`, `Remote-Name`, and `Remote-Email`.
The names can be [changed](../reference/deployment-configuration.md#the-ui-listener) for another proxy.
**Omnigrex believes these headers, so whoever reaches the UI around the proxy can claim to be anybody.**

Everyone who gets through may do everything that the UI offers, in every repository, whatever their role on GitHub is.
That includes starting agents, whose work costs money, and by default [no limit of steps](../reference/agent-step-budgets.md) stops an agent that goes on for long.
So let in only the people who may do that.

### An example with Caddy and Authelia

[Caddy](https://caddyserver.com/docs/) gets the certificates and forwards the requests, and [Authelia](https://www.authelia.com/) signs people in.
The example runs beside Omnigrex on the same host, for the names `omnigrex.example.com` and `auth.example.com`.
Both names have to lead to the host, and its ports 80 and 443 have to be open.

This proxy takes the place of the one that you set up for the [webhook](installation.md#https-ingress), and serves the webhook at the same address, so the setting of the Developer App stays as it is.
If your first proxy serves other sites, too, keep it instead, and extend it as [Another proxy](#another-proxy) says.

1. Turn the UI on in the `.env` of Omnigrex:

   ```dotenv
   OMNIGREX_UI_ADDR=omnigrex-ui:8082
   OMNIGREX_UI_URL=https://omnigrex.example.com
   OMNIGREX_HTTP_PORT=127.0.0.1:8080
   ```

   You may have the last line already: it keeps the webhook port off the public interfaces, because Caddy serves the webhook, too.
   Recreate the orchestrator:

   ```sh
   docker compose up -d --force-recreate orchestrator
   ```

2. Make a directory for the proxy, outside the one of Omnigrex, with this `compose.yaml`:

   ```yaml
   name: omnigrex-proxy
   services:
     caddy:
       image: caddy:2.11.9
       restart: unless-stopped
       ports: ["80:80", "443:443"]
       networks: [sign-in, omnigrex-ui]
       volumes:
         - ./Caddyfile:/etc/caddy/Caddyfile:ro
         - caddy-data:/data
     authelia:
       image: authelia/authelia:4.39.28
       restart: unless-stopped
       networks: [sign-in]
       environment:
         AUTHELIA_IDENTITY_VALIDATION_RESET_PASSWORD_JWT_SECRET_FILE: /config/secrets/reset-password
         AUTHELIA_SESSION_SECRET_FILE: /config/secrets/session
         AUTHELIA_STORAGE_ENCRYPTION_KEY_FILE: /config/secrets/storage
       volumes:
         - ./authelia:/config
   networks:
     sign-in:
     omnigrex-ui:
       external: true
   volumes:
     caddy-data:
   ```

   Only Caddy is on the network `omnigrex-ui`, and neither service publishes the port of the UI.

3. Write the `Caddyfile` beside it:

   ```caddyfile
   auth.example.com {
     reverse_proxy authelia:9091
   }

   omnigrex.example.com {
     handle /webhooks/github {
       reverse_proxy omnigrex-ui:8080
     }

     handle {
       route {
         request_header -Remote-User
         request_header -Remote-Name
         request_header -Remote-Email
         forward_auth authelia:9091 {
           uri /api/authz/forward-auth
           copy_headers Remote-User Remote-Name Remote-Email
         }
         reverse_proxy omnigrex-ui:8082
       }
     }
   }
   ```

   GitHub cannot sign in, so the path of the webhook has no sign-in; Omnigrex checks its signature.
   For everything else, Caddy first takes out the headers that the browser sent, and then sets those that Authelia returned.
   Keep that order and the `route` around it.

4. Write `authelia/configuration.yml`:

   ```yaml
   authentication_backend:
     file:
       path: /config/users.yml
   access_control:
     default_policy: deny
     rules:
       - domain: omnigrex.example.com
         subject: "group:omnigrex"
         policy: two_factor
   session:
     inactivity: 12h
     expiration: 12h
     remember_me: -1
     cookies:
       - domain: example.com
         authelia_url: https://auth.example.com
         default_redirection_url: https://omnigrex.example.com
   storage:
     local:
       path: /config/db.sqlite3
   notifier:
     filesystem:
       filename: /config/notification.txt
   ```

   Only members of the group `omnigrex` get in.
   They need their password and a code from an app on their phone, because everybody on the internet reaches the sign-in.
   `policy: one_factor` asks for the password alone, which is weaker; take it only if the proxy cannot be reached from the internet.
   `remember_me: -1` takes away "Remember me", which would keep a sign-in for a month.

5. Create the secrets, and the hash of a password:

   ```sh
   install -m 0700 -d authelia/secrets
   for name in reset-password session storage; do openssl rand -hex 32 > "authelia/secrets/$name"; done
   docker run --rm -it authelia/authelia:4.39.28 authelia crypto hash generate argon2
   ```

   Put the hash that the last command prints into `authelia/users.yml`, for each person:

   ```yaml
   users:
     ann:
       displayname: Ann Nowak
       email: ann@example.com
       password: "THE_HASH"
       groups: [omnigrex]
   ```

   Omnigrex shows `displayname` as the name of the person, also on GitHub when it mirrors what they did.
   Keep this directory out of version control.

6. Load the images of the new proxy while the first one still runs, in the directory of the new one:

   ```sh
   docker compose pull
   ```

7. Stop your first proxy, which holds the ports 80 and 443.
   For Caddy as a service of the host, that is:

   ```sh
   sudo systemctl disable --now caddy
   ```

   Until the next step is done, GitHub cannot deliver webhooks, and it does not repeat them by itself.
   [Redeliver](installation.md#7-connect-a-repository) those that failed.

8. Start the new one, after Omnigrex, whose network it joins:

   ```sh
   docker compose up -d
   ```

   If it does not come up, stop it and start the first one again, so that webhooks arrive while you look for the cause:

   ```sh
   docker compose down
   sudo systemctl enable --now caddy
   ```

9. Give each person their second factor:

   ```sh
   docker compose exec authelia authelia storage user totp generate ann --path /config/ann.png
   ```

   Ann scans the picture `authelia/ann.png` with an authenticator app.
   Then delete it, because whoever has it can make their codes:

   ```sh
   docker compose exec authelia rm /config/ann.png
   ```

Then [check it](#check-it).

### Add and remove people

Omnigrex has no list of people, so you manage them in the proxy alone.
These steps are for the example above, in the directory of the proxy.
Authelia makes `root` the owner of its directory, so you need `sudo` to change `users.yml`.

**To add a person**, create a hash for their password as in step 5, add their entry to `authelia/users.yml`, restart Authelia, and give them their second factor as in step 9:

```sh
docker compose restart authelia
```

**To remove a person**, delete their entry from `authelia/users.yml`, restart Authelia with the same command, and delete their second factor:

```sh
docker compose exec authelia authelia storage user totp delete ann
```

Do not forget the restart: until then, a removed person stays signed in and can even sign in again.
It signs everybody out, so the others sign in again.
A page that the removed person has open may go on naming the Work Items that change, until its connection breaks off; restart Caddy, too, to end it at once.

What the person did stays in Omnigrex under their name.
Omnigrex knows a person by the user name, here `ann`: you can change `displayname` and `email`, but with another user name they are somebody new for the inbox filter "Only Work Items involving me".

### What was tested

The three files above ran on Linux with Docker, Caddy 2.11.9, and Authelia 4.39.28, in front of the UI with scripted agents.
Only the certificates, which were Caddy's own, and the ports of the host differed, and a program that only answers stood in for the webhook.
In a browser and with `curl`, this worked: signing in, creating a Work Item, an open page that updates by itself over HTTP/2 for 100 seconds, and being led back to the sign-in after it ended.
The password alone led back to the sign-in, and the code from the second factor opened the UI.
Forged headers were replaced, a person outside the group got status 403, and the path of the webhook asked for no sign-in.

Not tested here, and taken from the documentation of the two products: public certificates, stopping a Caddy that is a service of the host, scanning the picture with a phone, and typing the password when the hash is made.

Use Caddy 2.11.2 or newer.
Earlier versions from 2.10.0 on let a browser's own `Remote-` headers through `copy_headers` ([CVE-2026-30851](https://github.com/caddyserver/caddy/security/advisories/GHSA-7r4p-vjf4-gxv4)); the three `request_header` lines guard against that as well.

### Another proxy

Any proxy works that does the following:

- It lets nobody through who did not sign in, except on the path `/webhooks/github` if it serves that, too.
- It replaces the three headers on every request, also when the browser sent them itself.
- It passes on the original `Host` header, because Omnigrex compares it with the origin of a write.
- It does not buffer `GET /api/events`, the [event stream](../reference/omnigrex-ui.md#the-event-stream) with which pages update by themselves.
- It lets that response go on for as long as it takes, and does not cut a connection that is silent for 15 seconds.
- It speaks HTTP/2 or HTTP/3 to the browser, because a browser opens only six connections over HTTP/1.1, and each visible window takes one.

nginx 1.30 passes the stream on with `http2 on` for its listener and `proxy_set_header Host $host` beside its `proxy_pass`; that was tested without a sign-in, over HTTPS and HTTP/2 with a stream of 100 seconds.
It does not buffer the stream because Omnigrex sends `X-Accel-Buffering: no`, so do not turn that off with `proxy_ignore_headers`, and keep `proxy_read_timeout`, 60 seconds by default, above 15 seconds.

A proxy in a container joins the network `omnigrex-ui` and forwards to `omnigrex-ui:8082`.
A proxy on the host needs the port on the loopback of the host, with the override [below](#one-person-without-a-proxy) but without the single-user name, and forwards to `127.0.0.1:8082`.
Do not do this with Docker Desktop either, where every container reaches that port and could claim to be anybody.

## One person without a proxy

If you run Omnigrex for yourself, give the UI your name instead of a proxy.
Omnigrex puts `OMNIGREX_UI_URL` into its links on GitHub, which then work only on your computer:

```dotenv
OMNIGREX_UI_ADDR=omnigrex-ui:8082
OMNIGREX_UI_URL=http://localhost:8082
OMNIGREX_UI_SINGLE_USER=Ann Nowak
```

Publish the port on the loopback of the host alone, with a Compose file of your own, such as `compose.ui.yaml`:

```yaml
services:
  orchestrator:
    ports: ["127.0.0.1:8082:8082"]
```

Append the file to `COMPOSE_FILE` in `.env`, recreate the orchestrator, and open `http://localhost:8082`.
Everyone who reaches that address is you.
From another computer, use a tunnel, such as `ssh -L 8082:127.0.0.1:8082 HOST`, and open the same address.

**Do not do this with Docker Desktop.**
There, every container reaches what the host publishes on its loopback, so an agent could act as you.
Use a proxy in a container instead.

[One person without a proxy](../reference/deployment-configuration.md#one-person-without-a-proxy) has the exact rules, also for a name of your own.

## What nobody may reach without the proxy

- **Port 8082.**
  Do not publish it on an interface that others reach, and do not set `OMNIGREX_UI_ADDR=:8082`, which agents of the Docker backend would reach.
- **The network `omnigrex-ui`.**
  Every container on it can claim to be anybody, so attach only the proxy.
- **Port 8081**, with which the agents call Omnigrex.
- **The networks `omnigrex-backend` and `omnigrex-agent`.**
  Never attach the proxy to them: the first holds the database, and the second the agents.

Only `POST /webhooks/github` on port 8080 has to be public.

## Check it

1. Run [doctor](health-and-diagnostics.md#repository-preflight).
2. Open the address, sign in, and look for "Signed in as" with your name at the top.
3. Make sure that nobody gets in without signing in, also with a forged header.
   The answer has to be 401, or 302 to the sign-in, and never 200:

   ```sh
   curl -s -o /dev/null -w '%{http_code}\n' https://omnigrex.example.com/api/me
   curl -s -o /dev/null -w '%{http_code}\n' -H 'Remote-User: somebody' https://omnigrex.example.com/api/me
   ```

4. From another computer, make sure that the host does not answer on port 8082.
5. [Redeliver a webhook](installation.md#7-connect-a-repository), which must return HTTP 202.
6. Give people the address and [their guide](../users/README.md).

When a page says that Omnigrex did not answer although it runs, the sign-in has probably ended, and loading the page again leads to it.
The example ends one after 12 hours.

## Usage and cost

The UI shows the tokens and the estimated cost of the work only when the Agent Image reports them.
With an Agent Image that does not report them, the figures stay empty, and everything else works.
The Pi image that Omnigrex selects now, Pi 1.10.0 built from commit `01d370b6`, does not report usage yet.
The Release notes say when a new Pi image does, which you get with the [update](upgrades.md) to that Release.
Only agents that start on that image report usage, because running ones keep theirs.

## What Omnigrex stores about people

Omnigrex stores the user, the name, and the email address of everyone who opened the UI, and what they did there under their name.
It writes none of them to its logs or telemetry.
With GitHub collaboration, their names appear on the Linked Issue beside what they did.
A Review that somebody gives in the UI appears on the pull request with their name, also without GitHub collaboration.

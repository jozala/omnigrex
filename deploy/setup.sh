#!/bin/sh
# Prepares this directory for `docker compose up`: writes .env, creates the
# secrets that nobody has to choose, and links to GitHub's forms for the two
# Apps. Run it again at any time: it keeps what there is, asks only for what is
# missing, and lists what is left to do.
# See docs/operators/installation.md for the procedure.
set -eu
umask 077
cd "$(dirname "$0")"

fail() {
  printf 'setup: %s\n' "$*" >&2
  exit 1
}

# ask sets answer to the reply to the question $1, or to $2 when it is empty.
ask() {
  printf '%s' "$1"
  IFS= read -r answer || fail 'no answer; run it in a terminal'
  answer=${answer:-$2}
}

# value prints the setting $1 of .env.
value() { sed -n "s/^$1=//p" .env; }

# put sets the setting $1 of .env to $2.
put() {
  NAME=$1 VALUE=$2 awk '
    index($0, ENVIRON["NAME"] "=") == 1 { print ENVIRON["NAME"] "=" ENVIRON["VALUE"]; found = 1; next }
    { print }
    END { if (!found) print ENVIRON["NAME"] "=" ENVIRON["VALUE"] }' .env > .env.new
  mv .env.new .env
}

# image prints the exact reference of the image $1 of this release.
image() {
  reference=$(sed -n "s/^ *\"$1\": \"\([^\"]*@sha256:[^\"]*\)\".*/\1/p" ../build.json)
  [ -n "$reference" ] || fail "../build.json names no $1 image"
  printf '%s' "$reference"
}

random() { od -An -N32 -tx1 /dev/urandom | tr -d ' \n'; }

configure() {
  [ -f ../build.json ] || fail '../build.json is missing; run this in the deploy directory of an unpacked release'
  ask 'Where do agents run, docker or microsandbox? [docker] ' docker
  backend=$answer
  case $backend in
    docker)
      # Docker Desktop gives the socket to group 0 inside its virtual machine.
      group=0
      if [ "$(uname)" = Linux ]; then
        group=$(stat -c %g /var/run/docker.sock) || fail 'Docker does not run: there is no /var/run/docker.sock'
      fi
      put OMNIGREX_DOCKER_GID "$group"
      product=orchestrator
      ;;
    microsandbox)
      [ "$(uname) $(uname -m)" = 'Linux x86_64' ] || fail 'Microsandbox needs Linux on amd64'
      group=$(stat -c %g /dev/kvm) || fail 'Microsandbox needs /dev/kvm'
      put OMNIGREX_MICROSANDBOX_KVM_GID "$group"
      product=orchestrator-microsandbox
      ;;
    *) fail 'answer docker or microsandbox' ;;
  esac

  ask 'How do agents reach their models, with an api-key or with a chatgpt subscription? [api-key] ' api-key
  case $answer in
    api-key) put OMNIGREX_OPENAI_AUTH_MODE api_key ;;
    chatgpt)
      put OMNIGREX_OPENAI_AUTH_MODE subscription
      put OMNIGREX_PROVIDER_CREDENTIALS_FILE ''
      ;;
    *) fail 'answer api-key or chatgpt' ;;
  esac

  # The containers read the secrets through this group. It must not be the group
  # that has authority over the host. Root has no group of its own to give.
  secret_group=$(value OMNIGREX_SECRET_GID)
  secret_group=${secret_group:-$(id -g)}
  [ "$secret_group" != 0 ] || secret_group=10001
  [ "$secret_group" != "$group" ] ||
    fail "your group $group controls the $backend backend; set OMNIGREX_SECRET_GID in .env to another group of yours"
  put OMNIGREX_SECRET_GID "$secret_group"

  put COMPOSE_FILE "compose.pi.yaml:compose.pi-$backend.yaml"
  put OMNIGREX_PI_IMAGE "$(image pi)"
  # The last setting, because a run without it starts over with the questions.
  put OMNIGREX_ORCHESTRATOR_IMAGE "$(image "$product")"
}

# locate asks once where Omnigrex and its Apps are.
locate() {
  [ -z "${host:-}" ] || return 0
  ask 'Public host name of Omnigrex, such as omnigrex.example.com: ' ''
  host=${answer#https://}
  host=${host%/}
  case $host in
    *[!A-Za-z0-9.-]* | .* | *.) fail 'that is not a host name' ;;
    *.*) ;;
    *) fail 'GitHub needs a public host name' ;;
  esac
  ask 'GitHub organization that owns the repositories, or Enter for your own account: ' ''
  case $answer in
    '') form=https://github.com/settings/apps/new ;;
    *[!A-Za-z0-9-]*) fail 'that is not the name of an organization' ;;
    *) form=https://github.com/organizations/$answer/settings/apps/new ;;
  esac
}

# app asks for the ID of the App $1, which $2 is set to. $3 are the parameters
# of the form for a new App, in which HOST is the public host name.
app() {
  [ -z "$(value "$2")" ] || return 0
  ask "$1 App ID, or Enter to create the App: " ''
  if [ -z "$answer" ]; then
    locate
    printf '\nCreate the %s App, with a name of your choice:\n\n' "$1"
    printf '%s?url=https://github.com/jozala/omnigrex&public=false&%s\n\n' "$form" "$3" | sed "s/HOST/$host/"
    if [ "$1" = Developer ]; then
      printf 'Paste the content of secrets/github-webhook-secret into its field Webhook secret.\n'
    fi
    ask "$1 App ID, or Enter to add it later: " ''
  fi
  case $answer in
    '') return 0 ;;
    *[!0-9]*) fail 'the App ID is a number, on the page of the App under About' ;;
  esac
  put "$2" "$answer"
}

[ -f .env ] || cp .env.pi.example .env
chmod 0600 .env
mkdir -p secrets
chmod 0700 secrets
[ -s secrets/database-password ] || printf '%s\n' "$(random)" > secrets/database-password
[ -s secrets/github-webhook-secret ] || printf '%s\n' "$(random)" > secrets/github-webhook-secret
[ -n "$(value OMNIGREX_ORCHESTRATOR_IMAGE)" ] || configure

app Developer OMNIGREX_GITHUB_DEVELOPER_APP_ID 'webhook_active=true&webhook_url=https://HOST/webhooks/github&metadata=read&checks=read&actions=read&statuses=read&administration=read&contents=write&issues=write&pull_requests=write&workflows=write&events[]=issues&events[]=issue_comment&events[]=pull_request&events[]=pull_request_review&events[]=push&events[]=repository'
app Reviewer OMNIGREX_GITHUB_REVIEWER_APP_ID 'webhook_active=false&metadata=read&contents=read&pull_requests=write'

for file in secrets/*; do
  chgrp "$(value OMNIGREX_SECRET_GID)" "$file"
  chmod 0640 "$file"
done

missing=
need() { missing="$missing  - $1
"; }
[ -n "$(value OMNIGREX_GITHUB_DEVELOPER_APP_ID)" ] || need 'the Developer App ID'
[ -s secrets/github-developer-private-key.pem ] || need 'secrets/github-developer-private-key.pem, a private key that you generate on the page of the Developer App'
[ -n "$(value OMNIGREX_GITHUB_REVIEWER_APP_ID)" ] || need 'the Reviewer App ID'
[ -s secrets/github-reviewer-private-key.pem ] || need 'secrets/github-reviewer-private-key.pem, a private key that you generate on the page of the Reviewer App'
if [ "$(value OMNIGREX_OPENAI_AUTH_MODE)" = api_key ] && [ ! -s secrets/provider-credentials.json ]; then
  need 'secrets/provider-credentials.json, with the API keys of your model providers'
fi

if [ -n "$missing" ]; then
  printf '\nStill missing:\n%s\nAdd them, and run this again.\n' "$missing"
  exit 0
fi
printf '\nEverything is in place. Start Omnigrex in this directory:\n\n'
case $(value COMPOSE_FILE) in
  *microsandbox*) printf "  docker compose run --rm --no-deps -T --entrypoint /usr/local/bin/msb orchestrator image pull '%s'\n" "$(value OMNIGREX_PI_IMAGE)" ;;
esac
printf '  docker compose up -d --no-build --wait\n'
if [ "$(value OMNIGREX_OPENAI_AUTH_MODE)" = subscription ]; then
  printf '  docker compose exec orchestrator /usr/local/bin/omnigrex auth login\n'
fi

# Sourced by mise during tool installation and working-revision activation.
# Keep normal developer settings when the image-local source is absent.
if [ -d /opt/omnigrex/go-proxy ]; then
  # HOME may be the small /tmp tmpfs; npm creates its cache lazily on tool storage.
  if [ -z "${NPM_CONFIG_CACHE:-}" ]; then
    export NPM_CONFIG_CACHE=/home/omnigrex/.local/share/omnigrex-tool-data/assignment/npm-cache
  fi
  case "${GOPROXY:-}" in
    file:///opt/omnigrex/go-proxy|file:///opt/omnigrex/go-proxy,*) ;;
    *) export GOPROXY="file:///opt/omnigrex/go-proxy,${GOPROXY:-https://proxy.golang.org,direct}" ;;
  esac
fi

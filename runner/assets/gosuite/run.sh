set -eu
export GOTOOLCHAIN=local GOWORK=off GOENV=off GOFLAGS= GOMODCACHE=/opt/commitkin/go-mod GOCACHE=/opt/commitkin/go-build
if [ "$1" != prepare ]; then
  export GOPROXY=off GOSUMDB=off
fi
mkdir -p /opt/commitkin /work
cd /suite
GOMODCACHE=/opt/commitkin/go-helper-mod go build -mod=readonly -o /opt/commitkin/go-suite .
cd /work
tar xf /inputs/source.tar --strip-components=1
cd "$(dirname "$2")"
exec /opt/commitkin/go-suite "$@"

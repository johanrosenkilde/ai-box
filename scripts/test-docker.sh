#!/bin/sh
# Runs the real-Docker tests against a dedicated Docker-in-Docker daemon, so
# that no test can touch the user's own containers, volumes or images.
#
#   scripts/test-docker.sh               run the docker-tagged integration tests
#   scripts/test-docker.sh CMD ARGS...   run CMD with the test daemon's environment
#   scripts/test-docker.sh stop          stop the test daemon, keeping its image cache
#   scripts/test-docker.sh reset         remove the test daemon and its image cache
#
# The daemon accepts only clients that present a certificate signed by a CA
# that this script generates under the test folder (mutual TLS). Binding to
# 127.0.0.1 is no boundary, because Docker Desktop and OrbStack let containers
# reach the host's loopback through host.docker.internal. No box mounts the test
# folder, so no box can present a client certificate.
#
# The daemon is stopped when the script ends, also on failure or interrupt.
# AI_BOX_TEST_KEEP_DIND=1 keeps it running for faster iteration, which is safe
# only because of the mutual TLS.
#
# The only objects this script creates on the daemon that the user's docker
# client talks to are the container and the volume named below. It never lists
# containers, volumes or images on that daemon, and it only starts, stops and
# removes those two objects.
set -e
cd "$(dirname "$0")/.."

NAME=ai-box-test-dind
VOLUME=ai-box-test-dind-data
PORT=${AI_BOX_TEST_DOCKER_PORT:-23750}
TLS_PORT=2376
IMAGE=${AI_BOX_TEST_DIND_IMAGE:-docker:dind}
LABEL=ai-box-test-daemon=1

# All files of the tests live under one folder, which becomes the temp folder
# of the tests. It is mounted into the daemon container at the same path, so
# that bind mounts of test folders resolve inside the test daemon. The folder is
# short because tmux socket paths have a length limit of about 100 bytes.
ROOT="${AI_BOX_TEST_ROOT:-/tmp/ai-box-test}"
mkdir -p -m 700 "$ROOT"
ROOT="$(cd "$ROOT" && pwd -P)"

# Mutual TLS material in the layout of docker's DOCKER_TLS_CERTDIR: server/ for
# the daemon and client/ for DOCKER_CERT_PATH. It is generated here and nowhere
# else; the CA key exists only while the script generates the certificates.
TLS="$ROOT/dind-tls"

make_certs() {
	rm -rf "$TLS"
	mkdir -m 700 "$TLS"
	ca=$(mktemp -d "$TLS/ca.XXXXXX")
	mkdir -m 700 "$TLS/server" "$TLS/client"
	(
		umask 077
		days=30
		openssl req -x509 -newkey rsa:2048 -nodes -days $days -subj '/CN=ai-box-test CA' \
			-addext keyUsage=critical,keyCertSign,cRLSign \
			-keyout "$ca/key.pem" -out "$ca/cert.pem" 2>/dev/null
		printf 'extendedKeyUsage=serverAuth\nsubjectAltName=IP:127.0.0.1,DNS:localhost\n' >"$ca/server.cnf"
		printf 'extendedKeyUsage=clientAuth\n' >"$ca/client.cnf"
		for side in server client; do
			openssl req -newkey rsa:2048 -nodes -subj "/CN=ai-box-test $side" \
				-keyout "$TLS/$side/key.pem" -out "$ca/$side.csr" 2>/dev/null
			openssl x509 -req -in "$ca/$side.csr" -CA "$ca/cert.pem" -CAkey "$ca/key.pem" \
				-CAcreateserial -days $days -extfile "$ca/$side.cnf" \
				-out "$TLS/$side/cert.pem" 2>/dev/null
			cp "$ca/cert.pem" "$TLS/$side/ca.pem"
		done
	)
	rm -rf "$ca"
	CERTS_NEW=1
}

certs_ok() {
	for f in server/ca.pem server/cert.pem server/key.pem client/ca.pem client/cert.pem client/key.pem; do
		[ -s "$TLS/$f" ] || return 1
	done
	openssl x509 -checkend 86400 -noout -in "$TLS/server/cert.pem" >/dev/null 2>&1 &&
		openssl x509 -checkend 86400 -noout -in "$TLS/client/cert.pem" >/dev/null 2>&1
}

case "$1" in
stop)
	docker stop "$NAME" >/dev/null 2>&1 || true
	exit 0
	;;
reset)
	docker rm -f "$NAME" >/dev/null 2>&1 || true
	docker volume rm "$VOLUME" >/dev/null 2>&1 || true
	exit 0
	;;
esac

TEST_HOST="tcp://127.0.0.1:$PORT"
if [ "$DOCKER_HOST" = "$TEST_HOST" ]; then
	echo "DOCKER_HOST already points at the test daemon; unset it so that the script can reach your own daemon." >&2
	exit 1
fi

# The daemon is stopped when the script ends, unless it should be kept.
cleanup() {
	status=$?
	trap - EXIT
	if [ "$AI_BOX_TEST_KEEP_DIND" != 1 ]; then
		DOCKER_HOST= DOCKER_TLS_VERIFY= DOCKER_CERT_PATH= docker stop "$NAME" >/dev/null 2>&1 || true
	fi
	exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

CERTS_NEW=
certs_ok || make_certs

# A daemon container is reused when it was made for this folder and port, and
# when the certificates it was started with are still the current ones.
if docker inspect "$NAME" >/dev/null 2>&1; then
	mounts=$(docker inspect -f '{{range .Mounts}}{{.Source}}={{.Destination}} {{end}}' "$NAME")
	ports=$(docker inspect -f '{{json .HostConfig.PortBindings}}' "$NAME")
	case "$mounts" in
	*"$ROOT=$ROOT "*) ;;
	*) docker rm -f "$NAME" >/dev/null ;;
	esac
	case "$ports" in
	*"\"$TLS_PORT/tcp\""*"\"HostIp\":\"127.0.0.1\""*"\"HostPort\":\"$PORT\""*) ;;
	*) docker rm -f "$NAME" >/dev/null 2>&1 || true ;;
	esac
	if [ -n "$CERTS_NEW" ]; then
		docker rm -f "$NAME" >/dev/null 2>&1 || true
	fi
fi
if ! docker inspect "$NAME" >/dev/null 2>&1; then
	docker run -d --privileged --name "$NAME" \
		-p "127.0.0.1:$PORT:$TLS_PORT" \
		-v "$VOLUME:/var/lib/docker" \
		-v "$ROOT:$ROOT" \
		-e DOCKER_TLS_CERTDIR="$TLS" \
		"$IMAGE" --label "$LABEL" >/dev/null
else
	docker start "$NAME" >/dev/null
fi

export DOCKER_TLS_VERIFY=1
export DOCKER_CERT_PATH="$TLS/client"

# Waits for the daemon, then confirms it is the test daemon and not something
# else that listens on the port.
i=0
until labels=$(DOCKER_HOST=$TEST_HOST DOCKER_CONTEXT= docker info --format '{{range .Labels}}{{println .}}{{end}}' 2>/dev/null); do
	i=$((i + 1))
	if [ "$i" -gt 90 ]; then
		echo "the test daemon didn't become ready: docker logs $NAME" >&2
		exit 1
	fi
	sleep 1
done
case "$labels" in
*"$LABEL"*) ;;
*)
	echo "the daemon at $TEST_HOST doesn't have the label $LABEL; refusing to continue" >&2
	exit 1
	;;
esac

export DOCKER_HOST=$TEST_HOST
export AI_BOX_TEST_DOCKER_HOST=$TEST_HOST
unset DOCKER_CONTEXT
export TMPDIR=$ROOT
export AI_BOX_TEST=1
export AI_BOX_DOCKER_TESTS=1

if [ $# -eq 0 ]; then
	set -- go test -count=1 -tags docker ./test/integration/...
fi
# Not exec, so that the trap stops the daemon afterwards.
"$@"

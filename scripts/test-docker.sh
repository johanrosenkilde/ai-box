#!/bin/sh
# Runs the real-Docker tests against a dedicated Docker-in-Docker daemon, so
# that no test can touch the user's own containers, volumes or images.
#
#   scripts/test-docker.sh               run the docker-tagged integration tests
#   scripts/test-docker.sh CMD ARGS...   run CMD with the test daemon's environment
#   scripts/test-docker.sh stop          stop the test daemon, keeping its image cache
#   scripts/test-docker.sh reset         remove the test daemon and its image cache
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
IMAGE=${AI_BOX_TEST_DIND_IMAGE:-docker:dind}
LABEL=ai-box-test-daemon=1

# All files of the tests live under one folder, which becomes the temp folder
# of the tests. It is mounted into the daemon container at the same path, so
# that bind mounts of test folders resolve inside the test daemon. The folder is
# short because tmux socket paths have a length limit of about 100 bytes.
ROOT="${AI_BOX_TEST_ROOT:-/tmp/ai-box-test}"
mkdir -p -m 700 "$ROOT"
ROOT="$(cd "$ROOT" && pwd -P)"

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

# A daemon container is reused when it was made for this folder and port.
if docker inspect "$NAME" >/dev/null 2>&1; then
	mounts=$(docker inspect -f '{{range .Mounts}}{{.Source}}={{.Destination}} {{end}}' "$NAME")
	ports=$(docker inspect -f '{{json .HostConfig.PortBindings}}' "$NAME")
	case "$mounts" in
	*"$ROOT=$ROOT "*) ;;
	*) docker rm -f "$NAME" >/dev/null ;;
	esac
	case "$ports" in
	*"\"HostIp\":\"127.0.0.1\""*"\"HostPort\":\"$PORT\""*) ;;
	*) docker rm -f "$NAME" >/dev/null 2>&1 || true ;;
	esac
fi
if ! docker inspect "$NAME" >/dev/null 2>&1; then
	docker run -d --privileged --name "$NAME" \
		-p "127.0.0.1:$PORT:2375" \
		-v "$VOLUME:/var/lib/docker" \
		-v "$ROOT:$ROOT" \
		-e DOCKER_TLS_CERTDIR= \
		"$IMAGE" --label "$LABEL" >/dev/null
else
	docker start "$NAME" >/dev/null
fi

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
exec "$@"

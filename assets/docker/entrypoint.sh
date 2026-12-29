#!/bin/bash
# Container entrypoint. It runs as root, creates the user with the host's UID
# and GID by writing /etc/passwd and /etc/group, and then runs the command as
# that user. It relies only on bash, sudo and plain passwd and group files.
set -eu

uid=${AI_BOX_UID:?AI_BOX_UID is not set}
gid=${AI_BOX_GID:?AI_BOX_GID is not set}
name=user
home=/home/user

# Drop any entry that already uses the name or the numeric IDs.
grep -v -e "^${name}:" -e "^[^:]*:[^:]*:${uid}:" /etc/passwd > /etc/passwd.new || true
cat /etc/passwd.new > /etc/passwd
rm -f /etc/passwd.new
if ! grep -q "^[^:]*:[^:]*:${gid}:" /etc/group; then
	grep -v "^${name}:" /etc/group > /etc/group.new || true
	cat /etc/group.new > /etc/group
	rm -f /etc/group.new
	echo "${name}:x:${gid}:" >> /etc/group
fi
echo "${name}:x:${uid}:${gid}:ai-box user:${home}:/bin/bash" >> /etc/passwd

# Where the base image has a shadow file, the account needs an entry so that
# sudo doesn't treat it as locked.
if [ -f /etc/shadow ]; then
	grep -v "^${name}:" /etc/shadow > /etc/shadow.new || true
	cat /etc/shadow.new > /etc/shadow
	rm -f /etc/shadow.new
	echo "${name}:*:19000:0:99999:7:::" >> /etc/shadow
fi

mkdir -p "$home"
chown "${uid}:${gid}" "$home"

mkdir -p /etc/sudoers.d
cat > /etc/sudoers.d/ai-box <<SUDOERS
Defaults !env_reset
Defaults !secure_path
Defaults !use_pty
root ALL=(ALL:ALL) NOPASSWD: ALL
${name} ALL=(ALL:ALL) NOPASSWD: ALL
SUDOERS
chmod 0440 /etc/sudoers.d/ai-box
if ! grep -q 'includedir /etc/sudoers.d' /etc/sudoers 2>/dev/null; then
	echo '#includedir /etc/sudoers.d' >> /etc/sudoers
fi

if [ "$#" -eq 0 ]; then
	set -- bash -l
fi
export HOME="$home"
exec sudo -u "#${uid}" -g "#${gid}" -- "$@"

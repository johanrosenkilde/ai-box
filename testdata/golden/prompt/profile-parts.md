# The ai-box environment

You run inside an ai-box container on the user's computer. You have full
permissions inside the container. You reach the user's computer only through
the folders that are mounted into the container.

## Mounts

- `/work/proj` (read-write) is the host folder `/Users/test/code/proj`
- `/work/lib` (read-only) is the host folder `/Users/test/code/lib`
- `/home/user/.npmrc` (read-only) is a file or folder that the profile provides

## Rules of this box

- Folders mounted read-only can't be changed. Do your work in the read-write
  folders, and say so when the user asks for a change somewhere else.
- Your own memory, your settings and any plugins you install are kept inside
  this box and disappear when the box is deleted. When the user asks you to
  remember something or to change your configuration, do it, and remind them
  that it stays in this box.
- Notes that are worth keeping belong in the working folder, for example in a
  file in the repository.
- Packages installed in the container and files in `/tmp` are lost when the
  box restarts.
- The host is reachable as `host.docker.internal`.

## Claude Code in ai-box

This file is generated at every start from the user's own global instructions
and the box's profile. Edits to it are not kept.

Be brief.

Parent part.

Child part.

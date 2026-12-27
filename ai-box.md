We're implementing a new and better version of a CLI app called `claude-box` that runs a claude code (or pi) AI harness inside a Docker container. The new implementation will be heavily inspired by `claude-box` but we'll fix some constructions from the get-go.

Read claude-box.md which details the behaviour of claude-box. Then read the design considerations below. Then deliberate and design a plan for building ai-box so it's fast, reliable, principled and with a strong architecture we can build on - and testable. We'll ask a weaker model to implement it, and it'll need a good testing loop to finish the implementation.

# Design considerations of ai-box

- Modelled in principle over claude-box, i.e. docker containerization, easy mounting, profiles, custom docker images.
- But should be built more principled.
- ai-box should own its sessions. It is not necessary that the sessions be recognisable or locatable by the harness directly on the host system.
- ai-box needs a principled identification of each session. A session happens to be launched in a primary folder, but this shouldn't be used as key for anything -- there will be many sessions in that folder, over time, occassionally active simultaneously. There will be session with *no* permanent folder attached (see below).
- A new mode that launches a box without read access to any files on the host, i.e. access in a new blank folder.
- `-n` (persistent session) is not important if it cannot be built very streamlined.
- ai-box should be constructed with a separation between its main logic and system - being harness agnostic - and then a harness-specific adapter layer. In other words, it should be very easy to build support for new harnesses, and this would require just a new adapter with a well-specified interface.
- Note, however, that the session format itself should largely be kept as the harness writes it: this means that when the harness format changes, this will at worst cause light breakage in ai-box, whereas the alternative where ai-box uses its own custom session format could cause information loss when the harness format introduces new features. This implies that to the extent that ai-box needs to understand something inside a session, the adapter layer needs a corresponding harness-agnostic function that may be implemented specifically per adapter.
- A guiding star is that it should be easy, via a well-defined and centralised storage format, for another program to look into a single data folder for ai-box and determine such things as:
    - all boxes in ai-box over time
    - their most-recently-active timestamp
    - their primary folder and harness
    - search through their session
- The harness adapter layer also controls how the harness should be launched.
- The harness initial prompt (CLAUDE.md etc) should be composable with a base, a harness specific component, and composable/overridable per profile.
- There are example profiles from claude-box in the claude-box-sessions. It's not important to maintain compatibility with the format, it is provided for inspiration.
- There are example sessions from claude sessions in claude-box in the claude-box-sessions. We don't need to maintain compatibility or folder structure, in fact the folder naming should probably be avoided since it uses folders as keys, but they are provided as insipration.
- Rather than forwarding the host environment with exceptions, it is safer to instead forward named environment variables. The profile may add more.
- The profile should name the harness, and there should be docker images per "built-in" harness, claude and pi to begin with. pi shouldn't be installed in claude and vice versa. Docker image build speed, and optimising the layers for average launch latency, is an important performance characteristic
- AWS functionality should be waived for now.
- In claude-box, boxes have both titles and labels. ai-box have only ids (uuid) and properties, one of these being its title. The concept of label doesn't exist.
- Don't support git-worktrees specifically
- We will need the ability to *import* the claude-box projects given in this claude-box-sessions folder into ai-box.
- claude-box had a wonky CLI syntax, e.g. `claude-box resume` meant resume a recent session, while `claude-box <anything other word>` seemed to start a new box with that label. ai-box needs a sane POSIX compliant syntax.
- When resuming a box where a mount point no longer exists, ai-box should ask whether to continue without this mount point or point it elsewhere (with tab path completion).
- The most common operations that the system should be optimised for are:
  - Start a new box with the default profile
  - Start a new box with a non-standard profile
  - Resume a recent profile with unchanged mounts etc.
  - Modifying the mounts on an existing session almost always happens inside that box running using the menu system.

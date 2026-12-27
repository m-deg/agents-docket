# The docket

The docket decides which session gets your attention, and when. It adds
priorities, postponed sessions and repeating prompts to the sessions you already
have. `agentdocket` and `agent-deck` are the same program.

## What to look at now

```bash
agentdocket next          # the most urgent session that waits for you
agentdocket next --all    # all of them, in order
```

`next` asks this computer and every configured remote, like `needs-me`. It sorts
by priority first and by the longest wait second, and prints the command that
opens the session.

## Priority

```bash
agentdocket priority "Fix checkout" p0
agentdocket priority "Fix checkout" off
```

P0 is the most urgent and P3 the least. A session in a group named `p0`, `p1`,
`p2` or `p3` has that priority until you set one for the session itself.
Sessions without a priority rank with P2. In `next`, a session on a remote has
the priority of its group. One you set for the session itself counts on the
computer where you set it.

## Postpone

```bash
agentdocket postpone "Fix checkout" fri 16:00 --note "after the release"
agentdocket postpone . tomorrow      # the session you are in
agentdocket postpone "Fix checkout" off
```

A postponed session is stopped and hidden in the archive. When its time comes it
returns to the list, reopens the same conversation and stays in `next` until you
open it.

- A session that is working, has a half-typed message or has a queued prompt is
  hidden only after that ends. An open question does not hold it back.
- A session with a second window or pane open is hidden after you close that.
- Timers the agent set for itself, such as a cron, stop with the session.
- Restoring or archiving the session yourself ends the postponement.
- An archived session can be postponed too. It then returns at that time.
- Only Claude and Codex sessions with a saved conversation can be postponed, and
  not Codex with a custom command.
- If the agent does not start when the session returns, the timer tries twice
  more. The session stays in the list either way.

Times: `45m`, `3h`, `2d`, `1w`, `14:30`, `tomorrow`, `fri 16:00`,
`2027-01-05 08:30`. A day without a time means 09:00.

## Repeat

```bash
agentdocket repeat "Release watch" "weekdays 09:00" "Check CI and summarize it."
agentdocket repeat list
agentdocket repeat pause 1           # resume, skip, run and remove work the same way
```

Schedules: `every 30m` (at least 5 minutes), `daily 09:00`, `weekdays 09:00`,
`weekends 10:00`, `mon,thu 14:30`.

The prompt is queued and typed once the agent is idle. A stopped Claude or Codex
session is reopened first. A run is skipped while the session is archived or postponed, or
while the previous prompt still waits. When the computer was off, a run that is
less than an hour late is made up once. Later ones are recorded as missed.

## The timer

```bash
agentdocket docket install     # systemd user timer, or launchd on macOS
agentdocket docket             # priorities, postponed sessions and repeats
```

One timer per computer runs `agentdocket docket tick` every minute. `docket tick`
is safe to run by hand.

On Linux the timer runs while your systemd user services do. They stop at your
last logout unless you enable lingering with `loginctl enable-linger`.

The timer does not support a custom `XDG_DATA_HOME`. Run `docket tick` every
minute from cron instead.

The docket is `docket.json` in the agent-deck data directory. It belongs to one
computer: postpone and repeat sessions on the computer they run on. When Agent
Deck continues a session in another tool, its docket entry follows. A program
that replaces a session itself runs
`agentdocket docket transfer <old session> <new session>`.

## After a tmux crash

All local sessions run in one tmux server, so its end closes every terminal at
once. The conversations are kept. The dashboard then says how many sessions lost
their terminals.

```bash
agentdocket fleet recover          # lists what it would reopen
agentdocket fleet recover --yes    # reopens the sessions one at a time
```

Nothing is reopened without `--yes`, because every reopened session starts an
agent. A conversation that two sessions hold is reopened once.

A tmux server older than 3.7 can crash when a program connects to it in control
mode ([tmux #4980](https://github.com/tmux/tmux/issues/4980)). Agent Deck does not
connect that way to such a server. It reads the terminals at intervals and sends
each key separately instead.

## Add earlier conversations

```bash
agentdocket discover --days 30              # conversations no session holds
agentdocket remote <name> discover          # the same on another computer
```

Each result comes with a command that adds the conversation without starting it.
Conversations archived in Codex are marked, and their commands unarchive them
first. Adding or launching a conversation that a session already holds is refused, and the message
names that session. `agentdocket session fork <session>` continues a copy instead.

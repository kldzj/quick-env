# README in layers: design

## Why

From the install section on, the README reads as an info dump. A newcomer meets
`-g`, `-p`, `mv` and `forget` before seeing why they'd want either tool, and may
never grasp what quick-env is for. The information itself is good and should stay.

## The one thing a newcomer should take away

Your secrets stay out of your shell history, your `.env` files and your coding
agent's chat. You save each one once, in the keyring your system already has, and
commands get it only when they run, with the value masked in output an agent reads.

Projects (per-folder values) come second, not first. (Decided by Claude when asked.)

## Goals

- Within the first screen or two, a newcomer knows what quick-env is for and has
  seen it work.
- A short example of about six lines, above Install, shows the whole idea: save a
  token once, run a command with it, see the agent's view of the output with
  `[qenv:NAME]` in place of the value, plus one `qe` line for one-off secrets.
- The story comes first and the reference after it, so a reader can see where it's
  fine to stop.

## Non-goals and anti-goals

- **Not a goal:** cutting real information. Edge cases such as the home-folder
  rule and `git worktree prune` stay, just further down.
- **Not a goal:** changing any code or the usage text.
- **Anti-goal:** a glossy README that sounds good but blurs how things work. It
  stays precise, and every example matches what the commands really print.

## Approaches

- **A. One README, in layers (picked by the user).** The story comes first: the
  intro and example, Install, getting started, projects in brief, coding agents.
  After it, a Reference section holds every detail. It stays one searchable file,
  shipped whole in the release archives.
- **B. A short README plus `docs/` pages (rejected).** It gives the most inviting
  front page, but the details are scattered across files the release archives
  don't include, and there are more pages to keep in sync.
- **C. Rewrite the sentences, keep the order (dropped).** It doesn't fix the
  problem: the order and the missing "that's what it's for" moment.

## Outline (agreed)

```
# quick-env
  what it is + the six-line example
## Install
## Getting started   (qe, qenv set/run/ls)
## Projects          (the idea + one example)
## With coding agents
## Reference
   ### All qenv commands
   ### Projects in detail
   ### Masking: what it catches
   ### Loading into a shell
   ### Where secrets are stored
   ### qe details
   ### Exit codes
## Why not just…
## What this protects against
## Development · License
```

## Constraints

- Every example and sketch matches the current code: the output strings in
  `cmd/qenv` and the text the e2e tests pin. Nothing is run against the real
  keyring.
- The README keeps its voice: plain, second person, precise. Sentences carrying
  several facts get split.
- GitHub-flavoured Markdown only. No collapsible `<details>` blocks, so nothing is
  hidden from a reader skimming or searching the page.

## Left to the writer (Claude's calls)

- The exact wording, and which details stay in the story or move to Reference.
- Trimming Install without losing anything: the other ways to install and the
  macOS quarantine note can be compressed.
- Whether "What this protects against" moves above "Why not just…". The default
  is to keep the outline's order.

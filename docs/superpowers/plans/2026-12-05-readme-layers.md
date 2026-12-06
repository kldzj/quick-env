# README in Layers Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Restructure `README.md` so the story comes first and every detail sits in a Reference section after it, without losing any information.

**Architecture:** Only `README.md` changes. Its current text (on `main`) is the source: every fact in it is either kept in the story part, moved into Reference, or merged with a fact saying the same thing. Nothing new is claimed unless the code or the e2e tests show it.

**Tech Stack:** GitHub-flavoured Markdown.

**Spec:** `docs/superpowers/specs/2026-12-04-readme-layers-design.md`

## Global Constraints

- Headings follow the spec's outline exactly, in that order:
  - `# quick-env`
  - `## Install`
  - `## Getting started`
  - `## Projects`
  - `## With coding agents`
  - `## Reference`, holding:
    - `### All qenv commands`
    - `### Projects in detail`
    - `### Masking: what it catches`
    - `### Loading into a shell`
    - `### Where secrets are stored`
    - `### qe details`
    - `### Exit codes`
  - `## Why not just…`
  - `## What this protects against`
  - `## Development`
  - `## License`
- No `<details>` blocks and no new files.
- Example output is copied from what the code prints: the format strings in `cmd/qenv/*.go` and `internal/prompt`, and the text pinned by `test/e2e.py`. No `qenv` command is run against the real keyring.
- Keep the voice: plain, second person, precise. A sentence carrying several facts gets split.
- Lines inside code blocks stay within 80 columns where the real output allows it, so they don't scroll sideways on a phone. Shorter example paths are fine.
- The coding-agent snippet (the `## Secrets (qenv)` block) stays word for word.

## Review Focus

1. **A newcomer who reads only the part above Install can't say what quick-env does.** A reader seeing it for the first time should be able to state the core idea from that part alone. Checked by the fresh-reader review in Task 1, step 6.
2. **An example prints something the command never prints.** Every output line matches a format string or an e2e expectation. Checked in Task 1, step 4.
3. **A caveat is lost in the move.** For example: masking's limits, "any program running as you can read these entries" on macOS, the home-folder rule, `git worktree prune`, or a v0.1 `qenv` not seeing folder values. Every fact of the old README is accounted for. Checked in Task 1, step 3.
4. **A cross-reference points the wrong way after reordering.** "(see the limits above)" and "(below)" must still point the right way, and every link must resolve. Checked in Task 1, step 5.
5. **A code block scrolls sideways on a phone.** Checked in Task 1, step 5.

---

### Task 1: Rewrite README.md in layers

**Files:**
- Modify: `README.md` (whole file)
- Scratch, not committed: a list of the old README's facts, in the session scratchpad.

**Interfaces:**
- Consumes: `git show main:README.md`, the output strings in `cmd/qenv/*.go` and `cmd/qe`, and `test/e2e.py`'s expectations.
- Produces: the new `README.md`.

- [ ] **Step 1: List the old README's facts.**
  - From `git show main:README.md`, write one line per distinct fact or caveat to the scratch list. Roughly 120 lines is expected.
  - This list is the test for step 3.

- [ ] **Step 2: Write the new README.md to the outline.**
  - The part above `## Install` holds the intro: the problem in two or three sentences, then what `qe` and `qenv` are, in a line each.
  - It ends with this example (exact copy; adjust only if a check in step 4 shows a line is wrong):

    ```
    $ qenv set OPENAI_API_KEY          # paste it once; it's saved in your keyring
    $ qenv run -- python summarize.py  # the script reads $OPENAI_API_KEY
    $ qenv run -- env | grep OPENAI    # output to a pipe or an agent is masked
    OPENAI_API_KEY=[qenv:OPENAI_API_KEY]
    $ qe mycli login --token @         # a one-off secret: asked for, never stored
    ```

  - `## Install` keeps all its content in less space: requirements and the script up front, then the other ways and the macOS quarantine note in a short list.
  - `## Getting started` covers `qe` (the preview sketch) and `qenv` (`set`, `run`, `ls`), plus where values live, in one sentence.
  - `## Projects` covers the idea in a short paragraph and the `~/clients/acme` example with the `qenv ls` output, then points to "Projects in detail".
  - `## With coding agents` holds the snippet and the "masking keeps accidental leaks out, not deliberate ones" paragraph.
  - Everything else goes into Reference.

- [ ] **Step 3: Check that nothing was lost.**
  - Go through the scratch list, finding each fact in the new README.
  - Expected: every line is found, or is marked as merged with the line that now covers it.

- [ ] **Step 4: Check the example output.**
  - For each output line in a code block, find its source: a format string in `cmd/qenv/*.go` or `cmd/qe`, or an e2e expectation.
  - Check that `qenv run`'s stdout to a pipe is masked as `[qenv:NAME]`, and that the 8-character minimum holds for the values shown.
  - Expected: every line has a source.

- [ ] **Step 5: Check the structure.**
  - Run `grep -n '^#' README.md`.
    - Expected: the outline from Global Constraints.
    - `## Secrets (qenv)` also shows, but it is inside the snippet's code fence.
  - Run `awk '/^```/{f=!f;next} f && length>80' README.md`.
    - Expected: only output lines that are genuinely longer in the code.
  - Read every "above", "below" and `(#anchor)` link and confirm it points where it says.

- [ ] **Step 6: Get a fresh newcomer's read.**
  - Dispatch a general-purpose subagent that has never seen quick-env.
  - Give it only the new README. Don't give it this plan or the old README.
  - Ask it:
    - (a) After reading only up to `## Install`, what do these tools do, and why would someone use them?
    - (b) Where did reading become hard work, or where did it get lost?
    - (c) Anything that seems contradictory or unexplained?
  - Fix what it finds that matches the spec's goals.

- [ ] **Step 7: Commit.**

  ```bash
  git add README.md
  git commit -m "README: story first, every detail in a Reference section"
  ```

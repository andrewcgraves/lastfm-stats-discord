<!--
Title: a conventional commit in plain words. Name the symbol that carries the change.
Example: fix(digest): Escape keeps backticks in track names

Fix one problem per PR. Put independent fixes in separate PRs.
Write a body that a reviewer can read in one minute, under 40 lines.
Delete a section that has nothing to say. Delete these comments too.
-->

## Why

<!-- State the problem in one or two sentences, as a Discord user or an operator sees it.
Say what happens now and what should happen. Link the issue if there is one. -->

## What changed

<!-- Say how the change fixes the problem. Name the files, types, and functions.
Call out what the diff hides, such as a changed default or behavior that moved to another package. -->

## Scope

<!-- List what this PR leaves out on purpose, and where that work goes. -->

## Tradeoffs

<!-- List only the alternatives that you rejected and that a reviewer would ask about. Give the reason for each. -->

## Blast radius

<!-- Say what else the change could break outside the diff. Places to check: other users' embeds,
the slash commands, the weekly schedule, stored links in Postgres, and the digest output.
Name the one fact that makes the change safe, and say how you proved it. -->

## Verification

<!-- Say what you ran and what you saw. "Tests pass" alone is not verification.
- `make check`: pass or fail.
- If you changed the digest output, link the golden JSON diff from `make golden`.
- The journeys from the verify-lastfm-bot skill that cover your change, and what you saw.
- If you changed a decoder, `Escape`, or `Messages`, say that `make fuzz` passed.
- If a Discord message looks different, add before and after screenshots from a test server.
Say what you could not check. Link long logs. Do not paste them. -->

## How this was made

<!-- If an agent wrote any of the code, name the model and the harness.
Say which parts you read line by line. Point the reviewer at the lines that need the most attention. -->

# Voice commands

Goal: control a whole developer workstation by voice alone, for developers who
cannot see the screen or use their hands. Speech goes in and a shell command
comes out, which is left on the prompt line for the user to check and run.

Command mode has its own key, separate from dictation's, since the same words
can be prose or a command and only the user knows which they meant.

The model that does this is trained on what people actually type and how
they ask for it out loud:

1. Collect commands. Developers anonymize their own shell history with the
   `clean-shell-history` skill and contribute the result. Public command
   corpora fill out the tools no contributor uses, weighted toward the
   frequencies real histories show, where `cd`, `ls`, `git` and an editor
   dominate.
2. Collect speech. People are shown a command and say it, either read aloud
   or as what they want done, in their own words.
3. Reverse it. Each recording, with the directory it was made in, becomes an
   input, and the command it came from becomes the target.
4. Train a small local model on those pairs, distilled from a frontier model
   where the recordings run out.

## clean-shell-history

A Claude Code skill. Install it by linking the folder into
`~/.claude/skills/`.

The script does what a pattern can: it drops commands that look like they hold
a secret and rewrites home directories, user and host names, emails and IP
addresses. Names of people, clients and private projects look like any other
word, so the script hands the commands in chunks to `claude -p` subprocesses,
which answer with the lines to remove and the names that make them sensitive;
those names are then removed wherever else they appear.

The review runs in subprocesses that save no session so that the raw history
is never in a saved transcript, and its judgements are held in memory and
written nowhere, since a list of the sensitive names would be the most
private file of all.

The output lands in `datasets/<name>/commands.txt`, which git ignores: a
contributor reads it before deciding to share it. It is the commands as typed,
one after another, the way a shell would have read them. A command spanning
several lines is stored as it was, since its syntax says where it ends; zsh's
own parser settles the doubtful cases. A command that could not be read back
that way, such as one with an unclosed quote or a heredoc, is dropped.

```
cd clean-shell-history && pytest
```

## poc.py

A prompt-engineered stand-in for the trained model, to see how far the
frontier models get and to collect how commands are actually spoken. It shows
a command from a dataset, takes what is dictated in reply, and asks Fable,
Opus, Sonnet and Haiku for the command, each through `claude -p`. The models
see the transcript and the twenty commands before the target, which stands in
for the context a shell has. A judge model then rules on each answer that
is not the target to the letter, since `-n5` and `-n 5` are one command and
`diktat` and `dictate` are two. Trials are logged to
`datasets/<name>/poc.jsonl`.

```
./poc.py datasets/<name>
```

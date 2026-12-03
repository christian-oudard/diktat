---
name: clean-shell-history
description: Turn the user's zsh or bash history into an anonymized command list they can contribute to a voice command dataset. Use when asked to clean, anonymize or contribute shell history.
---

# Clean shell history

Do not read the history file yourself, and do not print its contents: this
session's transcript is saved to disk, and the script exists so the raw
history never enters it. The script reviews the history in `claude -p`
subprocesses that save no session, and writes one file, the cleaned output.

## Steps

1. Find the history file. For zsh, `zsh -ic 'echo $HISTFILE'`, else
   `~/.zsh_history`; for bash, `~/.bash_history`. Ask the user for a dataset
   name. The output goes to `datasets/<name>/commands.txt` beside this
   skill's folder; create nothing in the user's home directory.

2. Run the script. It takes about ten seconds per thousand commands.

   ```
   python3 <skill dir>/clean_history.py HISTFILE datasets/<name>/commands.txt
   ```

3. Tell the user where the output is and the counts the script printed. The
   review is a model's judgement and misses things, so they should read the
   file themselves before sharing it.

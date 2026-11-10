"""Step-Audio-EditX over the shared script set, in the cloned reference voice.

From upstream/Step-Audio-EditX, inside the experiments shell:

    .venv/bin/python ../../step_run.py

Loads the model once, clones every line of lines.tsv, applies the edit a
directed line asks for, and edits Breeze's angry take the same way. Writes
out/step-*.wav and appends a row per clip to results.tsv; wall time is per
clip on a loaded model.
"""

import csv
import re
import resource
import sys
import time
from pathlib import Path

import torch
import torchaudio

here = Path(__file__).resolve().parent
REF_AUDIO = str(here / "models/ref_voice.wav")
REF_TEXT = "The harbour lights came on one by one as the evening tide began to turn."

# The memory-efficient settings from upstream's README, at the default share
# of the card for vLLM: its 0.1 was sized for a 48 GB card. The AWQ build is
# stored as compressed-tensors, which vLLM reads from its config.
sys.argv[1:] = [
    "--model-path", str(here / "models/Step-Audio-EditX-AWQ-4bit"),
    "--tokenizer-path", str(here / "models/Step-Audio-Tokenizer"),
    "--model-source", "local",
    "--enforce-eager",
    "--cosyvoice-dtype", "bfloat16",
    "--no-cosyvoice-cuda-graph",
]
sys.path.insert(0, ".")
from tts_infer import get_args, load_model  # noqa: E402

# What a line's direction becomes as an edit of the clone.
EDITS = {
    "angry": ("emotion", "angry"),
    "whisper": ("style", "whisper"),
    "laugh": ("paralinguistic", ""),
}


def save(label, out, run):
    start = time.monotonic()
    audio, rate = run()
    wall = time.monotonic() - start
    torchaudio.save(here / out, audio.cpu(), rate)
    seconds = audio.shape[-1] / rate
    rss = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss // 1024
    row = f"{label}\t{out}\t{wall:.2f}\t{seconds:.2f}\t{wall / seconds:.2f}\t{rss}"
    print(row, flush=True)
    with open(here / "results.tsv", "a") as log:
        log.write(row + "\n")


def main():
    model = load_model(get_args())

    with open(here / "lines.tsv", newline="") as f:
        lines = list(csv.reader(f, delimiter="\t"))

    for name, text, _ in lines:
        # Breeze's (laugh) is spoken here by the paralinguistic edit as [laugh].
        plain = re.sub(r"\(\w+\)\s*", "", text)
        clone = f"out/step-{name}.wav"
        save(f"step-awq/{name}", clone,
             lambda: model.clone(REF_AUDIO, REF_TEXT, plain))
        if name in EDITS:
            kind, info = EDITS[name]
            save(f"step-awq/{name}-edit", f"out/step-{name}-edit.wav",
                 lambda: model.edit(str(here / clone), plain, kind, info,
                                    re.sub(r"\((\w+)\)", r"[\1]", text)))

    angry = next(text for name, text, _ in lines if name == "angry")
    save("breeze-q8_0+step/angry-edit", "out/breeze-q8_0-angry-step-edit.wav",
         lambda: model.edit(str(here / "out/breeze-q8_0-angry.wav"), angry, "emotion", "angry"))

    free, total = torch.cuda.mem_get_info()
    print(f"GPU memory in use at the end: {(total - free) // 2**20} MiB of {total // 2**20}")


# vLLM starts its engine by spawning, which imports this file again.
if __name__ == "__main__":
    main()

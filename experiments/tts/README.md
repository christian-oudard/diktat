# Local TTS experiments (8 GB VRAM laptop)

Goal: try one low-resource and two high-resource open-weights TTS models on a NixOS ThinkPad with an 8 GB NVIDIA GPU, then compare them on the same scripts and the same cloned voice. Real-time speed is not required.

## At a glance

|  | Breeze TTS 2 | Step-Audio-EditX | Fish Audio Drama 3 |
| --- | --- | --- | --- |
| Role | Low resource | High resource, GPU-bound | High resource, RAM-bound |
| Size | 3B dense | 3B dense | 35B MoE, \~3B active |
| Runtime | Breeze-TTS-2.cpp (C++, ggml, Vulkan) | Python, PyTorch, vLLM | ComfyUI node pack |
| VRAM | GGUF file size + \~1 GB (3.3 to 4.3 GB) | \~6 to 8 GB (memory-efficient mode) | \~6 GB resident + expert cache |
| System RAM | Small | Moderate | \~32 GB (W4A8) to \~48 GB (FP8) |
| Expected speed | About 1.2x realtime at Q8 on an RTX 3060 | Unknown on 8 GB | \~4.6x slower than real time (8 GB simulation) |
| Control style | Voice design from a text description, cloning, vocal event tags | Discrete edits: 14 emotions, 33 styles, paralinguistic tags, speed, iterative | Natural-language direction, inline cues, up to 16 speakers |
| Languages | English, Mandarin | Mandarin, English, Sichuanese, Cantonese, Japanese, Korean | Multilingual (language hint tag) |
| Weights license | Research and non-commercial only | Not stated (code is Apache 2.0) | Fish Audio Community License (check the file) |

Run them in this order. Each phase is independent, so you can stop after any of them.

## Phase 0: check the machine

These numbers decide which builds you can use, especially for Drama 3.

```bash
nvidia-smi                                   # VRAM, driver version
nvidia-smi -q | grep -A4 -i 'link width'     # PCIe width (laptop dGPUs are often x8)
nvidia-smi -q | grep -A4 -i 'pcie generation'
free -g                                      # system RAM, decides the Drama 3 build
df -h ~                                      # plan on ~80 GB free for all three
vulkaninfo --summary                         # confirm the NVIDIA device shows up under Vulkan
```

Decision rules:

- Under 32 GB RAM: skip Drama 3 locally, or use Fish Audio's hosted API for comparison.
- 32 to 47 GB: W4A8 build of Drama 3 (needs \~32 GB).
- 48 GB or more: int8 build (int8 was 14 to 17% faster than FP8 on a 3090).
- PCIe x8 or Gen3: expect Drama 3 to be slower than the published 8 GB figure, since experts stream over PCIe.

## Environment

This directory is its own flake, apart from diktat's. Everything below runs from here, inside its shell:

```bash
cd experiments/tts
nix develop
```

The shell has `breeze-cli` and `breeze-server` built with Vulkan, the `hf` download CLI, uv with Python 3.12, git-lfs, ffmpeg and sox. Weights go in `models/`, upstream checkouts in `upstream/`, and generated audio in `out/`. Git ignores all three.

Step-Audio-EditX and ComfyUI install CUDA PyTorch wheels with uv. The shell puts `/run/opengl-driver/lib` on the library path, since the wheels bring their own CUDA runtime but load the driver's libcuda.so from there. On a PRIME offload laptop, prefix GPU runs with `nvidia-offload` so Vulkan picks the dGPU, not the iGPU.

## Phase 1: Breeze TTS 2 (low resource)

Why: highest-rated open model that fits easily in VRAM, a dependency-free C++ runtime (Vulkan, so no CUDA-in-Python pain on NixOS), and voice design from a plain-text description. Good for learning what modern TTS can do before the heavier models.

Caveat: weights are research and non-commercial only. Fine for experimentation, not for a product.

The flake builds it from upstream's own flake, so there is no build step.

### Download a model

| File | Size | Notes |
| --- | --- | --- |
| breeze-tts-2-f16.gguf | 5.9 GB | Reference quality |
| breeze-tts-2-q8\_0.gguf | 3.3 GB | Recommended, no audible loss vs F16 |
| breeze-tts-2-q6\_k.gguf | 2.9 GB |  |
| breeze-tts-2-q4\_k.gguf | 2.4 GB | Smallest safe choice |
| -dd variants | 2.3 to 3.2 GB | Experimental; output gets muffled past \~45 s |

VRAM is roughly the file size plus 1 GB, so q8\_0 (\~4.3 GB) is the right pick on 8 GB.

```bash
hf download HoppouAI/Breeze-TTS-2.cpp breeze-tts-2-q8_0.gguf ref_voice.wav --local-dir models
```

### Run

Voice design (invent a voice from a description):

```bash
breeze-cli models/breeze-tts-2-q8_0.gguf \
  --text "Welcome aboard. Your journey begins now." \
  --instruction "A warm, thoughtful young woman with a clear, calm delivery." \
  --output out/design.wav
```

Voice cloning (the Hugging Face repo ships ref\_voice.wav with this transcript):

```bash
breeze-cli models/breeze-tts-2-q8_0.gguf \
  --text "It is good to hear your voice again." \
  --ref-audio models/ref_voice.wav --ref-text "The harbour lights came on one by one as the evening tide began to turn." \
  --output out/clone.wav
```

Web UI plus HTTP and WebSocket streaming:

```bash
breeze-server models/breeze-tts-2-q8_0.gguf --host 127.0.0.1 --port 8080 --webui
```

Facts: 24 kHz output, English and Mandarin.

### Experiments

- Vocal events: (laugh), (sigh). These usually need --cfg-scale 2 to 3 to fire; the default 1.0 often ignores them.
- Push --instruction: age, gender, accent ("an elderly Scottish man"), pace, mood. Accent control via description is not documented, so this is a real test.
- Clone your own voice, then compare q8\_0 against q4\_k for quality loss.

### Results

Use q8\_0. Measured on an Intel Arc (Meteor Lake) iGPU over `lines.tsv`, cloning ref\_voice.wav:

| | q8\_0 | q4\_k |
| --- | --- | --- |
| Peak GPU memory | 3758 MiB | 2770 MiB |
| Per 80 ms frame, warm | 182 ms | 124 ms |
| Laugh at --cfg-scale 2.5 | Laughs | Speaks the words only |
| "Flight 2047" | Right | "twenty four seven" |

q4\_k saves a gigabyte and a third of the time, and loses vocal events and some reading accuracy. Plain technical narration is good on both. At --cfg-scale 1 the angry line does not sound angry and the whisper is only mildly whispery.

## Phase 2: Step-Audio-EditX (high resource, GPU-bound)

Why: the most explicit, repeatable controls of any open model. It does zero-shot TTS and also edits any existing clip, including output from the other two models.

Fit on 8 GB is tight. The repo's table: standard \~12 to 15 GB, AWQ 4-bit \~8 to 10 GB, memory-efficient mode \~6 to 8 GB with some quality trade-off. Plan on memory-efficient mode, and close anything else using the GPU.

Requirements: NVIDIA GPU with CUDA, Python 3.12 or newer, PyTorch 2.9.1 or newer, CUDA toolkit, Git LFS. Tested on a single L40S under Linux.

### Setup

```bash
git clone https://github.com/stepfun-ai/Step-Audio-EditX.git upstream/Step-Audio-EditX
cd upstream/Step-Audio-EditX
uv sync --refresh
source .venv/bin/activate

git lfs install
git clone https://huggingface.co/stepfun-ai/Step-Audio-Tokenizer
git clone https://huggingface.co/stepfun-ai/Step-Audio-EditX
git clone https://huggingface.co/stepfun-ai/Step-Audio-EditX-AWQ-4bit/
```

### Run the web demo in memory-efficient mode (start here)

```bash
python app.py \
  --model-path path/to/Step-Audio-EditX-AWQ-4bit \
  --tokenizer-path path/to/download_dir \
  --model-source local \
  --gpu-memory-utilization 0.1 \
  --enforce-eager \
  --max-num-seqs 1 \
  --cosyvoice-dtype bfloat16 \
  --no-cosyvoice-cuda-graph
```

Other app.py flags: --quantization (awq, gptq, fp8), --dtype (float16, bfloat16), --max-model-len (default 3072), --enable-auto-transcribe (generates the prompt transcript for you).

### CLI (if it fits; the README shows it with the full model)

All examples share these flags: --model-path, --tokenizer-path, --prompt-audio, --prompt-text, --output-dir. Use your own English reference clip under 30 seconds plus its exact transcript.

```bash
# Zero-shot clone
python3 tts_infer.py --model-path DIR --tokenizer-path DIR \
  --prompt-audio me.wav --prompt-text "exact transcript of me.wav" \
  --generated-text "The new text to speak." \
  --edit-type clone --output-dir ./output

# Emotion edit of an existing clip
python3 tts_infer.py --model-path DIR --tokenizer-path DIR \
  --prompt-audio clip.wav --prompt-text "transcript of clip.wav" \
  --edit-type emotion --edit-info sad --output-dir ./output

# Style edit (whisper needs more than one iteration)
#   --edit-type style --edit-info whisper
# Paralinguistic: put tags in --generated-text, e.g. "I think [Uhm] that works."
#   --edit-type paralinguistic
# Speed: --edit-type speed --edit-info "faster" | "slower" | "more faster" | "more slower"
# Denoise / VAD: --edit-type denoise (or vad), only --prompt-audio needed
```

The README's text mentions iterating edits but its CLI examples show no iteration flag. Iterate by feeding the output back in, or use the web demo.

### Control vocabulary

- Emotions (14): happy, angry, sad, fear, surprised, confusion, empathy, embarrass, excited, depressed, admiration, coldness, disgusted, humour.
- Styles (33), including: serious, whisper, warm, gentle, authority, news, radio, story, recite, chat, advertising, shout, roar, murmur, loudly, deeply, child, older, girl, exaggerated, shy, sweet.
- Paralinguistic tags: breathing, laughter, sigh, uhm, several surprise and question sounds; the tag table lists more (cough, giggle, chuckle, snort, inhale).
- Language or dialect tags before the text: \[Sichuanese\], \[Cantonese\], \[Japanese\], \[Korean\].
- No explicit gender, age or intensity parameter. Gender and age come from the reference voice; intensity comes from repeated edits.

### Experiments

- Edit Breeze and Drama 3 outputs with emotion edits. The paper reports +10 to 15 points of emotion accuracy when editing other TTS systems' output.
- One vs two vs three iterations of the same edit, rated blind.
- English quality vs the Chinese examples (the training data leans Chinese).

License: code Apache 2.0; weight license not stated in the repo, so check the Hugging Face model page. The repo forbids cloning voices without permission, impersonation and deepfakes.

## Phase 3: Fish Audio Drama 3 (high resource, RAM-bound)

Why: the top-rated open-weights model, close to commercial quality, directed in natural language with multi-speaker scenes. The cost is system RAM and speed.

How it fits in 8 GB: a 35B mixture-of-experts model (256 experts per layer, 8 active per frame, \~3B active). The ComfyUI pack keeps \~6 GB of non-expert weights on the GPU, holds the experts in system RAM, and streams the ones in use through an LRU cache in spare VRAM. The page reports the bottleneck is mostly a single CPU core launching many small GPU kernels, not PCIe.

Measured on an RTX 3090 (FP8 weights; real time is \~46 ms per frame):

| VRAM available | ms per frame | vs real time |
| --- | --- | --- |
| 12 GB (simulated) | 137 | \~3.0x slower |
| 8 GB (simulated) | 214 | \~4.6x slower |

The 8 GB case was simulated on a desktop card with full PCIe, so a laptop may be slower. W4A8 moves fewer bytes and may be faster, but wasn't benchmarked at 8 GB.

### Pick a build

| File | Size | System RAM needed |
| --- | --- | --- |
| drama3\_fp8experts\_bf16 | 38.6 GB | \~48 GB |
| drama3\_int8experts\_bf16 | 38.7 GB | \~48 GB |
| drama3\_w6a8experts\_bf16 | 32.7 GB | \~40 GB |
| drama3\_w4a8experts\_bf16 | 24.6 GB | \~32 GB |

### Setup

Install ComfyUI in a uv venv under `upstream/` as usual (git clone the ComfyUI repo, install a CUDA PyTorch wheel, then its requirements.txt). Then:

```bash
cd upstream/ComfyUI/custom_nodes
git clone https://github.com/PedroMarinhoDev/ComfyUI-Drama3
cd ../..

# Checkpoint: swap the filename for your build (W4A8 name inferred from the table, verify on the HF page)
hf download PedroMarinhoDev/Drama-3-ComfyUI drama3_w4a8experts_bf16.safetensors --local-dir ComfyUI/models/diffusion_models
hf download PedroMarinhoDev/Drama-3-ComfyUI drama3_codec.safetensors --local-dir ComfyUI/models/vae
hf download PedroMarinhoDev/Qwen3-ASR-ComfyUI qwen3_asr_0.6b_bf16.safetensors --local-dir ComfyUI/models/asr
```

The node pack needs no extra pip installs. The ASR model transcribes your reference clip for cloning; a forced aligner (file name not given in the article) is only needed for word-level captions in the editor.

### Run

1. Restart ComfyUI and load an example workflow from the repo (voice cloning or plain TTS).
2. Load Audio: a few seconds of clean speech for cloning.
3. Drama 3 Generate: enter the script. Keep experts set to RAM (VRAM mode needs a second GPU).
4. Queue. Saved voices go to output/drama3\_voices, takes to output/drama3\_codes. Output is 44.1 kHz.

Sampling defaults: temperature 1.0, top\_p 0.9, no top\_k. Don't copy the server's top\_k 30, which can make takes go silent at pauses.

### Script syntax

| Control | Syntax | Example |
| --- | --- | --- |
| Speaker | <\|speaker:N\|> at line start, N = 0 to 15 | <\|speaker:0\|> Ready? |
| Point cue | \[tag\] where the sound lands | Well \[sighs\] fine, you win. |
| Scoped cue | \<tag>...\</tag> | Promise me \<whisper>you won't tell her\</whisper>. |
| Style prefix | \[style\] at line start | \[with bright eager excitement\] We won! |
| Director's note | Direction: line, then Line: | Direction: icy calm. |
| Language hint | \[language: xx\] after a line | Welcome back. \[language: en\] |

### Experiments

- A two-speaker scene with director's notes and interruptions.
- English accents through direction ("a broad Texan drawl"), a capability none of the docs promise.
- Expect variance: community reports say fresh local takes are rougher than the curated demos, so budget regenerations.

License: Fish Audio Community License. Secondary sources say it's free for commercial use under US$500K annual revenue, but the Hugging Face tag reads research license, so read the actual LICENSE file.

## Phase 4: comparison protocol

Same inputs across all three models:

- Reference voice: record 15 to 20 seconds of your own voice (clean room, WAV), write its exact transcript. Use it for cloning in every model.
- Script set: `lines.tsv`, one line per row as name, text and delivery direction. Neutral narration; numbers, dates and names; an angry line; a whispered line; a line with a laugh. Add a short two-person exchange for Drama 3, the only one of the three that speaks as several voices at once.

Measure speed and memory by wrapping each command line run in `./measure`, which appends wall time, audio length, real time factor and peak RAM to `results.tsv`:

```bash
./measure breeze-q8/neutral out/breeze-q8-neutral.wav \
  breeze-cli models/breeze-tts-2-q8_0.gguf --text "..." --output out/breeze-q8-neutral.wav
```

ComfyUI is a server, so for Drama 3 read the times off its log instead. Peak VRAM, sampled each second in another terminal:

```bash
nvidia-smi --query-gpu=memory.used --format=csv -l 1 > vram.csv
```

Check intelligibility by running every output through diktat's own speech recognition, from the repository root in diktat's dev shell. It prints what each clip says, to compare against the script line:

```bash
go run ./cmd/dev replay --mode whole experiments/tts/out/*.wav
```

Rate blind: rename outputs to random IDs, score naturalness, emotion match and voice similarity from 1 to 5, then unblind.

Results log:

| Model / build | Line | Wall time | Audio s | RTF | Peak VRAM | Peak RAM | Natural | Emotion | Similarity | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
|  |  |  |  |  |  |  |  |  |  |  |

## Other candidates

Not yet tried.

- Ming-3.0-tts (7.9B MoE, 1.3B active): the largest other open option and recent, with natural-language control and 14 non-verbal tags. The best large second choice, though no non-verbal benchmark for it is known.
- Orpheus TTS (3B, Apache 2.0): the best tag correctness among open models on non-verbal sounds, so the benchmark-backed choice for those. Smaller, but the evidence is better.
- Fish Audio S2 Pro (4B): a lighter Fish fallback to Drama 3, and possibly easier to fine-tune on Modal.

## Sources

- [Breeze-TTS-2.cpp (Hugging Face)](https://huggingface.co/HoppouAI/Breeze-TTS-2.cpp) and [GitHub](https://github.com/HoppouAI/Breeze-TTS-2.cpp)
- [Step-Audio-EditX (GitHub)](https://github.com/stepfun-ai/Step-Audio-EditX) and [paper](https://arxiv.org/abs/2511.03601)
- [ComfyUI-Drama3 news write-up](https://comfyui-wiki.com/en/news/2026-10-14-comfyui-drama3) and [node pack](https://github.com/PedroMarinhoDev/ComfyUI-Drama3)
- [Fish Audio Drama 3 model card](https://huggingface.co/fishaudio/drama-3)
- [Artificial Analysis open-weights TTS leaderboard](https://artificialanalysis.ai/text-to-speech/leaderboard/provider-voice/open-weights)

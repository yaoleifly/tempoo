#!/usr/bin/env python3
"""
Long-lived MLX speech worker for Alma's Read Aloud (Apple Silicon only).

One process loads one model once and then answers newline-delimited JSON on
stdin, so a sentence costs only its synthesis, never a multi-second model load.

    stdin : {"id": 1, "text": "你好。"}
    stdout: {"id": 1, "ok": true, "sampleRate": 24000, "pcm": "<base64 float32le mono>"}
            {"id": 1, "ok": false, "error": "..."}

Before the first request is read, exactly one of these is written:
    {"event": "ready", "sampleRate": 24000}
    {"event": "fatal", "error": "..."}            (then the process exits 1)

stdout carries only these lines; everything a library prints goes to stderr.

Engines:
    cosyvoice2 / cosyvoice3 : mlx-audio-plus, zero-shot from --ref-audio + --ref-text;
                              no --ref-text → cross-lingual (timbre of the clip only)
    qwen3                   : mlx-audio Qwen3-TTS CustomVoice, built-in --voice
"""

import argparse
import base64
import json
import os
import sys
import warnings

os.environ.setdefault("TOKENIZERS_PARALLELISM", "false")
os.environ.setdefault("HF_HUB_DISABLE_PROGRESS_BARS", "1")
warnings.filterwarnings("ignore")

# Libraries print banners and progress to stdout; keep the protocol channel clean.
_proto = os.fdopen(os.dup(sys.stdout.fileno()), "w", buffering=1, encoding="utf-8")
os.dup2(sys.stderr.fileno(), sys.stdout.fileno())
sys.stdout = sys.stderr

# A longer reference only slows every sentence down; CosyVoice clips are 5-15 s.
MAX_REF_SECONDS = 30

# What MLX may keep of the memory it is done with, for its next step. Its own
# limit is most of the machine's memory, and every sentence has other sizes, so
# what it keeps hardly fits the next one: 27 GB after nine sentences.
CACHE_BYTES = 256 << 20

# CosyVoice3 reads the prompt transcript after a system line (official format).
COSYVOICE3_PROMPT_PREFIX = "You are a helpful assistant.<|endofprompt|>"


def send(obj):
    _proto.write(json.dumps(obj, ensure_ascii=False) + "\n")
    _proto.flush()


def stub_converters():
    """The CosyVoice packages import their PyTorch→MLX converters at package
    import time, and those import torch. Inference never converts, so the venv
    has no torch (~1.5 GB); stand in empty modules for the converters."""
    import types

    for name in ("cosyvoice2", "cosyvoice3"):
        mod = types.ModuleType(f"mlx_audio.tts.models.{name}.scripts.convert")

        def convert_from_source(*_a, **_k):
            raise RuntimeError("model conversion is not available in Alma's speech runtime")

        mod.convert_from_source = convert_from_source
        sys.modules[mod.__name__] = mod


def load(args):
    import mlx.core as mx
    import numpy as np

    mx.set_cache_limit(CACHE_BYTES)

    if args.engine in ("cosyvoice2", "cosyvoice3"):
        stub_converters()
    from mlx_audio.tts.utils import load_model

    model = load_model(args.model_dir)
    sample_rate = int(getattr(model, "sample_rate", 24000))
    kwargs = {"verbose": False}

    if args.engine in ("cosyvoice2", "cosyvoice3"):
        import soundfile as sf
        import mlx.core as mx

        audio, sr = sf.read(args.ref_audio, dtype="float32")
        if audio.ndim > 1:
            audio = audio.mean(axis=1)
        audio = audio[: int(MAX_REF_SECONDS * sr)]
        if sr != sample_rate:
            from scipy.signal import resample

            audio = resample(audio, int(len(audio) * sample_rate / sr)).astype(np.float32)
        # No transcript → cross-lingual: the model takes only the clip's timbre.
        ref_text = args.ref_text.strip() or None
        if ref_text and args.engine == "cosyvoice3" and "<|endofprompt|>" not in ref_text:
            ref_text = COSYVOICE3_PROMPT_PREFIX + ref_text
        kwargs.update(ref_audio=mx.array(audio), ref_text=ref_text)
        if args.engine == "cosyvoice3":
            kwargs["stt_model"] = None  # never fetch whisper: no transcript means cross-lingual, not auto-transcribe
    elif args.engine == "qwen3":
        kwargs.update(voice=args.voice or "Serena", instruct="Speak naturally")
    else:
        raise ValueError(f"unknown engine: {args.engine}")

    def synth(text):
        chunks = [np.asarray(r.audio, dtype=np.float32) for r in model.generate(text=text, **kwargs)]
        if not chunks:
            return np.zeros(0, dtype=np.float32)
        return np.concatenate([c.reshape(-1) for c in chunks])

    # One short warm-up so the first real sentence doesn't pay for kernel
    # compilation and lazy sub-model downloads.
    synth("你好。")
    mx.clear_cache()
    return synth, sample_rate, mx.clear_cache


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--engine", required=True)
    parser.add_argument("--model-dir", required=True)
    parser.add_argument("--ref-audio", default="")
    parser.add_argument("--ref-text", default="")
    parser.add_argument("--voice", default="")
    args = parser.parse_args()

    try:
        synth, sample_rate, let_go = load(args)
    except BaseException as e:  # noqa: BLE001 - report every load failure to the parent
        send({"event": "fatal", "error": f"{type(e).__name__}: {e}"})
        sys.exit(1)
    send({"event": "ready", "sampleRate": sample_rate})

    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except ValueError:
            continue
        rid = req.get("id")
        try:
            samples = synth(str(req.get("text", "")))
            send({"id": rid, "ok": True, "sampleRate": sample_rate, "pcm": base64.b64encode(samples.tobytes()).decode("ascii")})
        except Exception as e:  # noqa: BLE001
            send({"id": rid, "ok": False, "error": f"{type(e).__name__}: {e}"})
        # The next sentence may be minutes away: nothing kept meanwhile.
        let_go()


if __name__ == "__main__":
    main()

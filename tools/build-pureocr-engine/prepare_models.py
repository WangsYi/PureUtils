#!/usr/bin/env python3
"""Download official PaddlePaddle PP-OCRv5 mobile ONNX models and convert to FP16 MNN."""

import argparse
import pathlib
import shutil
import subprocess
import sys
import urllib.request
import yaml

MODELS = {
    "det_onnx": "https://huggingface.co/PaddlePaddle/PP-OCRv5_mobile_det_onnx/resolve/main/inference.onnx",
    "rec_onnx": "https://huggingface.co/PaddlePaddle/PP-OCRv5_mobile_rec_onnx/resolve/main/inference.onnx",
    "rec_yml": "https://huggingface.co/PaddlePaddle/PP-OCRv5_mobile_rec_onnx/resolve/main/inference.yml",
}


def download(url: str, dst: pathlib.Path) -> None:
    print(f"Downloading {url} -> {dst}")
    req = urllib.request.Request(url, headers={"User-Agent": "PureUtils-ModelBuilder"})
    with urllib.request.urlopen(req, timeout=180) as resp, open(dst, "wb") as out:
        shutil.copyfileobj(resp, out)
    if dst.stat().st_size == 0:
        raise RuntimeError(f"Downloaded empty file: {dst}")


def find_mnnconvert_cmd() -> list[str]:
    for cand in ("MNNConvert", "mnnconvert", "MNNConvert.exe", "mnnconvert.exe"):
        resolved = shutil.which(cand)
        if resolved:
            return [resolved]
    # Fallback: MNN python wheel scripts directory next to current executable.
    scripts_dir = pathlib.Path(sys.executable).parent
    for name in ("MNNConvert.exe", "mnnconvert.exe", "MNNConvert"):
        p = scripts_dir / name
        if p.exists():
            return [str(p)]
        p2 = scripts_dir / "Scripts" / name
        if p2.exists():
            return [str(p2)]
    try:
        import MNN  # noqa: F401
        return [sys.executable, "-m", "MNN.tools.mnnconvert"]
    except ImportError as exc:
        raise RuntimeError(
            "MNNConvert CLI / MNN.tools.mnnconvert not found (install via `pip install MNN`)"
        ) from exc


def convert_to_mnn(mnnconvert_cmd: list[str], onnx_path: pathlib.Path, mnn_path: pathlib.Path) -> None:
    cmd = [
        *mnnconvert_cmd,
        "-f",
        "ONNX",
        "--modelFile",
        str(onnx_path),
        "--MNNModel",
        str(mnn_path),
        "--fp16",
    ]
    print("Running:", " ".join(cmd))
    subprocess.run(cmd, check=True)
    if not mnn_path.exists() or mnn_path.stat().st_size < 100_000:
        raise RuntimeError(f"Converted MNN model invalid: {mnn_path}")


def extract_charset(yml_path: pathlib.Path, out_keys: pathlib.Path) -> None:
    # BaseLoader prevents PyYAML 1.1 from turning unquoted 'Y'/'N'/'n' tokens into booleans.
    with open(yml_path, "r", encoding="utf-8") as f:
        data = yaml.load(f, Loader=yaml.BaseLoader)
    chars = data.get("PostProcess", {}).get("character_dict")
    if not isinstance(chars, list) or len(chars) < 1000:
        raise RuntimeError(f"Unexpected PostProcess.character_dict in {yml_path}")
    normalized: list[str] = []
    multi_count = 0
    for c in chars:
        if not isinstance(c, str) or len(c) == 0 or "\n" in c or "\r" in c:
            raise RuntimeError(f"Found invalid dictionary token: {c!r}")
        if len(c) > 1:
            # Preserve exact 1-to-1 CTC class index alignment for ocr-rs parse_charset (one Rust char per token).
            normalized.append("\uFFFD")
            multi_count += 1
        else:
            normalized.append(c)
    out_keys.write_text("\n".join(normalized) + "\n", encoding="utf-8", newline="\n")
    print(
        f"Wrote {len(normalized)} characters (normalized {multi_count} multi-codepoint tokens) -> {out_keys} ({out_keys.stat().st_size} bytes)"
    )


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--work", default="build/models-tmp", help="Temporary download directory")
    parser.add_argument("--out", default="dist", help="Output bundle directory")
    args = parser.parse_args()

    work_dir = pathlib.Path(args.work)
    out_dir = pathlib.Path(args.out)
    work_dir.mkdir(parents=True, exist_ok=True)
    out_dir.mkdir(parents=True, exist_ok=True)

    det_onnx = work_dir / "det.onnx"
    rec_onnx = work_dir / "rec.onnx"
    rec_yml = work_dir / "rec.yml"

    download(MODELS["det_onnx"], det_onnx)
    download(MODELS["rec_onnx"], rec_onnx)
    download(MODELS["rec_yml"], rec_yml)

    mnnconvert_cmd = find_mnnconvert_cmd()
    det_mnn = out_dir / "PP-OCRv5_mobile_det_fp16.mnn"
    rec_mnn = out_dir / "PP-OCRv5_mobile_rec_fp16.mnn"
    keys_txt = out_dir / "ppocr_keys_v5.txt"

    convert_to_mnn(mnnconvert_cmd, det_onnx, det_mnn)
    convert_to_mnn(mnnconvert_cmd, rec_onnx, rec_mnn)
    extract_charset(rec_yml, keys_txt)

    print("Prepared PP-OCRv5 MNN FP16 bundle successfully:")
    for p in (det_mnn, rec_mnn, keys_txt):
        print(f"  {p.name}: {p.stat().st_size} bytes")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

#!/usr/bin/env python3
"""Collect third-party Go module licence notices for one or more modules.

Usage: generate-go-notices.py OUTPUT MODULE_DIR [MODULE_DIR ...]
"""
import json
import os
import subprocess
import sys
from pathlib import Path

LICENSE_NAMES = ("license", "licence", "copying", "notice")


def go_modules(mod_dir):
    proc = subprocess.run(
        ["go", "list", "-m", "-json", "all"],
        cwd=mod_dir,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        check=True,
    )
    decoder = json.JSONDecoder()
    text = proc.stdout
    pos = 0
    while pos < len(text):
        while pos < len(text) and text[pos].isspace():
            pos += 1
        if pos >= len(text):
            break
        obj, pos = decoder.raw_decode(text, pos)
        yield obj


def license_texts(directory):
    texts = []
    try:
        entries = sorted(Path(directory).iterdir(), key=lambda p: p.name.lower())
    except OSError:
        return texts
    for entry in entries:
        stem = entry.name.lower().split(".")[0]
        if stem in LICENSE_NAMES and entry.is_file():
            try:
                text = entry.read_text(errors="replace").strip()
            except OSError:
                continue
            if text:
                texts.append((entry.name, text))
    return texts


def main():
    if len(sys.argv) < 3:
        sys.exit("usage: generate-go-notices.py OUTPUT MODULE_DIR [MODULE_DIR ...]")
    output = Path(sys.argv[1])
    modules = {}
    for arg in sys.argv[2:]:
        mod_dir = Path(arg).resolve()
        for module in go_modules(mod_dir):
            path = module.get("Path")
            if not path or module.get("Main"):
                continue
            key = (path, module.get("Version", ""))
            if key in modules:
                continue
            directory = module.get("Dir")
            texts = license_texts(directory) if directory else []
            license_value = texts[0][1].splitlines()[0] if texts else "see module metadata"
            modules[key] = (module.get("Replace"), texts, license_value)
    output.parent.mkdir(parents=True, exist_ok=True)
    lines = ["Third-party Go modules", ""]
    for (path, version), (replace, _texts, _first) in sorted(modules.items()):
        extra = ""
        if replace:
            extra = f" (replace {replace.get('Path')} {replace.get('Version', '')})"
        lines.append(f"- {path} {version}{extra}")
    lines.append("")
    for (path, version), (replace, texts, first) in sorted(modules.items()):
        lines.append("=" * 70)
        lines.append(f"{path} {version}")
        lines.append("=" * 70)
        if replace:
            lines.append(f"replace: {replace.get('Path')} {replace.get('Version', '')}")
        if not texts:
            lines.append(f"licence metadata: {first}")
            lines.append("")
            continue
        for filename, text in texts:
            lines.append(f"--- {filename} ---")
            lines.append(text)
            lines.append("")
    output.write_text("\n".join(lines))
    print(f"go notices: {len(modules)} modules -> {output}")


if __name__ == "__main__":
    main()

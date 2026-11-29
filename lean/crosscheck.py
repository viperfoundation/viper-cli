#!/usr/bin/env python3
"""Kept for old commands: the Lean ↔ Go check is now `lean/proofmap.py` (same checks and more)."""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import proofmap

if __name__ == "__main__":
    proofmap._selftest()
    sys.exit(proofmap.main(sys.argv[1:]))

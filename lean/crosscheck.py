#!/usr/bin/env python3
"""Kept for old commands: the Lean ↔ Go check is now `lean/tether.py` (same checks and more)."""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import tether

if __name__ == "__main__":
    tether._selftest()
    sys.exit(tether.main(sys.argv[1:]))

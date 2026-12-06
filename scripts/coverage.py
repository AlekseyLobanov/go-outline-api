"""Report full and handwritten statement coverage per package; enforce 70% on both full and handwritten code."""
import sys
from collections import defaultdict
from pathlib import Path

scores = defaultdict(lambda: [0, 0, 0, 0])
for line in Path(sys.argv[1]).read_text().splitlines()[1:]:
    position, weight, hits = line.rsplit(" ", 2)
    filename = position.rsplit(":", 1)[0]
    package, name = filename.rsplit("/", 1)
    row = scores[package]
    n, covered = int(weight), int(weight) if int(hits) else 0
    row[0] += covered
    row[1] += n
    if not name.endswith(".gen.go"):
        row[2] += covered
        row[3] += n
passed = bool(scores)
for package, (all_hits, total, own_hits, own_total) in sorted(scores.items()):
    own = f"{100 * own_hits / own_total:.1f}%" if own_total else "generated only"
    print(f"{package}: all {100 * all_hits / max(total, 1):.1f}%, handwritten {own}")
    passed &= all_hits * 100 >= total * 70 and own_hits * 100 >= own_total * 70
sys.exit(0 if passed else 1)

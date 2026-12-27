"""Read a text from standard input, print some facts about it as JSON."""
import json
import re
import sys
from collections import Counter

text = sys.stdin.buffer.read().decode("utf-8")
words = re.findall(r"\w+", text.lower())
print(json.dumps({
    "words": len(words),
    "sentences": len(re.findall(r"[.!?]+", text)),
    "top_words": [w for w, _ in Counter(w for w in words if len(w) > 3).most_common(3)],
}))

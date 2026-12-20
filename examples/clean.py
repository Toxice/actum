"""Read a CSV (name,email,age), clean it, print the rows as JSON."""
import csv
import json
import sys

rows = []
with open(sys.argv[1], newline="", encoding="utf-8") as f:
    for r in csv.DictReader(f):
        email = (r.get("email") or "").strip().lower()
        if "@" not in email:
            continue  # a row without a usable email is dropped
        age = (r.get("age") or "").strip()
        rows.append({
            "name": (r.get("name") or "").strip().title(),
            "email": email,
            "age": int(age) if age.isdigit() else None,
        })
print(json.dumps(rows))

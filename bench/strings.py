# Python twin of strings.tsv for `make bench`.
total = 0
for i in range(20000):
    s = f"key-{i}-{i * 2}"
    parts = s.split("-")
    total += len(s) + len(parts[2]) + s.find(str(i))
    if parts[2].startswith("1"):
        total += 1
print(total)

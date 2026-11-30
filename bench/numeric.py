# Python twin of numeric.tsv for `make bench`.
xs = []
for i in range(2000000):
    xs.append(i * 0.5)
acc = 0.0
for _ in range(5):
    for x in xs:
        acc += x
print(int(acc) if acc == int(acc) else acc)

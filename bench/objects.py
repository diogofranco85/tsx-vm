# Python twin of objects.tsv for `make bench`.
class Point:
    __slots__ = ("x", "y")

    def __init__(self, x, y):
        self.x = x
        self.y = y

    def add(self, o):
        return Point(self.x + o.x, self.y + o.y)


points = []
for i in range(100000):
    points.append(Point(i, i + 1))
total = Point(0, 0)
for p in points:
    total = total.add(p)
m = {}
for i in range(100000):
    m[i % 1000] = i
print(total.x, total.y, len(m))

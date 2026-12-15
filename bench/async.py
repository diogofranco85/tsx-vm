# Python twin of async.tsv for `make bench`.
import asyncio


async def step(n):
    return n + 1


async def run():
    n = 0
    for _ in range(50000):
        n = await step(n)
    return n


async def main():
    a = asyncio.ensure_future(run())
    b = asyncio.ensure_future(run())
    print(await a + await b)


asyncio.run(main())

# sink/rows extraction performance

Goal: make the `sink/rows` walk as fast as possible. Same public API, same read-only `protoreflect.Message` input and
arena rules (strings and bytes still alias the message, nothing is copied).

## Method

- Benchmarks: `go test ./sink/rows -run xxx -bench BenchmarkWalk -benchtime=100x -count=10`, before and after compared with
  `benchstat`. Fixtures (all from `sink/sql/tests/relations`, the only db_proto test schema in the repo):
  `wide` (1000 scalar-heavy rows), `tree` (100 orders x 100 items), `full` (1000 rows, every scalar, every inline list,
  bigint/decimal columns, timestamp, nested), `mixed` (a block with customers, items, orders with children, types tests),
  `large` (10 000 `full` rows). Each reports `ns/row` and `rows/op` besides ns/op, B/op, allocs/op.
- Caveat: shared developer laptop (load average 7-13 from other processes); the numbers below are from back-to-back (not interleaved)
  runs of 10 samples, `±` shows the noise. No CPU burners of mine were running.
- Profiles: pprof CPU and `-memprofilerate=1` allocs on `wide` and `full`.

## Findings

1. dynamicpb: all 14 allocs/row of `wide` were `dynamicpb.Message.Get` on an *unset* repeated field, which boxes a fresh
   `emptyList` each call. Fixed by asking `Has` first and handing out one shared zero-size empty list.
2. hyperpb: `Message.Get` and `Message.Has` each resolve the field by descriptor (`Type.ByDescriptor`, about 23% of the walk)
   and each run the field getter, so `Has` + `Get` decoded every optional field twice. `Range` visits only populated fields,
   one getter call each, with no descriptor lookup.
3. The rest of the allocations on hyperpb (about 1.5 per row on `wide`, 8 per row on `full`) are inside hyperpb: `getScalar`
   boxes every non-zero 64-bit number above 255 (`xprotoreflect.ValueOfScalar(any)`). Not reachable from this package, it
   would take a hyperpb change.
4. Validation was already allocation free; `checkDigits` now does one pass instead of a pass plus `strings.TrimLeft`.

## Changes

- Row template per message plan, computed at schema time: default of every column, empty lists, absent optionals. The walk copies
  it into the row and only overwrites populated fields, so unset fields cost nothing.
- Field index table (`byIndex`) per plan, so a `Range` callback finds its plan with no map lookup.
- hyperpb messages are read with `Range` (callback bound once per walker, children parked in slots so they still come out in
  descriptor order); dynamicpb and generated messages keep a lookup per field, because dynamicpb's `Range` walks a Go map and
  was up to 2x slower, and generated messages were not faster with it.
- Child lists and unset lists are skipped with `Has` (no empty-list allocation on dynamicpb).

## Result (benchstat, before vs after)

```
                                    │ /tmp/rowsperf/before.txt │       /tmp/rowsperf/after.txt        │
                                    │          sec/op          │    sec/op     vs base                │
Walk/wide/dynamicpb/check=false-16               1142.4µ ±  7%    763.0µ ± 1%  -33.21% (p=0.000 n=10)
Walk/wide/dynamicpb/check=true-16                1067.3µ ±  6%    801.8µ ± 1%  -24.87% (p=0.000 n=10)
Walk/wide/hyperpb/check=false-16                  707.5µ ±  4%    386.4µ ± 2%  -45.39% (p=0.000 n=10)
Walk/wide/hyperpb/check=true-16                   778.9µ ±  9%    415.9µ ± 2%  -46.60% (p=0.000 n=10)
Walk/tree/dynamicpb/check=false-16                391.8µ ± 11%    368.9µ ± 1%        ~ (p=0.393 n=10)
Walk/tree/dynamicpb/check=true-16                 425.4µ ± 15%    370.3µ ± 2%  -12.96% (p=0.000 n=10)
Walk/tree/hyperpb/check=false-16                  625.2µ ± 21%    417.3µ ± 2%  -33.26% (p=0.002 n=10)
Walk/tree/hyperpb/check=true-16                   401.6µ ±  3%    414.5µ ± 2%   +3.22% (p=0.009 n=10)
Walk/full/dynamicpb/check=false-16               1129.6µ ± 38%    969.0µ ± 1%  -14.22% (p=0.004 n=10)
Walk/full/dynamicpb/check=true-16                 1.216m ±  8%    1.127m ± 1%        ~ (p=0.063 n=10)
Walk/full/hyperpb/check=false-16                  775.0µ ± 29%    648.7µ ± 2%  -16.29% (p=0.000 n=10)
Walk/full/hyperpb/check=true-16                   901.4µ ±  2%    811.0µ ± 2%  -10.03% (p=0.000 n=10)
Walk/mixed/dynamicpb/check=false-16               270.8µ ±  2%    310.6µ ± 1%  +14.71% (p=0.000 n=10)
Walk/mixed/dynamicpb/check=true-16                299.6µ ±  1%    343.5µ ± 2%  +14.66% (p=0.000 n=10)
Walk/mixed/hyperpb/check=false-16                 270.3µ ±  2%    232.6µ ± 2%  -13.96% (p=0.000 n=10)
Walk/mixed/hyperpb/check=true-16                  301.5µ ±  2%    265.5µ ± 2%  -11.93% (p=0.000 n=10)
Walk/large/dynamicpb/check=false-16               8.474m ±  5%   10.273m ± 2%  +21.23% (p=0.000 n=10)
Walk/large/dynamicpb/check=true-16                10.31m ±  3%    11.68m ± 1%  +13.32% (p=0.000 n=10)
Walk/large/hyperpb/check=false-16                 7.883m ±  2%    6.504m ± 1%  -17.50% (p=0.000 n=10)
Walk/large/hyperpb/check=true-16                 11.743m ± 22%    8.147m ± 1%  -30.62% (p=0.000 n=10)
geomean                                           1.018m          865.7µ       -15.00%


allocs/op (check=true, benchstat shows no change besides these): wide/dynamicpb 14000 -> 0 (219 KiB/op -> 0). Unchanged:
hyperpb wide 1488, full 7980, mixed 1000, large 88980; dynamicpb and tree 0. Generated messages (new variant, no "before"
run, the walk change does not touch them): wide 1001, tree 101, full 15001, mixed 3201, large 150001 per op, all from the
generated `Get` boxing lists and messages.
```

Summary: hyperpb is 10-47% faster on wide, full, mixed and large, and flat on tree (+3% with check, 33% faster without, within the noise of that fixture) (wide 0.78 -> 0.42 ms, large with check 11.7 -> 8.1 ms). dynamicpb loses its
14 allocs/row on `wide` (219 KiB/op -> 0) and is 25-33% faster there, but is 13-21% *slower* on `mixed` and `large`:
there every repeated field is populated, so the new `Has` before `Get` is an extra map lookup per list. Accepted: the sinks
run on hyperpb, dynamicpb is the fallback.

## Not done

- hyperpb profile-guided compile options: they speed up parsing, not field reads, and the compile lives in the decoder, not
  in this package. Not measured here.
- Pooling the ~8 boxing allocs per row of hyperpb needs an upstream change; worth a hyperpb issue.
